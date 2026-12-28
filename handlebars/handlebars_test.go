package handlebars

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mailgun/raymond/v2"
	"github.com/stretchr/testify/require"
)

type customMap map[string]interface{}

func trim(str string) string {
	trimmed := strings.TrimSpace(regexp.MustCompile(`\s+`).ReplaceAllString(str, " "))
	trimmed = strings.ReplaceAll(trimmed, " <", "<")
	trimmed = strings.ReplaceAll(trimmed, "> ", ">")
	return trimmed
}

func Test_Render(t *testing.T) {
	t.Parallel()
	engine := New("./views", ".hbs")
	require.NoError(t, engine.Load())

	// Partials
	var buf bytes.Buffer
	err := engine.Render(&buf, "index", customMap{
		"Title": "Hello, World!",
	})
	require.NoError(t, err)

	expect := `<h2>Header</h2><h1>Hello, World!</h1><h2>Footer</h2>`
	result := trim(buf.String())
	require.Equal(t, expect, result)

	// Single
	buf.Reset()
	err = engine.Render(&buf, "errors/404", customMap{
		"Title": "Hello, World!",
	})
	require.NoError(t, err)

	expect = `<h1>Hello, World!</h1>`
	result = trim(buf.String())
	require.Equal(t, expect, result)
}

func Test_Layout(t *testing.T) {
	t.Parallel()
	engine := New("./views", ".hbs")
	require.NoError(t, engine.Load())

	var buf bytes.Buffer
	err := engine.Render(&buf, "index", customMap{
		"Title": "Hello, World!",
	}, "layouts/main")
	require.NoError(t, err)

	expect := `<!DOCTYPE html><html><head><title>Hello, World!</title></head><body><h2>Header</h2><h1>Hello, World!</h1><h2>Footer</h2></body></html>`
	result := trim(buf.String())
	require.Equal(t, expect, result)
}

func Test_Empty_Layout(t *testing.T) {
	t.Parallel()
	engine := New("./views", ".hbs")
	require.NoError(t, engine.Load())

	var buf bytes.Buffer
	err := engine.Render(&buf, "index", customMap{
		"Title": "Hello, World!",
	}, "")
	require.NoError(t, err)

	expect := `<h2>Header</h2><h1>Hello, World!</h1><h2>Footer</h2>`
	result := trim(buf.String())
	require.Equal(t, expect, result)
}

func Test_FileSystem(t *testing.T) {
	t.Parallel()
	engine := NewFileSystem(http.Dir("./views"), ".hbs")
	engine.Debug(true)
	require.NoError(t, engine.Load())

	var buf bytes.Buffer
	err := engine.Render(&buf, "index", customMap{
		"Title": "Hello, World!",
	}, "layouts/main")
	require.NoError(t, err)

	expect := `<!DOCTYPE html><html><head><title>Hello, World!</title></head><body><h2>Header</h2><h1>Hello, World!</h1><h2>Footer</h2></body></html>`
	result := trim(buf.String())
	require.Equal(t, expect, result)
}

func Test_Reload(t *testing.T) {
	t.Parallel()
	engine := NewFileSystem(http.Dir("./views"), ".hbs")
	engine.Reload(true) // Optional. Default: false

	// Loading twice must not panic on helpers that are already registered.
	engine.AddFunc("testHelper", func() string {
		return "Hello World"
	})
	require.NoError(t, engine.Load())

	err := os.WriteFile("./views/ShouldReload.hbs", []byte("after ShouldReload\n"), 0o600)
	require.NoError(t, err)

	defer func() {
		err := os.WriteFile("./views/ShouldReload.hbs", []byte("before ShouldReload\n"), 0o600)
		require.NoError(t, err)
	}()

	require.NoError(t, engine.Load())

	var buf bytes.Buffer
	err = engine.Render(&buf, "ShouldReload", nil)
	require.NoError(t, err)

	expect := "after ShouldReload"
	result := trim(buf.String())
	require.Equal(t, expect, result)
}

