package handlebars

import (
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sync"
	"unicode"
	"unicode/utf8"

	core "github.com/gofiber/template/v2"
	"github.com/gofiber/utils/v2"
	"github.com/mailgun/raymond/v2"
)

// partialTag matches the start of every include, and captures its name if that
// is plainly static: a quoted string or a path. To raymond, only space, tab and
// newline separate tokens.
var partialTag = regexp.MustCompile(`\{\{~?>(?:[ \t\n]*(?:"([^"\\{}\n]+)"|'([^'\\{}\n]+)'|([A-Za-z_][\w-]*(?:[/.][A-Za-z_][\w-]*)*))(?:[ \t\n]*[~}]|[ \t\n]+(?:[^\s/.{]|\.[ \t\n~}/.])))?`)

// Engine struct
type Engine struct {
	core.Engine
	// serializes renders of templates that are not self-contained
	globalsMutex sync.Mutex
	// templates that include nothing but loaded templates
	selfContained map[string]bool
	// templates
	Templates map[string]*raymond.Template
}

// New returns a Handlebar render engine for Fiber
func New(directory, extension string) *Engine {
	engine := &Engine{
		Engine: core.Engine{
			Directory:  directory,
			Extension:  extension,
			LayoutName: "embed",
			Funcmap:    make(map[string]any),
		},
	}
	return engine
}

// NewFileSystem returns a Handlebars render engine for Fiber with file system
func NewFileSystem(fs http.FileSystem, extension string) *Engine {
	engine := &Engine{
		Engine: core.Engine{
			Directory:  "/",
			FileSystem: fs,
			Extension:  extension,
			LayoutName: "embed",
			Funcmap:    make(map[string]any),
		},
	}
	return engine
}

// Load parses the templates to the engine.
func (e *Engine) Load() error {
	// race safe
	e.Mutex.Lock()
	defer e.Mutex.Unlock()
	var err error

	// Set template settings
	e.Loaded = false
	templates := make(map[string]*raymond.Template)
	partials := make(map[string]partialRefs)
	// Loop trough each directory and register template files
	walkFn := func(path string, info os.FileInfo, err error) error {
		// Return error if exist
		if err != nil {
			return err
		}
		// Skip file if it's a directory or has no file info
		if info == nil || info.IsDir() {
			return nil
		}
		// Skip file if it does not equal the given template Extension
		if !core.HasExtension(path, e.Extension) {
			return nil
		}
		// ./views/html/index.tmpl -> index
		name, err := core.TemplateName(e.Directory, path, e.Extension)
		if err != nil {
			return err
		}

		// Read the file
		// #gosec G304
		buf, err := core.ReadFile(path, e.FileSystem)
		if err != nil {
			return err
		}
		// Create new template associated with the current one
		// This enable use to invoke other templates {{ template .. }}
		tmpl, err := raymond.Parse(utils.UnsafeString(buf))
		if err != nil {
			return err
		}
		partials[name] = findPartials(utils.UnsafeString(buf))
		// Not global: engines may share helper names, and may override built-in ones.
		tmpl.RegisterHelpers(e.Funcmap)
		templates[name] = tmpl

		if e.Verbose {
			log.Printf("views: parsed template: %s\n", name)
		}
		return err
	}
	if e.FileSystem != nil {
		err = core.Walk(e.FileSystem, e.Directory, walkFn)
	} else {
		root := e.Directory
		if info, statErr := os.Lstat(root); statErr == nil && info.Mode()&os.ModeSymlink != 0 {
			// Walk follows a symlink only if the path ends in a separator.
			root += string(filepath.Separator)
		}
		err = filepath.Walk(root, walkFn)
	}
	if err != nil {
		return err
	}
	// Raymond resolves nested partials on the rendered template, so each one
	// needs all it can reach. If that is unknown, link every template.
	selfContained := make(map[string]bool, len(templates))
	for name, tmpl := range templates {
		reachable := make(map[string]bool)
		selfContained[name] = collectPartials(name, partials, reachable)
		if !selfContained[name] {
			for partial, partialTmpl := range templates {
				tmpl.RegisterPartialTemplate(partial, partialTmpl)
			}
			continue
		}
		for partial := range reachable {
			tmpl.RegisterPartialTemplate(partial, templates[partial])
		}
	}

	// Renders in flight keep the previous set, which is never written again.
	e.Templates, e.selfContained = templates, selfContained

	// A load that failed leaves Loaded unset, so the next render retries.
	e.Loaded = true
	return nil
}

