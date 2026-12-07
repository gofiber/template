package jinja

import (
	"fmt"
	"io"
	"log"
	"maps"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	core "github.com/gofiber/template/v2"
	"github.com/nikolalohinski/gonja/v2"
	"github.com/nikolalohinski/gonja/v2/builtins"
	"github.com/nikolalohinski/gonja/v2/config"
	"github.com/nikolalohinski/gonja/v2/exec"
	"github.com/nikolalohinski/gonja/v2/loaders"
)

type Engine struct {
	core.Engine
	autoEscape bool
	Templates  map[string]*exec.Template
}

func (e *Engine) initialize(directory, extension string, fs http.FileSystem) {
	e.Left = "{{"
	e.Right = "}}"
	e.Directory = directory
	e.Extension = extension
	e.LayoutName = "embed"
	e.Funcmap = make(map[string]any)
	e.autoEscape = true
	e.FileSystem = fs
}

func New(directory, extension string) *Engine {
	engine := &Engine{}
	engine.initialize(directory, extension, nil)
	return engine
}

func NewFileSystem(fs http.FileSystem, extension string) *Engine {
	engine := &Engine{}
	engine.initialize("/", extension, fs)
	return engine
}

func (e *Engine) SetAutoEscape(autoEscape bool) {
	e.Mutex.Lock()
	e.autoEscape = autoEscape
	e.Loaded = false
	e.Mutex.Unlock()
}

func (e *Engine) Load() error {
	e.Mutex.Lock()
	defer e.Mutex.Unlock()

	e.Loaded = false
	e.Templates = make(map[string]*exec.Template)

	files := make(viewLoader)
	walkFn := func(file string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info == nil || info.IsDir() || !core.HasExtension(file, e.Extension) {
			return nil
		}
		name, err := core.TemplateName(e.Directory, file, e.Extension)
		if err != nil {
			return err
		}
		buf, err := core.ReadFile(file, e.FileSystem)
		if err != nil {
			return err
		}
		files["/"+name+e.Extension] = string(buf)
		return nil
	}

	var err error
	if e.FileSystem != nil {
		err = core.Walk(e.FileSystem, e.Directory, walkFn)
	} else {
		err = filepath.Walk(e.Directory, walkFn)
	}
	if err != nil {
		return err
	}

	cfg := config.New()
	cfg.AutoEscape = e.autoEscape
	if e.Left != "" {
		cfg.VariableStartString = e.Left
	}
	if e.Right != "" {
		cfg.VariableEndString = e.Right
	}

	env := &exec.Environment{
		Context:           gonja.DefaultContext.Inherit().Update(exec.NewContext(maps.Clone(e.Funcmap))),
		Filters:           builtins.Filters,
		Tests:             builtins.Tests,
		ControlStructures: builtins.ControlStructures,
		Methods:           builtins.Methods,
	}

	for key := range files {
		tmpl, err := exec.NewTemplate(key, cfg, files, env)
		if err != nil {
			return fmt.Errorf("jinja: %w", err)
		}
		name := strings.TrimSuffix(strings.TrimPrefix(key, "/"), e.Extension)
		e.Templates[name] = tmpl
		if e.Verbose {
			log.Printf("views: parsed template: %s\n", name)
		}
	}

	e.Loaded = true
	return nil
}

func (e *Engine) Render(out io.Writer, name string, binding any, layout ...string) error {
	if e.PreRenderCheck() {
		if err := e.Load(); err != nil {
			return err
		}
	}

	hasLayout := len(layout) > 0 && layout[0] != ""

	e.Mutex.RLock()
	tmpl, err := e.lookup(name, "template")
	var lay *exec.Template
	if err == nil && hasLayout {
		lay, err = e.lookup(layout[0], "layout")
	}
	layoutName := e.LayoutName
	e.Mutex.RUnlock()
	if err != nil {
		return err
	}

	if !hasLayout {
		rendered, err := tmpl.ExecuteToBytes(exec.NewContext(core.AcquireViewContext(binding)))
		if err != nil {
			return fmt.Errorf("jinja: %w", err)
		}
		_, err = out.Write(rendered)
		return err
	}

	bind := core.NewViewContext(binding, 1)
	parsed, err := tmpl.ExecuteToString(exec.NewContext(bind))
	if err != nil {
		return fmt.Errorf("jinja: %w", err)
	}
	bind[layoutName] = exec.AsSafeValue(parsed)
	rendered, err := lay.ExecuteToBytes(exec.NewContext(bind))
	if err != nil {
		return fmt.Errorf("jinja: %w", err)
	}
	_, err = out.Write(rendered)
	return err
}

func (e *Engine) lookup(name, kind string) (*exec.Template, error) {
	tmpl, ok := e.Templates[name]
	if !ok {
		return nil, fmt.Errorf("%s %s does not exist", kind, name)
	}
	return tmpl, nil
}

type viewLoader map[string]string

func (l viewLoader) Resolve(name string) (string, error) {
	cleaned := path.Clean(strings.TrimPrefix(name, "/"))
	resolved := "/" + cleaned
	if _, ok := l[resolved]; !ok || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("jinja: template %s does not exist", name)
	}
	return resolved, nil
}

func (l viewLoader) Read(name string) (io.Reader, error) {
	resolved, err := l.Resolve(name)
	if err != nil {
		return nil, err
	}
	return strings.NewReader(l[resolved]), nil
}

func (l viewLoader) Inherit(string) (loaders.Loader, error) {
	return l, nil
}
