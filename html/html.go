package html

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

	core "github.com/gofiber/template/v2"
	"github.com/gofiber/utils/v2"
)

// Engine struct
type Engine struct {
	core.Engine
	// templates
	Templates *template.Template
	// pristine is never executed - an executed set cannot be cloned. pool
	// recycles the layout-render clones and their escape work.
	pristine *template.Template
	pool     *sync.Pool
	options  []string
}

// New returns a HTML render engine for Fiber
func New(directory, extension string) *Engine {
	return newEngine(directory, extension, nil)
}

// NewFileSystem returns a HTML render engine for Fiber with file system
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
	engine.AddFunc(engine.LayoutName, layoutUnexpected)
	return engine
}

// layoutUnexpected is the layout function outside a layout render - the
// (string, error) shape makes html/template fail the call instead of printing it.
func layoutUnexpected() (string, error) {
	return "", errors.New("layoutName called unexpectedly")
}

// Option sets html/template options such as "missingkey=error" for every
// template the engine loads. Set it before the first load, a loaded set keeps
// its options until the next reload. An unknown option panics.
func (e *Engine) Option(opts ...string) *Engine {
	template.New("").Option(opts...)
	e.Mutex.Lock()
	e.options = append(e.options, opts...)
	e.Mutex.Unlock()
	return e
}

// Load parses the templates to the engine.
func (e *Engine) Load() error {
	// race safe
	e.Mutex.Lock()
	defer e.Mutex.Unlock()
	if e.Loaded {
		return nil
	}

	// Published only once complete: a failed reload must not hand its partial
	// set to a concurrent render. No template file can be named "/", so none
	// replaces the root.
	templates := template.New("/")

	// Set template settings
	templates.Delims(e.Left, e.Right)
	// The parser needs the layout function under its current name; a function
	// registered under that name wins.
	templates.Funcs(map[string]any{e.LayoutName: layoutUnexpected})
	templates.Funcs(e.Funcmap)
	// Set on the root before parsing, so every template and clone inherits it.
	templates.Option(e.options...)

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
		_, err = templates.New(name).Parse(utils.UnsafeString(buf))
		if err != nil {
			return err
		}

		// Debugging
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
	pristine, err := templates.Clone()
	if err != nil {
		return err
	}
	e.Templates, e.pristine, e.pool = templates, pristine, &sync.Pool{}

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

	// Renders execute lock-free on this snapshot: the sets are immutable once
	// loaded, and a template function may itself call Render again.
	e.Mutex.RLock()
	templates, pristine, pool := e.Templates, e.pristine, e.pool
	layoutName := e.LayoutName
	e.Mutex.RUnlock()

	// Without a layout there is nothing to embed.
	if len(layout) == 0 || layout[0] == "" {
		tmpl := templates.Lookup(name)
		if tmpl == nil {
			return fmt.Errorf("render: template %s does not exist", name)
		}
		return tmpl.Execute(out, binding)
	}

	// The layout function writes to this render's writer, so it needs a private clone.
	if pristine == nil {
		pristine = templates
	}
	var set *layoutSet
	if pool != nil {
		// A set bound under an older LayoutName is dropped.
		if pooled, ok := pool.Get().(*layoutSet); ok && pooled.layoutName == layoutName {
			set = pooled
		}
	}
	if set == nil {
		clone, err := pristine.Clone()
		if err != nil {
			return fmt.Errorf("render: %w", err)
		}
		set = &layoutSet{templates: clone, layoutName: layoutName}
		clone.Funcs(map[string]any{layoutName: set.embed})
	}
	if pool != nil {
		defer func() {
			// Nothing of this render may stay reachable from the pool.
			clear(set.chain)
			set.chain, set.out, set.binding = set.chain[:0], nil, nil
			pool.Put(set)
		}()
	}

	tmpl := set.templates.Lookup(name)
	if tmpl == nil {
		return fmt.Errorf("render: template %s does not exist", name)
	}
	set.chain = append(set.chain, tmpl)
	for _, layName := range layout {
		if layName == "" {
			break
		}
		lay := set.templates.Lookup(layName)
		if lay == nil {
			return fmt.Errorf("render: LayoutName %s does not exist", layName)
		}
		set.chain = append(set.chain, lay)
	}
	set.out, set.binding, set.depth = out, binding, len(set.chain)-1
	return set.chain[set.depth].Execute(out, binding)
}

// layoutSet is a private clone of the templates for one layout render at a
// time. Its layout function is bound once and reads the render from here, so a
// render does not have to rebind it.
type layoutSet struct {
	templates  *template.Template
	layoutName string
	out        io.Writer
	binding    any
	// chain is the page followed by its layouts, innermost first; depth is the
	// index of the one executing.
	chain []*template.Template
	depth int
}

// embed is the layout function: it renders the next template inwards. The page
// has none, so a page that embeds itself fails.
func (s *layoutSet) embed() (string, error) {
	if s.depth == 0 {
		return layoutUnexpected()
	}
	s.depth--
	// A layout may embed more than once.
	defer func() { s.depth++ }()
	return "", s.chain[s.depth].Execute(s.out, s.binding)
}
