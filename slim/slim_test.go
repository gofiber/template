package slim

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/mattn/go-slim"
	"github.com/mattn/go-slim/vm"
)

func trim(str string) string {
	trimmed := strings.TrimSpace(regexp.MustCompile(`\s+`).ReplaceAllString(str, " "))
	trimmed = strings.ReplaceAll(trimmed, " <", "<")
	trimmed = strings.ReplaceAll(trimmed, "> ", ">")
	return trimmed
}

func Test_Render(t *testing.T) {
	t.Parallel()
	engine := New("./views", ".slim")
	require.NoError(t, engine.Load())

	// Partials
	var buf bytes.Buffer
	err := engine.Render(&buf, "index", map[string]interface{}{
		"Title": "Hello, World!",
	})
	require.NoError(t, err)

	expect := `<div><h2>Header</h2></div><h1>Hello, World!</h1><div><h2>Footer</h2></div>`
	result := trim(buf.String())
	require.Equal(t, expect, result)

	// Single
	buf.Reset()
	err = engine.Render(&buf, "errors/404", map[string]interface{}{
		"Title": "Hello, World!",
	})
	require.NoError(t, err)

	expect = `<h1>Hello, World!</h1>`
	result = trim(buf.String())
	require.Equal(t, expect, result)
}

func Test_Layout(t *testing.T) {
	t.Parallel()
	engine := New("./views", ".slim")
	require.NoError(t, engine.Load())

	var buf bytes.Buffer
	err := engine.Render(&buf, "index", map[string]interface{}{
		"Title": "Hello, World!",
	}, "layouts/main")
	require.NoError(t, err)

	expect := `<!doctype html><html><head><title>Main</title></head><body><div><div><h2>Header</h2></div><h1>Hello, World!</h1><div><h2>Footer</h2></div></div></body></html>`
	result := trim(buf.String())
	require.Equal(t, expect, result)
}

func Test_Empty_Layout(t *testing.T) {
	t.Parallel()
	engine := New("./views", ".slim")

	require.NoError(t, engine.Load())

	var buf bytes.Buffer
	err := engine.Render(&buf, "index", map[string]interface{}{
		"Title": "Hello, World!",
	}, "")
	require.NoError(t, err)

	expect := `<div><h2>Header</h2></div><h1>Hello, World!</h1><div><h2>Footer</h2></div>`
	result := trim(buf.String())
	require.Equal(t, expect, result)
}

// customMap stands in for named map types like fiber.Map.
type customMap map[string]interface{}

func Test_Layout_Binding(t *testing.T) {
	t.Parallel()

	dir, err := os.MkdirTemp(".", "")
	require.NoError(t, err)

	defer func() {
		err := os.RemoveAll(dir)
		require.NoError(t, err)
	}()

	err = os.WriteFile(dir+"/child.slim", []byte("h1 = Title\n"), 0o600)
	require.NoError(t, err)
	err = os.WriteFile(dir+"/layout.slim", []byte("div\n  p = Title\n  == embed\n"), 0o600)
	require.NoError(t, err)

	engine := New(dir, ".slim")
	require.NoError(t, engine.Load())

	expect := `<div><p>Hello, World!</p><div><h1>Hello, World!</h1></div></div>`

	// A named map binding has to reach the layout with its values intact.
	custom := customMap{"Title": "Hello, World!"}
	var buf bytes.Buffer
	err = engine.Render(&buf, "child", custom, "layout")
	require.NoError(t, err)
	require.Equal(t, expect, trim(buf.String()))
	require.Equal(t, customMap{"Title": "Hello, World!"}, custom)

	// Rendering must not write the embedded body back into the caller's binding.
	binding := map[string]interface{}{"Title": "Hello, World!"}
	buf.Reset()
	err = engine.Render(&buf, "child", binding, "layout")
	require.NoError(t, err)
	require.Equal(t, expect, trim(buf.String()))
	require.Equal(t, map[string]interface{}{"Title": "Hello, World!"}, binding)
}

