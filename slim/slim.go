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

	core "github.com/gofiber/template/v2"
	"github.com/mattn/go-slim"
	"github.com/valyala/bytebufferpool"
)

// Engine struct
type Engine struct {
	core.Engine
	// templates
	Templates map[string]*slim.Template
	// templates that may include others, by their path below the views root
	including map[*slim.Template]string
	includes  *includer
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
	including := make(map[*slim.Template]string)

	workDir, err := os.Getwd()
	if err != nil {
		workDir = "" // includes resolve against whatever it is by then
	}
	includes := &includer{workDir: workDir, views: make(map[string][]byte)}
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
		if !ownRender && bytes.Contains(buf, []byte("render")) {
			including[tmpl] = file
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
	e.Templates, e.including, e.includes = templates, including, includes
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
	page := e.lookup(name)
	var lay view
	hasLayout := len(layout) > 0 && layout[0] != ""
	if hasLayout {
		lay = e.lookup(layout[0])
	}
	layoutName := e.LayoutName
	e.Mutex.RUnlock()

	if page.tmpl == nil {
		return fmt.Errorf("render: template %s does not exist", name)
	}

	binding = resolveBinding(binding)
	if !hasLayout {
		return page.execute(out, binding)
	}
	if lay.tmpl == nil {
		return fmt.Errorf("render: LayoutName %s does not exist", layout[0])
	}

	buf := bytebufferpool.Get()
	defer bytebufferpool.Put(buf)
	if err := page.execute(buf, binding); err != nil {
		return err
	}
	// Our own context: the caller's map must not be written to.
	bind := core.NewViewContext(binding, 1)
	bind[layoutName] = buf.String()
	return lay.execute(out, bind)
}

// view is a template looked up for one render.
type view struct {
	tmpl     *slim.Template
	includes *includer
	// set if the template may include others
	file string
}

// lookup needs the engine's lock; the view it returns doesn't.
func (e *Engine) lookup(name string) view {
	tmpl := e.Templates[name]
	return view{tmpl: tmpl, includes: e.includes, file: e.including[tmpl]}
}

func (v view) execute(out io.Writer, binding any) error {
	if v.file == "" || definesRender(binding) {
		return v.tmpl.Execute(out, binding)
	}
	return v.includes.execute(out, v.file, binding)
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