// Render will render the template by name
func (e *Engine) Render(out io.Writer, name string, binding any, layout ...string) error {
	// Check if templates need to be loaded/reloaded
	if e.PreRenderCheck() {
		if err := e.Load(); err != nil {
			return err
		}
	}

	// Renders execute without the engine lock, so a helper may call Render again,
	// unless both templates need globalsMutex.
	e.Mutex.RLock()
	templates, selfContained := e.Templates, e.selfContained
	layoutName := e.LayoutName
	e.Mutex.RUnlock()

	if templates[name] == nil {
		return fmt.Errorf("render: template %s does not exist", name)
	}

	parsed, err := e.exec(name, templates, selfContained, binding)
	if err != nil {
		return fmt.Errorf("render: %w", err)
	}

	if len(layout) > 0 && layout[0] != "" {
		if templates[layout[0]] == nil {
			return fmt.Errorf("render: LayoutName %s does not exist", layout[0])
		}
		// Our own context: the embed key must not land in the caller's map.
		bind := layoutContext(binding)
		bind[layoutName] = raymond.SafeString(parsed)
		if parsed, err = e.exec(layout[0], templates, selfContained, bind); err != nil {
			return fmt.Errorf("render: %w", err)
		}
	}

	if _, err = out.Write(utils.UnsafeBytes(parsed)); err != nil {
		return fmt.Errorf("render: %w", err)
	}
	return nil
}

// exec evaluates a loaded template. Raymond parses a global source partial on
// first use with no lock of its own, so only self-contained ones run in parallel.
func (e *Engine) exec(name string, templates map[string]*raymond.Template, selfContained map[string]bool, binding any) (string, error) {
	if !selfContained[name] {
		e.globalsMutex.Lock()
		defer e.globalsMutex.Unlock()
	}
	return templates[name].Exec(binding)
}

// partialRefs lists the partials a template includes.
type partialRefs struct {
	names []string
	// set when a name may only be known while rendering
	dynamic bool
}

// findPartials returns the partials source includes. It scans the text, since
// raymond keeps the syntax tree private and parsing twice would slow loading.
func findPartials(source string) partialRefs {
	var refs partialRefs
	for _, match := range partialTag.FindAllStringSubmatch(source, -1) {
		if name := match[1] + match[2] + match[3]; name != "" {
			refs.names = append(refs.names, name)
		} else {
			refs.dynamic = true
		}
	}
	return refs
}

// collectPartials adds every partial name reaches to reachable, and reports
// whether all of them are known and loaded.
func collectPartials(name string, partials map[string]partialRefs, reachable map[string]bool) bool {
	refs, ok := partials[name]
	if !ok || refs.dynamic {
		return false
	}
	for _, partial := range refs.names {
		if reachable[partial] {
			continue
		}
		reachable[partial] = true
		if !collectPartials(partial, partials, reachable) {
			return false
		}
	}
	return true
}

// layoutContext returns a context the caller owns, in which a layout finds what
// raymond resolves on binding itself: map keys or struct members.
func layoutContext(binding any) map[string]any {
	val := reflect.ValueOf(binding)
	for (val.Kind() == reflect.Pointer || val.Kind() == reflect.Interface) && !val.IsNil() {
		val = val.Elem()
	}
	if val.Kind() != reflect.Struct {
		return core.NewViewContext(binding, 1)
	}

	bind := make(map[string]any)
	// Raymond accepts firstName for FirstName.
	set := func(name string, value any) {
		first, size := utf8.DecodeRuneInString(name)
		bind[name] = value
		bind[string(unicode.ToLower(first))+name[size:]] = value
	}

	// In raymond's order of precedence, lowest first: tags, fields, methods.
	typ := val.Type()
	for i := range typ.NumField() {
		field := typ.Field(i)
		tag := field.Tag.Get("handlebars")
		if _, taken := bind[tag]; tag != "" && !taken && field.IsExported() {
			bind[tag] = val.Field(i).Interface()
		}
	}
	for _, field := range reflect.VisibleFields(typ) {
		if !field.IsExported() {
			continue
		}
		// Fails for a field promoted through a nil pointer.
		if value, err := val.FieldByIndexErr(field.Index); err == nil {
			set(field.Name, value.Interface())
		}
	}
	if val.CanAddr() {
		val = val.Addr()
	}
	for i := range val.NumMethod() {
		set(val.Type().Method(i).Name, val.Method(i).Interface())
	}
	return bind
}
