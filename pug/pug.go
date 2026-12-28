package pug

import (
	"errors"
	"fmt"
	"html/template"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sync"

	"github.com/Joker/hpp"
	"github.com/Joker/jade"
	core "github.com/gofiber/template/v2"
)

// Engine struct
type Engine struct {
	core.Engine
	//  templates
	Templates *template.Template
	// pristine is never executed - an executed set cannot be cloned. pool
	// recycles the layoutRender clones and their escape work.
	pristine *template.Template
	pool     *sync.Pool
}

// New returns a Pug render engine for Fiber
func New(directory, extension string) *Engine {
	return newEngine(directory, extension, nil)
}

// NewFileSystem returns a Pug render engine for Fiber with file system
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
	// Add a default function that throws an error if called unexpectedly.
	// This can be useful for debugging or ensuring certain functions are used correctly.
	engine.AddFunc(engine.LayoutName, layoutUnexpected)
	return engine
}

// layoutUnexpected is the layout function outside a layout render - the
// (string, error) shape makes html/template fail the call instead of printing it.
func layoutUnexpected() (string, error) {
	return "", errors.New("layoutName called unexpectedly")
}

// layoutRender is a clone whose layout function is bound once and reads the
// current render from here.
type layoutRender struct {
	set        *template.Template
	layoutName string
	page       *template.Template
	out        io.Writer
	binding    any
}

// embed is the layout function. The page is unset while it executes, because a
// page that embeds itself would recurse without end.
func (r *layoutRender) embed() (string, error) {
	page := r.page
	if page == nil {
		return "", errors.New("layout embedded recursively")
	}
	r.page = nil
	err := page.Execute(r.out, r.binding)
	r.page = page
	return "", err
}

// Load parses the templates to the engine.
func (e *Engine) Load() error {
	// race safe
	e.Mutex.Lock()
	defer e.Mutex.Unlock()

	e.Loaded = false
	// Built aside, so a failed load never exposes a half-filled set to a running
	// render. No template can be named "/", so none replaces the root.
	templates := template.New("/")

	// Set template settings
	templates.Delims(e.Left, e.Right)
	// Layout may have renamed the layout function; one the user registered wins.
	templates.Funcs(map[string]any{e.LayoutName: layoutUnexpected})
	templates.Funcs(e.Funcmap)

	walkFn := func(path string, info os.FileInfo, err error) error {
		// Return error if exist
		if err != nil {
			return err
		}
		// Skip file if it's a directory or has no file info
		if info == nil || info.IsDir() {
			return nil
		}
		// Skip file if it does not equal the given template extension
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
		pug, err := compile(path, buf, e.FileSystem)
		if err != nil {
			return err
		}
		tmpl := templates.New(name)
		if _, err = tmpl.Parse(prettyPrint(pug)); err != nil {
			// hpp breaks lines at tags inside quoted strings too; the markup it
			// was given may still parse.
			if _, rawErr := tmpl.Parse(pug); rawErr != nil {
				return err
			}
		}

		if e.Verbose {
			log.Printf("views: parsed template: %s\n", name)
		}
		return nil
	}

	var err error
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
	pristine, err := templates.Clone()
	if err != nil {
		return err
	}
	e.Templates, e.pristine, e.pool = templates, pristine, &sync.Pool{}

	// A load that failed leaves Loaded unset, so the next render retries.
	e.Loaded = true
	return nil
}

// compile turns pug into html/template source. jade panics on some templates,
// which has to fail the load rather than the process.
func compile(path string, src []byte, fs http.FileSystem) (out string, err error) { //nolint:nonamedreturns // set by the deferred recover
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("failed to compile %s: %v", path, r)
		}
	}()
	if fs != nil {
		return jade.ParseWithFileSystem(path, src, includeFS{fs})
	}
	return jade.Parse(path, src)
}

// prettyPrint indents markup. hpp panics when more tags are closed than opened,
// as in a footer partial; such markup is returned as it is.
func prettyPrint(markup string) (out string) { //nolint:nonamedreturns // set by the deferred recover
	defer func() {
		if recover() != nil {
			out = markup
		}
	}()
	return hpp.PrPrint(markup)
}

// includeFS resolves includes without an extension. jade looks for those on
// disk, even when it reads from a file system.
type includeFS struct {
	http.FileSystem
}

// Open opens name, or name.jade or name.pug if name has no extension.
func (fs includeFS) Open(name string) (http.File, error) {
	file, err := fs.FileSystem.Open(name)
	if err == nil {
		return file, nil
	}
	if errors.Is(err, os.ErrNotExist) && filepath.Ext(name) == "" {
		for _, ext := range []string{".jade", ".pug"} {
			if file, extErr := fs.FileSystem.Open(name + ext); extErr == nil {
				return file, nil
			}
		}
	}
	return nil, fmt.Errorf("failed to open include: %w", err)
}

// Render will render the template by name
func (e *Engine) Render(out io.Writer, name string, binding any, layout ...string) error {
	// Check if templates need to be loaded/reloaded
	if e.PreRenderCheck() {
		if err := e.Load(); err != nil {
			return err
		}
	}

	// Renders execute lock-free on this snapshot: the sets are immutable once
	// loaded, and a template function may itself call Render again.
	e.Mutex.RLock()
	templates, pristine, pool := e.Templates, e.pristine, e.pool
	layoutName := e.LayoutName
	e.Mutex.RUnlock()

	if len(layout) > 0 && layout[0] != "" {
		// The layout function writes to this render's writer, so it needs a private clone.
		if pristine == nil {
			pristine = templates
		}
		var render *layoutRender
		if pool != nil {
			if pooled, ok := pool.Get().(*layoutRender); ok && pooled.layoutName == layoutName {
				render = pooled
			}
		}
		if render == nil {
			set, err := pristine.Clone()
			if err != nil {
				return fmt.Errorf("render: %w", err)
			}
			render = &layoutRender{set: set, layoutName: layoutName}
			set.Funcs(map[string]any{layoutName: render.embed})
		}
		if pool != nil {
			// The pool must not keep this render's writer and binding alive.
			defer func() {
				render.page, render.out, render.binding = nil, nil, nil
				pool.Put(render)
			}()
		}

		render.page = render.set.Lookup(name)
		if render.page == nil {
			return fmt.Errorf("render: template %s does not exist", name)
		}

		lay := render.set.Lookup(layout[0])
		if lay == nil {
			return fmt.Errorf("render: layout %s does not exist", layout[0])
		}

		render.out, render.binding = out, binding
		return lay.Execute(out, binding)
	}

	tmpl := templates.Lookup(name)
	if tmpl == nil {
		return fmt.Errorf("render: template %s does not exist", name)
	}

	return tmpl.Execute(out, binding)
}