func Test_FileSystem(t *testing.T) {
	t.Parallel()
	engine := NewFileSystem(http.Dir("./views"), ".slim")
	require.NoError(t, engine.Load())

	var buf bytes.Buffer
	err := engine.Render(&buf, "index", map[string]interface{}{
		"Title": "Hello, World!",
	}, "layouts/main")
	require.NoError(t, err)

	expect := `<!doctype html><html><head><title>Main</title></head><body><div><div><h2>Header</h2></div><h1>Hello, World!</h1><div><h2>Footer</h2></div></div></body></html>`
	result := trim(buf.String())
	require.Equal(t, expect, result)
}

func Test_Reload(t *testing.T) {
	t.Parallel()
	engine := NewFileSystem(http.Dir("./views"), ".slim")
	engine.Reload(true) // Optional. Default: false
	require.NoError(t, engine.Load())

	err := os.WriteFile("./views/ShouldReload.slim", []byte("p after ShouldReload\n"), 0o600)
	require.NoError(t, err)

	defer func() {
		err := os.WriteFile("./views/ShouldReload.slim", []byte("p before ShouldReload\n"), 0o600)
		require.NoError(t, err)
	}()

	require.NoError(t, engine.Load())

	var buf bytes.Buffer
	err = engine.Render(&buf, "ShouldReload", nil)
	require.NoError(t, err)

	expect := "<p>after ShouldReload</p>"
	result := trim(buf.String())
	require.Equal(t, expect, result)
}

func Test_AddFuncMap(t *testing.T) {
	t.Parallel()
	// Create a temporary directory
	dir, err := os.MkdirTemp(".", "")
	require.NoError(t, err)

	defer func() {
		err := os.RemoveAll(dir)
		require.NoError(t, err)
	}()

	// Create a temporary template file.
	err = os.WriteFile(dir+"/func_map.slim", []byte(`
h2 = lower(Var1)
p = upper(Var2)`), 0o600)
	require.NoError(t, err)

	engine := New(dir, ".slim")
	fm := map[string]interface{}{
		"lower": func(s ...slim.Value) (slim.Value, error) {
			slimvalue, ok := s[0].(string)
			require.True(t, ok)

			return strings.ToLower(slimvalue), nil
		},
		"upper": func(s ...slim.Value) (slim.Value, error) {
			slimvalue, ok := s[0].(string)
			require.True(t, ok)

			return strings.ToUpper(slimvalue), nil
		},
	}
	engine.AddFuncMap(fm)

	require.NoError(t, engine.Load())

	var buf bytes.Buffer
	err = engine.Render(&buf, "func_map", map[string]interface{}{
		"Var1": "LOwEr",
		"Var2": "upPEr",
	})
	require.NoError(t, err)

	expect := `<h2>lower</h2><p>UPPER</p>`
	result := trim(buf.String())
	require.Equal(t, expect, result)

	// FuncMap
	fm2 := engine.FuncMap()
	_, ok := fm2["lower"]
	require.True(t, ok)
	_, ok = fm2["upper"]
	require.True(t, ok)
}

func Benchmark_Slim(b *testing.B) {
	expectSimple := `<h1>Hello, World!</h1>`
	engine := New("./views", ".slim")
	engine.AddFunc("isAdmin", func(s ...slim.Value) (slim.Value, error) {
		return s[0].(string) == "admin", nil
	})
	require.NoError(b, engine.Load())

	b.Run("simple", func(bb *testing.B) {
		bb.ReportAllocs()
		bb.ResetTimer()
		for i := 0; i < bb.N; i++ {
			var buf bytes.Buffer
			//nolint:gosec,errcheck // Return value not needed for benchmark
			_ = engine.Render(&buf, "simple", map[string]interface{}{
				"Title": "Hello, World!",
			})
		}
	})

	b.Run("simple_asserted", func(bb *testing.B) {
		bb.ReportAllocs()
		bb.ResetTimer()
		for i := 0; i < bb.N; i++ {
			var buf bytes.Buffer
			err := engine.Render(&buf, "simple", map[string]interface{}{
				"Title": "Hello, World!",
			})
			require.NoError(b, err)
			require.Equal(b, expectSimple, trim(buf.String()))
		}
	})
}