func Test_AddFuncMap(t *testing.T) {
	t.Parallel()
	// Create a temporary Directory
	dir, err := os.MkdirTemp(".", "")
	require.NoError(t, err)

	defer func() {
		err := os.RemoveAll(dir)
		require.NoError(t, err)
	}()

	// Create a temporary template file.
	err = os.WriteFile(dir+"/func_map.hbs", []byte(`<h2>{{lower Var1}}</h2><p>{{upper Var2}}</p>`), 0o600)
	require.NoError(t, err)

	engine := New(dir, ".hbs")
	fm := map[string]interface{}{
		"lower": strings.ToLower,
		"upper": strings.ToUpper,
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

func Benchmark_Handlebars(b *testing.B) {
	expectSimple := `<h1>Hello, World!</h1>`
	expectExtended := `<!DOCTYPE html><html><head><title>Main</title></head><body><h2>Header</h2><h1>Hello, Admin!</h1><h2>Footer</h2></body></html>`
	engine := New("./views", ".hbs")
	engine.AddFunc("isAdmin", func(user string) bool {
		return user == "admin"
	})
	require.NoError(b, engine.Load())

	b.Run("simple", func(bb *testing.B) {
		bb.ReportAllocs()
		bb.ResetTimer()
		var buf bytes.Buffer
		for i := 0; i < bb.N; i++ {
			buf.Reset()
			//nolint:gosec,errcheck // Return value not needed for benchmark
			_ = engine.Render(&buf, "simple", map[string]interface{}{
				"Title": "Hello, World!",
			})
		}
	})

	b.Run("extended", func(bb *testing.B) {
		bb.ReportAllocs()
		bb.ResetTimer()
		var buf bytes.Buffer
		for i := 0; i < bb.N; i++ {
			buf.Reset()
			//nolint:gosec,errcheck // Return value not needed for benchmark
			_ = engine.Render(&buf, "extended", map[string]interface{}{
				"User":  "admin",
				"Title": "Main",
			}, "layouts/main")
		}
	})

	b.Run("simple_asserted", func(bb *testing.B) {
		bb.ReportAllocs()
		bb.ResetTimer()
		var buf bytes.Buffer
		for i := 0; i < bb.N; i++ {
			buf.Reset()
			err := engine.Render(&buf, "simple", map[string]interface{}{
				"Title": "Hello, World!",
			})
			require.NoError(bb, err)
			require.Equal(bb, expectSimple, trim(buf.String()))
		}
	})

	b.Run("extended_asserted", func(bb *testing.B) {
		bb.ReportAllocs()
		bb.ResetTimer()
		var buf bytes.Buffer
		for i := 0; i < bb.N; i++ {
			buf.Reset()
			err := engine.Render(&buf, "extended", map[string]interface{}{
				"User":  "admin",
				"Title": "Main",
			}, "layouts/main")
			require.NoError(bb, err)
			require.Equal(bb, expectExtended, trim(buf.String()))
		}
	})
}

func Benchmark_Handlebars_Parallel(b *testing.B) {
	expectSimple := `<h1>Hello, Parallel!</h1>`
	expectExtended := `<!DOCTYPE html><html><head><title>Main</title></head><body><h2>Header</h2><h1>Hello, Admin!</h1><h2>Footer</h2></body></html>`
	engine := New("./views", ".hbs")
	engine.AddFunc("isAdmin", func(user string) bool {
		return user == "admin"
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

	b.Run("extended", func(bb *testing.B) {
		bb.ReportAllocs()
		bb.ResetTimer()
		bb.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				var buf bytes.Buffer
				//nolint:gosec,errcheck // Return value not needed for benchmark
				_ = engine.Render(&buf, "extended", map[string]interface{}{
					"User":  "admin",
					"Title": "Main",
				}, "layouts/main")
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

	b.Run("extended_asserted", func(bb *testing.B) {
		bb.ReportAllocs()
		bb.ResetTimer()
		bb.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				var buf bytes.Buffer
				err := engine.Render(&buf, "extended", map[string]interface{}{
					"User":  "admin",
					"Title": "Main",
				}, "layouts/main")
				require.NoError(bb, err)
				require.Equal(bb, expectExtended, trim(buf.String()))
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
	engine := New(views, ".hbs")
	require.Error(t, engine.Load())

	// Once the cause is gone, the next render has to reload and serve.
	require.NoError(t, os.MkdirAll(views, 0o700))
	require.NoError(t, os.WriteFile(views+"/index.hbs", []byte(`OK-{{Title}}`), 0o600))

	var buf bytes.Buffer
	require.NoError(t, engine.Render(&buf, "index", map[string]interface{}{"Title": "1"}))
	require.Equal(t, "OK-1", trim(buf.String()))
}

// writeViews creates a directory of templates, keyed by template name.
func writeViews(tb testing.TB, views map[string]string) string {
	tb.Helper()
	dir := tb.TempDir()
	for name, source := range views {
		path := filepath.Join(dir, filepath.FromSlash(name)+".hbs")
		require.NoError(tb, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(tb, os.WriteFile(path, []byte(source), 0o600))
	}
	return dir
}

func Test_SymlinkedDirectory(t *testing.T) {
	t.Parallel()
	dir := writeViews(t, map[string]string{"release/index": `linked`})
	views := filepath.Join(dir, "views")
	if err := os.Symlink(filepath.Join(dir, "release"), views); err != nil {
		t.Skipf("cannot create a symlink: %v", err)
	}

	var buf bytes.Buffer
	require.NoError(t, New(views, ".hbs").Render(&buf, "index", nil))
	require.Equal(t, "linked", buf.String())
}

func Test_AddFunc_PerEngine(t *testing.T) {
	t.Parallel()
	dir := writeViews(t, map[string]string{
		"index":           `{{greet}} {{> partials/nested}}`,
		"partials/nested": `{{greet}} {{pluralize 1 2 3}}`,
	})

	// Same helper names, one of them a raymond built-in.
	for _, name := range []string{"first", "second"} {
		engine := New(dir, ".hbs")
		engine.AddFunc("greet", func() string { return name })
		engine.AddFunc("pluralize", func(_, _, _ any) string { return "custom" })

		var buf bytes.Buffer
		require.NoError(t, engine.Render(&buf, "index", nil))
		require.Equal(t, name+" "+name+" custom", buf.String())
	}
}

func Test_AddFunc_AfterLoad(t *testing.T) {
	t.Parallel()
	engine := New(writeViews(t, map[string]string{"index": `{{addedLate}}`}), ".hbs")
	engine.Reload(true)
	require.NoError(t, engine.Load())
	engine.AddFunc("addedLate", func() string { return "late" })

	var buf bytes.Buffer
	require.NoError(t, engine.Render(&buf, "index", nil))
	require.Equal(t, "late", buf.String())
}

func Test_Render_Reentrant(t *testing.T) {
	t.Parallel()
	engine := New(writeViews(t, map[string]string{
		"index":  `[{{widget}}]`,
		"widget": `inner`,
		"layout": `<{{widget}}{{embed}}>`,
	}), ".hbs")
	engine.AddFunc("widget", func() string {
		var buf bytes.Buffer
		if err := engine.Render(&buf, "widget", nil); err != nil {
			return err.Error()
		}
		return buf.String()
	})

	var buf bytes.Buffer
	done := make(chan error, 1)
	go func() { done <- engine.Render(&buf, "index", nil, "layout") }()
	select {
	case err := <-done:
		require.NoError(t, err)
		require.Equal(t, "<inner[inner]>", buf.String())
	case <-time.After(10 * time.Second):
		t.Fatal("a helper that renders blocked the engine")
	}
}

// Raymond parses a global source partial on first use without a lock, so
// templates that can reach one must not render in parallel. Run with -race.
func Test_GlobalPartial_Parallel(t *testing.T) {
	t.Parallel()
	raymond.RegisterPartial("test_global", `global {{> local}}`)
	t.Cleanup(func() { raymond.RemovePartial("test_global") })

	engine := New(writeViews(t, map[string]string{
		"static":  `{{#if Show}}{{> via}}{{/if}}`,
		"via":     `{{> test_global}}`,
		"dynamic": `{{> (lookup . "Partial")}}`,
		"local":   `local`,
	}), ".hbs")
	require.NoError(t, engine.Load())

	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			name := []string{"static", "dynamic"}[i%2]
			var buf bytes.Buffer
			err := engine.Render(&buf, name, map[string]any{"Show": true, "Partial": "test_global"})
			if err != nil || buf.String() != "global local" {
				t.Errorf("%s: got %q, %v", name, buf.String(), err)
			}
		})
	}
	wg.Wait()
}

func Test_FindPartials(t *testing.T) {
	t.Parallel()
	for source, want := range map[string]partialRefs{
		`{{name}}`: {},
		`{{> a}}{{~> 'b/c' ~}}{{#if x}}{{> "d e" k=1}}{{/if}}{{>f.g .}}`: {names: []string{"a", "b/c", "d e", "f.g"}},
		`{{> (lookup . "a")}}`: {dynamic: true},
		"{{> a\rb}}":           {dynamic: true}, // one name to raymond
	} {
		require.Equal(t, want, findPartials(source), source)
	}
}

type embeddedBinding struct{ Site string }

type structBinding struct {
	embeddedBinding
	Name  string
	Color string `handlebars:"tint"`
	Embed string
}

func (structBinding) Upper(s string) string { return strings.ToUpper(s) }
func (b *structBinding) Greeting() string   { return "Hi " + b.Name }

func Test_Layout_StructBinding(t *testing.T) {
	t.Parallel()
	const fields = `{{Name}} {{name}} {{tint}} {{Site}} {{Upper "x"}} {{Greeting}}`
	engine := New(writeViews(t, map[string]string{
		"index":  fields,
		"layout": fields + `|{{embed}}`,
	}), ".hbs")

	binding := structBinding{
		embeddedBinding: embeddedBinding{Site: "site"},
		Name:            "Ann", Color: "red", Embed: "shadowed",
	}
	for want, bind := range map[string]any{
		"Ann Ann red site X ":       binding,
		"Ann Ann red site X Hi Ann": &binding,
	} {
		var buf bytes.Buffer
		require.NoError(t, engine.Render(&buf, "index", bind, "layout"))
		require.Equal(t, want+"|"+want, buf.String())
	}
}

func Benchmark_Handlebars_Load(b *testing.B) {
	for _, count := range []int{10, 100, 500} {
		views := map[string]string{"header": `<h1>{{Title}}</h1>`, "footer": `<p>{{Year}}</p>`}
		for i := range count - len(views) {
			views[fmt.Sprintf("page%d", i)] = `{{> header}}{{#each Items}}<li>{{Name}}</li>{{/each}}{{> footer}}`
		}
		engine := New(writeViews(b, views), ".hbs")
		b.Run(fmt.Sprintf("templates_%d", count), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				require.NoError(b, engine.Load())
			}
		})
	}
}
