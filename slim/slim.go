package slim

import (
	"bytes"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sync"

	core "github.com/gofiber/template/v2"
	"github.com/mattn/go-slim"
	"github.com/valyala/bytebufferpool"
)

// Engine struct
type Engine struct {
	core.Engine
	// templates
	Templates map[string]*slim.Template
	// what Load knows about the templates it parsed
	pages    map[*slim.Template]page
	includes *includer
	// *slim.Template -> *sync.Mutex, for templates Load did not parse
	ownLocks sync.Map
}

type slimFunc = func(...slim.Value) (slim.Value, error)

// New returns a Slim render engine for Fiber
func New(directory, extension string) *Engine {
	return newEngine(directory, extension, nil)
}

// NewFileSystem returns a Slim render engine for Fiber with file system
func NewFileSystem(fs http.FileSystem, extension string) *Engine {
	return newEngine("/", extension, fs)
}

// newEngine creates a new Engine instance with common initialization logic.
func newEngine(directory, extension string, fs http.FileSystem) *Engine {
	engine := &Engine{
		Engine: core.Engine{
			Left:       "{{",
			Right:      "}}",
			Directory:  directory,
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

	e.Loaded = false
	// Built aside: a render that is past its own load must not see half a set.
	templates := make(map[string]*slim.Template)
	pages := make(map[*slim.Template]page)

	workDir, err := os.Getwd()
	if err != nil {
		workDir = "" // includes resolve against whatever it is by then
	}
	includes := &includer{
		directory: e.Directory,
		fs:        e.FileSystem,
		workDir:   workDir,
		views:     make(map[string][]byte),
	}
	_, ownRender := e.Funcmap["render"]

	// Loop trough each Directory and register template files
	walkFn := func(path string, info os.FileInfo, err error) error {
		// Return error if exist
		if err != nil {
			return err
		}
		// Skip file if it's a Directory or has no file info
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
		tmpl, err := slim.Parse(bytes.NewReader(buf))
		if err != nil {
			return err
		}

		// Init func map, shared by all templates
		if includes.funcs == nil {
			includes.funcs = newFuncMap(e.Funcmap)
		}
		tmpl.FuncMap(includes.funcs)
		templates[name] = tmpl

		file := name + e.Extension
		includes.views[file] = buf
		// A registered render replaces go-slim's, so nothing gets included.
		pages[tmpl] = page{
			file:           file,
			includesOthers: !ownRender && bytes.Contains(buf, []byte("render")),
			customTag:      !ownRender && customTag.Match(buf),
		}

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

	// A load that failed leaves Loaded unset, so the next render retries.
	e.Templates, e.pages, e.includes = templates, pages, includes
	e.Loaded = true
	return nil
}

func newFuncMap(funcmap map[string]any) slim.Funcs {
	funcs := make(slim.Funcs, len(funcmap))
	for key, val := range funcmap {
		switch fn := val.(type) {
		case slim.Func:
			funcs[key] = fn
		case slimFunc:
			funcs[key] = fn
		default:
			panic("slim: function must be compatible with slim.Func type. Slim does not support other types")
		}
	}
	return funcs
}

// Render will render the template by name
func (e *Engine) Render(out io.Writer, name string, binding any, layout ...string) error {
	// Check if templates need to be loaded/reloaded
	if e.PreRenderCheck() {
		if err := e.Load(); err != nil {
			return err
		}
	}

	// Nothing below writes to a loaded template, so the lock covers the lookups
	// only and a template function may call Render again.
	e.Mutex.RLock()
	tmpl := e.lookup(name)
	var lay view
	hasLayout := len(layout) > 0 && layout[0] != ""
	if hasLayout {
		lay = e.lookup(layout[0])
	}
	layoutName := e.LayoutName
	e.Mutex.RUnlock()

	if tmpl.tmpl == nil {
		return fmt.Errorf("render: template %s does not exist", name)
	}

	binding = resolveBinding(binding)
	if !hasLayout {
		return tmpl.execute(out, binding)
	}
	if lay.tmpl == nil {
		return fmt.Errorf("render: LayoutName %s does not exist", layout[0])
	}

	buf := bytebufferpool.Get()
	defer bytebufferpool.Put(buf)
	if err := tmpl.execute(buf, binding); err != nil {
		return err
	}
	// Our own context: the caller's map must not be written to.
	bind := core.NewViewContext(binding, 1)
	bind[layoutName] = buf.String()
	return lay.execute(out, bind)
}

// customTag matches a line whose first word may be a custom tag such as "box:".
// go-slim skips any Unicode space in front of it.
var customTag = regexp.MustCompile(`(?m)^[\s\v\p{Z}\x{85}]*[^\s:]*:`)

// page is a template parsed by Load.
type page struct {
	file string
	// calls render
	includesOthers bool
	// may have a custom renderer, which can reach go-slim's render
	customTag bool
}

// view is a template looked up for one render.
type view struct {
	page
	tmpl     *slim.Template
	includes *includer
	// set for a template Load did not parse
	lock *sync.Mutex
}

// lookup needs the engine's lock; the view it returns doesn't.
func (e *Engine) lookup(name string) view {
	tmpl := e.Templates[name]
	page, loaded := e.pages[tmpl]
	v := view{page: page, tmpl: tmpl, includes: e.includes}
	if tmpl != nil && !loaded {
		lock, _ := e.ownLocks.LoadOrStore(tmpl, new(sync.Mutex))
		v.lock, _ = lock.(*sync.Mutex) //nolint:errcheck // Only *sync.Mutex is stored
	}
	return v
}

func (v view) execute(out io.Writer, binding any) error {
	if v.lock != nil {
		// go-slim's render caches includes on the template without a lock.
		v.lock.Lock()
		defer v.lock.Unlock()
		return v.tmpl.Execute(out, binding)
	}
	if !v.includesOthers && !v.customTag || definesRender(binding) {
		return v.tmpl.Execute(out, binding)
	}
	if v.includesOthers {
		return v.includes.execute(out, v.file, binding)
	}

	// go-slim's own render would write to the shared template.
	bind := core.NewViewContext(binding, 1)
	bind["render"] = func(name string) error {
		return v.includes.execute(out, name, binding)
	}
	return v.tmpl.Execute(out, bind)
}

// resolveBinding follows a pointer and turns a struct into a map of its exported
// fields: go-slim ignores the former and panics on unexported fields.
func resolveBinding(binding any) any {
	val := reflect.ValueOf(binding)
	if val.Kind() == reflect.Pointer {
		if val.IsNil() {
			return nil
		}
		val = val.Elem()
		binding = val.Interface()
	}
	if val.Kind() != reflect.Struct {
		return binding
	}

	fields := make(map[string]any, val.NumField())
	for field, value := range val.Fields() {
		if field.IsExported() {
			fields[field.Name] = value.Interface()
		}
	}
	return fields
}