func Benchmark_Slim_Parallel(b *testing.B) {
	expectSimple := `<h1>Hello, Parallel!</h1>`
	engine := New("./views", ".slim")
	engine.AddFunc("isAdmin", func(s ...slim.Value) (slim.Value, error) {
		return s[0].(string) == "admin", nil
	})
	require.NoError(b, engine.Load())

	b.Run("simple", func(bb *testing.B) {
		bb.ReportAllocs()
		bb.ResetTimer()
		bb.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				var buf bytes.Buffer
				//nolint:gosec,errcheck // Return value not needed for benchmark
				_ = engine.Render(&buf, "simple", map[string]interface{}{
					"Title": "Hello, Parallel!",
				})
			}
		})
	})

	b.Run("simple_asserted", func(bb *testing.B) {
		bb.ReportAllocs()
		bb.ResetTimer()
		bb.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				var buf bytes.Buffer
				err := engine.Render(&buf, "simple", map[string]interface{}{
					"Title": "Hello, Parallel!",
				})
				require.NoError(bb, err)
				require.Equal(bb, expectSimple, trim(buf.String()))
			}
		})
	})
}

func Test_Load_Retry(t *testing.T) {
	t.Parallel()

	dir, err := os.MkdirTemp(".", "")
	require.NoError(t, err)

	defer func() {
		err := os.RemoveAll(dir)
		require.NoError(t, err)
	}()

	views := dir + "/views"
	engine := New(views, ".slim")
	require.Error(t, engine.Load())

	// Once the cause is gone, the next render has to reload and serve.
	require.NoError(t, os.MkdirAll(views, 0o700))
	require.NoError(t, os.WriteFile(views+"/index.slim", []byte(`p ok`), 0o600))

	var buf bytes.Buffer
	require.NoError(t, engine.Render(&buf, "index", nil))
	require.Equal(t, "<p>ok</p>", trim(buf.String()))
}

// memViews serves files from memory, so nothing can be read from disk instead.
func memViews(files map[string]string) *Engine {
	views := make(fstest.MapFS, len(files))
	for name, body := range files {
		views[name] = &fstest.MapFile{Data: []byte(body)}
	}
	return NewFileSystem(http.FS(views), ".slim")
}

func Test_Include(t *testing.T) {
	t.Parallel()

	files := map[string]string{
		// An include sees the variables and functions of the page around it.
		"index.slim":          "- for item in Items\n  == render(\"partials/item.slim\")\n",
		"partials/item.slim":  "p = upper(item)\n== render(\"partials/title.slim\")\n",
		"partials/title.slim": "b = Title\n",
		"layout.slim":         "== render(\"partials/title.slim\")\n== embed\n",
	}
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "partials"), 0o750))
	for name, body := range files {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600))
	}

	page := `<div><p>A</p><div><b>x</b></div></div><div><p>B</p><div><b>x</b></div></div>`
	binding := map[string]any{"Title": "x", "Items": []string{"a", "b"}}
	for name, engine := range map[string]*Engine{"New": New(dir, ".slim"), "NewFileSystem": memViews(files)} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			engine.AddFunc("upper", slim.ToUpper)

			var buf bytes.Buffer
			require.NoError(t, engine.Render(&buf, "index", binding))
			require.Equal(t, page, trim(buf.String()))

			buf.Reset()
			require.NoError(t, engine.Render(&buf, "index", binding, "layout"))
			require.Equal(t, "<div><b>x</b></div><div>"+page+"</div>", trim(buf.String()))
		})
	}
}

func Test_Include_Error(t *testing.T) {
	t.Parallel()

	engine := memViews(map[string]string{
		"missing.slim": `== render("nope.slim")`,
		"broken.slim":  `== render("partial.slim")`,
		"partial.slim": `p = Undefined`,
		"cycle.slim":   `== render("cycle.slim")`,
	})
	workDir, err := os.Getwd()
	require.NoError(t, err)

	err = engine.Render(io.Discard, "missing", nil)
	require.ErrorIs(t, err, os.ErrNotExist)
	require.ErrorContains(t, err, "nope.slim")
	require.NotContains(t, err.Error(), workDir)

	require.ErrorContains(t, engine.Render(io.Discard, "broken", nil), "invalid token: Undefined")
	require.ErrorContains(t, engine.Render(io.Discard, "cycle", nil), "nested too deeply")
}

