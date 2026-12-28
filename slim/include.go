package slim

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"sync"

	core "github.com/gofiber/template/v2"
	"github.com/mattn/go-slim"
	"github.com/mattn/go-slim/vm"
)

// maxIncludeDepth stops a template that includes itself before the stack does.
const maxIncludeDepth = 1000

// includer renders the templates of one load that may call go-slim's render.
//
// go-slim caches includes on the running template, so that one can't be shared.
// Each render borrows a runner instead, which keeps its includes parsed.
type includer struct {
	directory string
	fs        http.FileSystem
	workDir   string
	funcs     slim.Funcs
	// loaded views by path relative to the views root, read-only after Load
	views map[string][]byte
	// name given to render -> *partial, so each one is resolved and read once
	partials sync.Map
	runners  sync.Pool
}

// partial is a resolved include.
type partial struct {
	key string
	src []byte
}

// runner is used by one render at a time.
type runner struct {
	*includer
	tmpl *slim.Template
	// source of the template go-slim is about to open
	src   []byte
	page  *partial
	depth int
}

func (i *includer) execute(out io.Writer, name string, binding any) error {
	page, err := i.resolve(name)
	if err != nil {
		return err
	}

	r, ok := i.runners.Get().(*runner)
	if !ok {
		// Only a renderer gets to see the VM, so a lone custom tag starts the page.
		r = &runner{includer: i, src: []byte("page:")}
		tmpl, err := slim.ParseFS(r, "page")
		if err != nil {
			return err
		}
		tmpl.FuncMap(i.funcs)
		tmpl.RegisterRenderer("page", r.start)
		r.tmpl = tmpl
	}

	r.page, r.depth = page, 0
	err = r.tmpl.Execute(out, binding)
	i.runners.Put(r)
	return err
}

// start replaces go-slim's render, which prints its errors, and runs the page.
func (r *runner) start(_ io.Writer, _ *slim.Node, v *vm.VM) error {
	val, _ := v.Get("render")
	render, ok := val.(func(string) error)
	if !ok {
		return errors.New("render: go-slim provides no render function")
	}

	v.Set("render", func(name string) (any, error) {
		if r.depth == maxIncludeDepth {
			return nil, fmt.Errorf("render: partial %q is nested too deeply", name)
		}
		inc, err := r.resolve(name)
		if err != nil {
			return nil, err
		}
		r.src = inc.src
		r.depth++
		err = render(inc.key)
		r.depth--
		return nil, err
	})

	r.src = r.page.src
	return render(r.page.key)
}

// resolve finds an include among the views first, then below the working directory.
func (i *includer) resolve(name string) (*partial, error) {
	if cached, ok := i.partials.Load(name); ok {
		if inc, ok := cached.(*partial); ok {
			return inc, nil
		}
	}

	view := path.Clean(filepath.ToSlash(name))
	inc := &partial{key: "views/" + view}
	var ok bool
	if inc.src, ok = i.readView(view); !ok {
		file := name
		if !filepath.IsAbs(file) {
			file = filepath.Join(i.workDir, file)
		}
		buf, err := os.ReadFile(file) // #nosec G304 -- the name comes from a template
		if err != nil {
			// Leave the server's path out of the message.
			if pathErr, ok := errors.AsType[*fs.PathError](err); ok {
				err = pathErr.Err
			}
			return nil, fmt.Errorf("render: partial %q: %w", name, err)
		}
		inc.key, inc.src = "files/"+file, buf
	}
	i.partials.Store(name, inc)
	return inc, nil
}

// readView returns a loaded view, or a file beside them with another extension.
func (i *includer) readView(view string) ([]byte, bool) {
	if src, ok := i.views[view]; ok {
		return src, true
	}
	if !fs.ValidPath(view) {
		return nil, false
	}

	file := filepath.Join(i.directory, view)
	if i.fs != nil {
		file = path.Join(i.directory, view)
	}
	src, err := core.ReadFile(file, i.fs)
	return src, err == nil
}

// Open implements fs.FS for go-slim, which asks for the template resolved last.
func (r *runner) Open(string) (fs.File, error) {
	return source{bytes.NewReader(r.src)}, nil
}

// source is a template held in memory.
type source struct {
	*bytes.Reader
}

func (source) Stat() (fs.FileInfo, error) { return nil, errors.ErrUnsupported }

func (source) Close() error { return nil }

// definesRender reports whether binding hides go-slim's render function.
func definesRender(binding any) bool {
	val := reflect.ValueOf(binding)
	if val.Kind() != reflect.Map || val.Type().Key().Kind() != reflect.String {
		return false
	}
	return val.MapIndex(reflect.ValueOf("render").Convert(val.Type().Key())).IsValid()
}
