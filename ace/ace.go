package ace

import (
	"errors"
	"fmt"
	"html/template"
	"io"
	"log"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	core "github.com/gofiber/template/v2"
	"github.com/yosssi/ace"
)

// Engine struct
type Engine struct {
	core.Engine
	// templates
	Templates *template.Template
	// pristine is never executed - an executed set cannot be cloned. pool
	// recycles the layoutRender clones and their escape work.
	pristine *template.Template
	pool     *sync.Pool
}

// New returns an Ace render engine for Fiber
func New(directory, extension string) *Engine {
	engine := &Engine{
		Engine: core.Engine{
			Left:       "{{",
			Right:      "}}",
			Directory:  directory,
			Extension:  extension,
			LayoutName: "embed",
			Funcmap:    make(map[string]any),
		},
	}
	engine.AddFunc(engine.LayoutName, layoutUnexpected)
	return engine
}

// NewFileSystem returns an Ace render engine for Fiber with file system
func NewFileSystem(fs http.FileSystem, extension string) *Engine {
	engine := &Engine{
		Engine: core.Engine{
			Left:       "{{",
			Right:      "}}",
			Directory:  "/",
			FileSystem: fs,
			Extension:  extension,
			LayoutName: "embed",
			Funcmap:    make(map[string]any),
		},
	}
	engine.AddFunc(engine.LayoutName, layoutUnexpected)
	return engine
}

// layoutUnexpected is the layout function outside a layout render - the
// (string, error) shape makes html/template fail the call instead of printing it.
func layoutUnexpected() (string, error) {
	return "", errors.New("content called unexpectedly")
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
		return "", errors.New("content embedded recursively")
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
	// render. No file can be named "/", so no template replaces the root.
	templates := template.New("/")

	// A function registered under the layout name wins over the sentinel.
	funcs := template.FuncMap{e.LayoutName: layoutUnexpected}
	maps.Copy(funcs, e.Funcmap)

	templates.Delims(e.Left, e.Right)
	templates.Funcs(funcs)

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
		// Both steps need the options: ace's helpers write actions with the delimiters.
		opts := &ace.Options{
			Extension:  strings.TrimPrefix(e.Extension, "."),
			FuncMap:    funcs,
			DelimLeft:  e.Left,
			DelimRight: e.Right,
		}
		src := ace.NewSource(ace.NewFile(name, buf), ace.NewFile("", nil), nil)
		rslt, err := ace.ParseSource(src, opts)
		if err != nil {
			return err
		}
		// Compiling into the set keeps what the file defines and ace's HTML function.
		if _, err = ace.CompileResultWithTemplate(templates.New(name), rslt, opts); err != nil {
			return err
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
			set.Funcs(template.FuncMap{layoutName: render.embed})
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
