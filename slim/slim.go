package slim

import (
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
	// Published only once complete, so a failed reload keeps the previous set.
	templates := make(map[string]*slim.Template)

	workDir, err := os.Getwd()
	if err != nil {
		workDir = "" // partials resolve against whatever it is by then
	}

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
		tmpl, err := slim.ParseFS(viewFS{directory: e.Directory, workDir: workDir, files: e.FileSystem, template: buf}, "")
		if err != nil {
			return err
		}

		// Init func map
		newFuncMap := make(slim.Funcs, len(e.Funcmap))
		for key, val := range e.Funcmap {
			switch fn := val.(type) {
			case slim.Func:
				newFuncMap[key] = fn
			case slimFunc:
				newFuncMap[key] = fn
			default:
				panic("slim: function must be compatible with slim.Func type. Slim does not support other types")
			}
		}
		tmpl.FuncMap(newFuncMap)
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

	// A load that failed leaves Loaded unset, so the next render retries.
	e.Templates = templates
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

	// Exclusive: go-slim's Execute writes nested templates into engine state.
	e.Mutex.Lock()
	defer e.Mutex.Unlock()

	tmpl := e.Templates[name]
	if tmpl == nil {
		return fmt.Errorf("render: template %s does not exist", name)
	}
	binding = resolveBinding(binding)

	if len(layout) > 0 && layout[0] != "" {
		buf := bytebufferpool.Get()
		defer bytebufferpool.Put(buf)
		if err := tmpl.Execute(buf, binding); err != nil {
			return err
		}
		// Our own context: the caller's map must not be written to.
		bind := core.NewViewContext(binding, 1)
		bind[e.LayoutName] = buf.String()
		lay := e.Templates[layout[0]]
		if lay == nil {
			return fmt.Errorf("render: LayoutName %s does not exist", layout[0])
		}
		return lay.Execute(out, bind)
	}
	return tmpl.Execute(out, binding)
}

// resolveBinding follows a pointer and turns a struct into a map of its exported
// fields: go-slim ignores the former and panics on unexported fields.
func resolveBinding(binding any) any {
	val := reflect.ValueOf(binding)
	if val.Kind() == reflect.Pointer {
		val = val.Elem()
		if val.Kind() == reflect.Interface {
			val = val.Elem()
		}
	}
	if !val.IsValid() {
		return nil
	}
	if val.Kind() != reflect.Struct {
		return val.Interface()
	}

	// Not copied as a whole: a lock or what it guards may change meanwhile.
	fields := make(map[string]any, val.NumField())
	for field, value := range val.Fields() {
		if field.IsExported() {
			fields[field.Name] = value.Interface()
		}
	}
	return fields
}
