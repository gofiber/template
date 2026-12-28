package amber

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
	"sync"

	"github.com/eknkc/amber"
	core "github.com/gofiber/template/v2"
)

// funcMapMu guards amber.FuncMap, which the compiler reads and every engine shares.
var funcMapMu sync.Mutex

// Engine struct
type Engine struct {
	core.Engine
	// templates
	Templates map[string]*template.Template
	// pristine holds never-executed copies - an executed template cannot be
	// cloned. pools recycles the layout-render clones and their escape work.
	pristine map[string]*template.Template
	pools    map[string]*sync.Pool
}

// New returns an Amber render engine for Fiber
func New(directory, extension string) *Engine {
	engine := &Engine{
		Engine: core.Engine{
			Directory:  directory,
			Extension:  extension,
			LayoutName: "embed",
			Funcmap:    make(map[string]any),
		},
	}
	engine.AddFunc(engine.LayoutName, layoutUnexpected)
	return engine
}

// NewFileSystem returns an Amber render engine for Fiber with file system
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
	engine.AddFunc(engine.LayoutName, layoutUnexpected)
	return engine
}

// layoutUnexpected is the layout function outside a layout render - the
// (string, error) shape makes html/template fail the call instead of printing it.
func layoutUnexpected() (string, error) {
	return "", errors.New("layoutName called unexpectedly")
}

// layoutClone is a private copy of a layout whose layout function, bound once
// under name, renders the page of the render that currently holds the clone.
type layoutClone struct {
	tmpl    *template.Template
	page    *template.Template
	out     io.Writer
	binding any
	name    string
}

func (l *layoutClone) embed() (string, error) {
	return "", l.page.Execute(l.out, l.binding)
}

// importFS serves amber's imports, which arrive with OS separators and whose
// files amber reads to the end but never closes.
type importFS struct {
	http.FileSystem
}

// Open implements http.FileSystem.
func (fs importFS) Open(name string) (http.File, error) {
	file, err := fs.FileSystem.Open(filepath.ToSlash(name))
	if err != nil {
		return nil, err //nolint:wrapcheck // amber adds the file name
	}
	return importFile{file}, nil
}

// importFile closes itself once a read reports EOF or fails.
type importFile struct {
	http.File
}

func (f importFile) Read(p []byte) (int, error) {
	n, err := f.File.Read(p)
	if err != nil {
		_ = f.Close() //nolint:errcheck // nothing was written
	}
	return n, err //nolint:wrapcheck // io.ReadAll compares against io.EOF
}

// Load parses the templates to the engine.
func (e *Engine) Load() error {
	// race safe
	e.Mutex.Lock()
	defer e.Mutex.Unlock()

	e.Loaded = false
	// Published only once complete: a render that passed PreRenderCheck before a
	// failing reload still looks its template up.
	templates := make(map[string]*template.Template)

	// Amber only compiles against its global func map, so this engine's functions
	// go in for the duration of the load.
	funcMapMu.Lock()
	defaults := amber.FuncMap
	defer func() {
		amber.FuncMap = defaults //nolint:reassign // restored under funcMapMu
		funcMapMu.Unlock()
	}()

	funcs := template.FuncMap{}
	maps.Copy(funcs, defaults)
	// Layout may have renamed the layout function; a registered one still wins.
	funcs[e.LayoutName] = layoutUnexpected
	maps.Copy(funcs, e.Funcmap)

	amber.FuncMap = funcs //nolint:reassign // guarded by funcMapMu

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
		// Create new template associated with the current one
		// This enable use to invoke other templates {{ template .. }}
		option := amber.DefaultOptions
		if e.FileSystem != nil {
			option.VirtualFilesystem = importFS{e.FileSystem}
		}
		tmpl, err := amber.CompileData(buf, name, option)
		if err != nil {
			return err
		}
		templates[name] = tmpl

		if e.Verbose {
			log.Printf("views: parsed template: %s\n", name)
		}
		return err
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
	pristine := make(map[string]*template.Template, len(templates))
	pools := make(map[string]*sync.Pool, len(templates))
	for name, tmpl := range templates {
		if pristine[name], err = tmpl.Clone(); err != nil {
			return err
		}
		pools[name] = &sync.Pool{}
	}
	e.Templates, e.pristine, e.pools = templates, pristine, pools

	// A load that failed leaves Loaded unset, so the next render retries.
	e.Loaded = true
	return nil
}

// Render will execute the template name along with the given values.
func (e *Engine) Render(out io.Writer, name string, binding any, layout ...string) error {
	// Check if templates need to be loaded/reloaded
	if e.PreRenderCheck() {
		if err := e.Load(); err != nil {
			return err
		}
	}

	// Renders execute lock-free on this snapshot: the maps are immutable once
	// loaded, and a template function may itself call Render again.
	e.Mutex.RLock()
	templates, pristine, pools := e.Templates, e.pristine, e.pools
	layoutName := e.LayoutName
	e.Mutex.RUnlock()

	if len(layout) > 0 && layout[0] != "" {
		tmpl := templates[name]
		if tmpl == nil {
			return fmt.Errorf("render: template %s does not exist", name)
		}

		// The layout function needs this render's writer, so it goes into a private clone.
		pool := pools[layout[0]]
		var lay *layoutClone
		if pool != nil {
			if pooled, ok := pool.Get().(*layoutClone); ok && pooled.name == layoutName {
				lay = pooled
			}
		}
		if lay == nil {
			pl := pristine[layout[0]]
			if pl == nil {
				pl = templates[layout[0]]
			}
			if pl == nil {
				return fmt.Errorf("render: LayoutName %s does not exist", layout[0])
			}
			clone, err := pl.Clone()
			if err != nil {
				return fmt.Errorf("render: %w", err)
			}
			lay = &layoutClone{tmpl: clone, name: layoutName}
			clone.Funcs(map[string]any{layoutName: lay.embed})
		}
		lay.page, lay.out, lay.binding = tmpl, out, binding
		if pool != nil {
			// A pooled clone must not hold on to this render.
			defer func() {
				lay.page, lay.out, lay.binding = nil, nil, nil
				pool.Put(lay)
			}()
		}
		return lay.tmpl.Execute(out, binding)
	}

	tmpl := templates[name]
	if tmpl == nil {
		return fmt.Errorf("render: template %s does not exist", name)
	}
	return tmpl.Execute(out, binding)
}
