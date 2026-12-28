package jet

import (
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"reflect"

	"github.com/CloudyKit/jet/v6"
	"github.com/CloudyKit/jet/v6/loaders/httpfs"
	core "github.com/gofiber/template/v2"
	"github.com/gofiber/utils/v2"
)

// Engine struct
type Engine struct {
	core.Engine
	// templates
	Templates *jet.Set
}

// New returns a Jet render engine for Fiber
func New(directory, extension string) *Engine {
	// jet library does not export or give us any option to modify the file extension
	if extension != ".html.jet" && extension != ".jet.html" && extension != ".jet" {
		log.Fatalf("%s Extension is not a valid jet engine ['.html.jet', .jet.html', '.jet']", extension) //nolint:revive // this is not an issue
	}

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

// NewFileSystem returns a Jet render engine for Fiber with file system
func NewFileSystem(fs http.FileSystem, extension string) *Engine {
	// jet library does not export or give us any option to modify the file extension
	if extension != ".html.jet" && extension != ".jet.html" && extension != ".jet" {
		log.Fatalf("%s Extension is not a valid jet engine ['.html.jet', .jet.html', '.jet']", extension) //nolint:revive // this is not an issue
	}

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

// fsLoader is jet's httpfs loader, except that a directory is not a template:
// users.jet is found next to users/.
type fsLoader struct {
	jet.Loader
	fs http.FileSystem
}

// Exists implements jet.Loader.
func (l fsLoader) Exists(name string) bool {
	file, err := l.fs.Open(name)
	if err != nil {
		return false
	}
	defer file.Close() //nolint:errcheck // only read from

	info, err := file.Stat()
	return err == nil && !info.IsDir()
}

// Load parses the templates to the engine.
func (e *Engine) Load() error {
	// race safe
	e.Mutex.Lock()
	defer e.Mutex.Unlock()

	e.Loaded = false
	// parse templates
	// e.Templates = jet.NewHTMLSet(e.Directory)
	var loader jet.Loader
	var err error
	opts := []jet.Option{jet.WithDelims(e.Left, e.Right)}

	if e.FileSystem != nil {
		loader, err = httpfs.NewLoader(e.FileSystem)
		if err != nil {
			return err
		}
		loader = fsLoader{Loader: loader, fs: e.FileSystem}
	} else {
		loader = jet.NewInMemLoader()
		// The walk registers every name a template goes by. Trying extensions
		// would let a cached page.html.jet answer for page.
		opts = append(opts, jet.WithTemplateNameExtensions([]string{""}))
	}

	if e.Verbose {
		opts = append(opts, jet.InDevelopmentMode())
	}
	templates := jet.NewSet(loader, opts...)

	for name, fn := range e.Funcmap {
		templates.AddGlobal(name, fn)
	}

	walkFn := func(path string, info os.FileInfo, err error) error {
		l := loader.(*jet.InMemLoader) //nolint:errcheck,forcetypeassert // check line 106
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

		// Found with and without the extension, as with a file system.
		l.Set(name+e.Extension, utils.UnsafeString(buf))
		l.Set(name, utils.UnsafeString(buf))
		if e.Verbose {
			log.Printf("views: parsed template: %s\n", name)
		}

		return err
	}

	if _, ok := loader.(*jet.InMemLoader); ok {
		root := e.Directory
		if info, statErr := os.Lstat(root); statErr == nil && info.Mode()&os.ModeSymlink != 0 {
			// Walk follows a symlink only if the path ends in a separator.
			root += string(filepath.Separator)
		}
		if err := filepath.Walk(root, walkFn); err != nil {
			return err
		}
	}

	// A load that failed leaves Loaded unset, so the next render retries, and
	// keeps the previous set for the renders still using it.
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

	// Renders execute lock-free on this snapshot: a load builds a new set, and a
	// template function may itself call Render again.
	e.Mutex.RLock()
	templates, layoutName := e.Templates, e.LayoutName
	e.Mutex.RUnlock()

	tmpl, err := templates.GetTemplate(name)
	if err != nil || tmpl == nil {
		return fmt.Errorf("render: template %s could not be Loaded: %w", name, err)
	}

	if len(layout) > 0 && layout[0] != "" {
		lay, err := templates.GetTemplate(layout[0])
		if err != nil {
			return err
		}

		// Our own VarMap: the embed closure must not land in the caller's.
		bind := jetVarMap(binding, 1)
		var renderingError error
		var embedded bool
		bind.SetFunc(layoutName, func(args jet.Arguments) reflect.Value {
			// A self-embedding page would recurse until the stack overflows.
			if embedded {
				panic(errors.New("content embedded recursively"))
			}
			embedded = true
			// Deferred, as jet lets a panic that is not an error through Execute.
			defer func() { embedded = false }()
			// The runtime's writer is not out while the layout is in a try block.
			err := tmpl.Execute(args.Runtime().Writer, bind, nil)
			if err != nil {
				// Panicking is how a jet function fails the template calling it.
				renderingError = err
				panic(err)
			}
			return reflect.Value{}
		})
		err = lay.Execute(out, bind, nil)
		// A try block in the layout must not hide that the page failed.
		if renderingError != nil {
			return renderingError
		}
		return err
	}

	return tmpl.Execute(out, jetVarMap(binding, 0), nil)
}

// jetVarMap resolves binding into a VarMap the engine owns - jet assigns back
// into the map it is handed, so a caller-supplied one is copied, never shared.
func jetVarMap(binding any, extra int) jet.VarMap {
	if caller, ok := binding.(jet.VarMap); ok {
		bind := make(jet.VarMap, len(caller)+extra)
		maps.Copy(bind, caller)
		return bind
	}

	// Filled straight from the binding, skipping an intermediate map.
	bind := make(jet.VarMap, core.ViewContextLen(binding)+extra)
	core.RangeViewContext(binding, func(key string, value any) {
		bind.Set(key, value)
	})
	return bind
}