// A render function or value of the application's own hides go-slim's.
func Test_Include_Override(t *testing.T) {
	t.Parallel()

	files := map[string]string{"index.slim": `p = render`, "call.slim": `p = render("x")`}

	var buf bytes.Buffer
	require.NoError(t, memViews(files).Render(&buf, "index", customMap{"render": "mine"}))
	require.Equal(t, "<p>mine</p>", trim(buf.String()))

	engine := memViews(files)
	engine.AddFunc("render", slim.ToUpper)
	buf.Reset()
	require.NoError(t, engine.Render(&buf, "call", nil))
	require.Equal(t, "<p>X</p>", trim(buf.String()))
}

func Test_Render_Reentrant(t *testing.T) {
	t.Parallel()

	engine := memViews(map[string]string{
		"index.slim":   "== widget()\n== render(\"partial.slim\")\n",
		"widget.slim":  `== render("partial.slim")`,
		"partial.slim": `b = Title`,
	})
	engine.AddFunc("widget", func(...slim.Value) (slim.Value, error) {
		var buf bytes.Buffer
		err := engine.Render(&buf, "widget", map[string]any{"Title": "inner"})
		return buf.String(), err
	})
	require.NoError(t, engine.Load())

	done := make(chan struct{})
	go func() {
		defer close(done)
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				var buf bytes.Buffer
				if err := engine.Render(&buf, "index", map[string]any{"Title": "outer"}); err != nil {
					t.Error(err)
				}
				expect := `<div><div><b>inner</b></div></div><div><b>outer</b></div>`
				if got := trim(buf.String()); got != expect {
					t.Errorf("got %s", got)
				}
			})
		}
		wg.Wait()
	}()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("a template function that renders again deadlocked")
	}
}

func Test_Binding_Types(t *testing.T) {
	t.Parallel()

	type user struct {
		Title  string
		secret string
	}
	engine := memViews(map[string]string{"child.slim": "h1 = Title\n", "layout.slim": "p = Title\n== embed\n"})
	require.NoError(t, engine.Load())

	for name, binding := range map[string]any{
		"struct":         user{Title: "x", secret: "y"},
		"struct pointer": &user{Title: "x", secret: "y"},
		"map pointer":    &customMap{"Title": "x"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var buf bytes.Buffer
			require.NoError(t, engine.Render(&buf, "child", binding))
			require.Equal(t, "<h1>x</h1>", trim(buf.String()))

			buf.Reset()
			require.NoError(t, engine.Render(&buf, "child", binding, "layout"))
			require.Equal(t, "<p>x</p><div><h1>x</h1></div>", trim(buf.String()))
		})
	}
	require.ErrorContains(t, engine.Render(io.Discard, "child", (*user)(nil)), "invalid token: Title")
}

func Test_AddFunc_SlimFunc(t *testing.T) {
	t.Parallel()

	engine := memViews(map[string]string{"index.slim": `p = up("x")`})
	engine.AddFunc("up", slim.Func(slim.ToUpper))

	var buf bytes.Buffer
	require.NoError(t, engine.Render(&buf, "index", nil))
	require.Equal(t, "<p>X</p>", trim(buf.String()))
}

func Benchmark_Slim_Pages(b *testing.B) {
	engine := New("./views", ".slim")
	require.NoError(b, engine.Load())
	binding := map[string]any{"Title": "Hello, World!"}

	for name, layout := range map[string]string{"include": "", "layout": "layouts/main"} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if err := engine.Render(io.Discard, "index", binding, layout); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run(name+"_parallel", func(b *testing.B) {
			b.ReportAllocs()
			b.RunParallel(func(pb *testing.PB) {
				for pb.Next() {
					if err := engine.Render(io.Discard, "index", binding, layout); err != nil {
						b.Error(err)
						return
					}
				}
			})
		})
	}
}

func Benchmark_Slim_Load(b *testing.B) {
	engine := New("./views", ".slim")
	for _, name := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		engine.AddFunc(name, slim.ToUpper)
	}
	b.ReportAllocs()
	for b.Loop() {
		require.NoError(b, engine.Load())
	}
}

func Test_Load_Failure_Keeps_Templates(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "views")
	require.NoError(t, os.Mkdir(dir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "index.slim"), []byte(`p ok`), 0o600))
	engine := New(dir, ".slim")
	engine.Reload(true)
	require.NoError(t, engine.Load())
	loaded := engine.Templates["index"]

	// Another render may be past its own load, and still has to find the template.
	require.NoError(t, os.RemoveAll(dir))
	require.ErrorIs(t, engine.Render(io.Discard, "index", nil), os.ErrNotExist)
	require.Same(t, loaded, engine.Templates["index"])
}

func Test_Symlinked_Views(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	release, views := filepath.Join(dir, "release"), filepath.Join(dir, "views")
	require.NoError(t, os.Mkdir(release, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(release, "index.slim"), []byte(`p ok`), 0o600))
	if err := os.Symlink(release, views); err != nil {
		t.Skipf("symlinks are not available: %v", err)
	}

	var buf bytes.Buffer
	require.NoError(t, New(views, ".slim").Render(&buf, "index", nil))
	require.Equal(t, "<p>ok</p>", trim(buf.String()))
}

// A partial is found among the views whatever its extension.
func Test_Include_Extension(t *testing.T) {
	t.Parallel()

	files := map[string]string{"index.slim": `== render("partials/note.txt")`, "partials/note.txt": `p note`}
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "partials"), 0o750))
	for name, body := range files {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600))
	}

	for _, engine := range []*Engine{New(dir, ".slim"), memViews(files)} {
		var buf bytes.Buffer
		require.NoError(t, engine.Render(&buf, "index", nil))
		require.Equal(t, "<div><p>note</p></div>", trim(buf.String()))
	}
}

// A custom renderer reaches go-slim's render through the VM. Run with -race.
func Test_Custom_Renderer_Include(t *testing.T) {
	t.Parallel()

	names := []string{"plain", "text", "space"}
	engine := memViews(map[string]string{
		"plain.slim":   "widget:",
		"text.slim":    "/ note\nwidget: hi",
		"space.slim":   "\u00a0widget:",
		"partial.slim": "b = Title",
	})
	require.NoError(t, engine.Load())
	renderer := func(_ io.Writer, _ *slim.Node, v *vm.VM) error {
		val, _ := v.Get("render")
		render, ok := val.(func(string) error)
		if !ok {
			return errors.New("no render function")
		}
		return render("partial.slim")
	}
	for _, name := range names {
		engine.Templates[name].RegisterRenderer("widget", renderer)
	}

	var wg sync.WaitGroup
	for i := range 4 * len(names) {
		wg.Go(func() {
			name := names[i%len(names)]
			var buf bytes.Buffer
			if err := engine.Render(&buf, name, customMap{"Title": "x"}); err != nil {
				t.Errorf("%s: %v", name, err)
			}
			if got := trim(buf.String()); got != "<b>x</b>" {
				t.Errorf("%s: got %s", name, got)
			}
		})
	}
	wg.Wait()
}

// A template the application added itself keeps go-slim's render. Run with -race.
func Test_Own_Template_Include(t *testing.T) {
	t.Parallel()

	views := fstest.MapFS{
		"own.slim":     {Data: []byte("== render(\"partial.slim\")\n== again()")},
		"partial.slim": {Data: []byte("b = Title")},
	}
	own, err := slim.ParseFS(views, "own.slim")
	require.NoError(t, err)

	engine := memViews(map[string]string{"index.slim": "p ok"})
	require.NoError(t, engine.Load())
	own.FuncMap(slim.Funcs{"again": func(...slim.Value) (slim.Value, error) {
		var buf bytes.Buffer
		err := engine.Render(&buf, "index", nil)
		return buf.String(), err
	}})
	engine.Templates["own"] = own

	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			var buf bytes.Buffer
			if err := engine.Render(&buf, "own", map[string]any{"Title": "x"}); err != nil {
				t.Error(err)
			}
			if got := trim(buf.String()); got != "<div><b>x</b></div><div><p>ok</p></div>" {
				t.Errorf("got %s", got)
			}
		})
	}
	wg.Wait()
}
