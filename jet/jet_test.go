package jet

import (
	"bytes"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CloudyKit/jet/v6"
	"github.com/stretchr/testify/require"
)

func trim(str string) string {
	trimmed := strings.TrimSpace(regexp.MustCompile(`\s+`).ReplaceAllString(str, " "))
	trimmed = strings.ReplaceAll(trimmed, " <", "<")
	trimmed = strings.ReplaceAll(trimmed, "> ", ">")
	return trimmed
}

func Test_Render(t *testing.T) {
	t.Parallel()
	engine := New("./views", ".jet")
	require.NoError(t, engine.Load())
	// Partials
	var buf bytes.Buffer
	err := engine.Render(&buf, "index", map[string]interface{}{
		"Title": "Hello, World!",
	})
	require.NoError(t, err)

	expect := `<h2>Header</h2><h1>Hello, World!</h1><h2>Footer</h2>`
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
	engine := New("./views", ".jet")

	require.NoError(t, engine.Load())

	var buf bytes.Buffer
	err := engine.Render(&buf, "index", map[string]interface{}{
		"Title": "Hello, World!",
	}, "layouts/main")
	require.NoError(t, err)

	expect := `<!DOCTYPE html><html><head><title>Title</title></head><body><h2>Header</h2><h1>Hello, World!</h1><h2>Footer</h2></body></html>`
	result := trim(buf.String())
	require.Equal(t, expect, result)
}

func Test_Layout_Error(t *testing.T) {
	t.Parallel()
	engine := New("./views", ".jet")

	require.NoError(t, engine.Load())

	var buf bytes.Buffer
	err := engine.Render(&buf, "index", map[string]interface{}{
		// "Title": "Hello, World!",
	}, "layouts/main")
	require.NotNil(t, err)
}

func Test_Empty_Layout(t *testing.T) {
	t.Parallel()
	engine := New("./views", ".jet")
	require.NoError(t, engine.Load())

	var buf bytes.Buffer
	err := engine.Render(&buf, "index", map[string]interface{}{
		"Title": "Hello, World!",
	}, "")
	require.NoError(t, err)

	expect := `<h2>Header</h2><h1>Hello, World!</h1><h2>Footer</h2>`
	result := trim(buf.String())
	require.Equal(t, expect, result)
}

func Test_VarMap_Isolation(t *testing.T) {
	t.Parallel()

	dir, err := os.MkdirTemp(".", "")
	require.NoError(t, err)

	defer func() {
		err := os.RemoveAll(dir)
		require.NoError(t, err)
	}()

	err = os.WriteFile(dir+"/page.jet", []byte(`{{ Title = "MUTATED" }}<p>{{ Title }}</p>`), 0o600)
	require.NoError(t, err)

	engine := New(dir, ".jet")
	require.NoError(t, engine.Load())

	// jet writes back into the VarMap it is handed; the engine must use its own copy.
	shared := jet.VarMap{}
	shared.Set("Title", "original")

	var buf bytes.Buffer
	require.NoError(t, engine.Render(&buf, "page", shared))
	require.Equal(t, "original", shared["Title"].String())
	before := buf.String()

	// Keep each render's result: a contention-only failure would otherwise pass.
	const rounds = 20
	errs := make([]error, rounds)
	outs := make([]string, rounds)
	var wg sync.WaitGroup
	for i := range rounds {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var buf bytes.Buffer
			errs[i] = engine.Render(&buf, "page", shared)
			outs[i] = buf.String()
		}()
	}
	wg.Wait()
	require.Equal(t, "original", shared["Title"].String())

	for i := range rounds {
		require.NoError(t, errs[i])
		require.Equal(t, before, outs[i])
	}
}

func Test_FileSystem(t *testing.T) {
	t.Parallel()
	engine := NewFileSystem(http.Dir("./views"), ".jet")
	require.NoError(t, engine.Load())

	var buf bytes.Buffer
	err := engine.Render(&buf, "index", map[string]interface{}{
		"Title": "Hello, World!",
	}, "layouts/main")
	require.NoError(t, err)

	expect := `<!DOCTYPE html><html><head><title>Title</title></head><body><h2>Header</h2><h1>Hello, World!</h1><h2>Footer</h2></body></html>`
	result := trim(buf.String())
	require.Equal(t, expect, result)
}

func Test_Reload(t *testing.T) {
	t.Parallel()
	engine := NewFileSystem(http.Dir("./views"), ".jet")
	engine.Reload(true) // Optional. Default: false
	require.NoError(t, engine.Load())

	err := os.WriteFile("./views/ShouldReload.jet", []byte("after ShouldReload\n"), 0o600)
	require.NoError(t, err)
	defer func() {
		err := os.WriteFile("./views/ShouldReload.jet", []byte("before ShouldReload\n"), 0o600)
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

	// Create a temporary directory
	dir, err := os.MkdirTemp(".", "")
	require.NoError(t, err)

	defer func() {
		err := os.RemoveAll(dir)
		require.NoError(t, err)
	}()

	// Create a temporary template file.
	err = os.WriteFile(dir+"/func_map.jet", []byte(`<h2>{{Var1|lower}}</h2><p>{{Var2|upper}}</p>`), 0o600)
	require.NoError(t, err)

	engine := New(dir, ".jet")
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

func Benchmark_Jet(b *testing.B) {
	expectSimple := `<h1>Hello, World!</h1>`
	expectExtended := `<!DOCTYPE html><html><head><title>Title</title></head><body><h2>Header</h2><h1>Hello, Admin!</h1><h2>Footer</h2></body></html>`
	engine := New("./views", ".jet")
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
				"User": "admin",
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
				"User": "admin",
			}, "layouts/main")
			require.NoError(bb, err)
			require.Equal(bb, expectExtended, trim(buf.String()))
		}
	})
}

func Benchmark_Jet_Parallel(b *testing.B) {
	expectSimple := `<h1>Hello, Parallel!</h1>`
	expectExtended := `<!DOCTYPE html><html><head><title>Title</title></head><body><h2>Header</h2><h1>Hello, Admin!</h1><h2>Footer</h2></body></html>`
	engine := New("./views", ".jet")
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
					"User": "admin",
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
					"User": "admin",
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
	engine := New(views, ".jet")
	require.Error(t, engine.Load())

	// Once the cause is gone, the next render has to reload and serve.
	require.NoError(t, os.MkdirAll(views, 0o700))
	require.NoError(t, os.WriteFile(views+"/index.jet", []byte(`OK-{{ Title }}`), 0o600))

	var buf bytes.Buffer
	require.NoError(t, engine.Render(&buf, "index", map[string]interface{}{"Title": "1"}))
	require.Equal(t, "OK-1", trim(buf.String()))
}

// writeViews creates the given template files in a temporary directory.
func writeViews(tb testing.TB, files map[string]string) string {
	tb.Helper()

	dir := tb.TempDir()
	for name, content := range files {
		path := filepath.Join(dir, name)
		require.NoError(tb, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(tb, os.WriteFile(path, []byte(content), 0o600))
	}
	return dir
}

func Test_Template_Names(t *testing.T) {
	t.Parallel()

	dir := writeViews(t, map[string]string{
		"page.jet":       `{{ include "users" }}-{{ include "users.jet" }}-{{ include "users/list.jet" }}`,
		"child.jet":      `{{ extends "base.jet" }}{{ block body() }}child{{ end }}`,
		"base.jet":       `base-{{ yield body() }}`,
		"users.jet":      `users`,
		"users/list.jet": `list`,
	})

	for name, engine := range map[string]*Engine{
		"directory":   New(dir, ".jet"),
		"file system": NewFileSystem(http.Dir(dir), ".jet"),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for template, expect := range map[string]string{
				"users":    "users", // next to a directory of the same name
				"page":     "users-users-list",
				"page.jet": "users-users-list",
				"child":    "base-child",
			} {
				var buf bytes.Buffer
				require.NoError(t, engine.Render(&buf, template, nil))
				require.Equal(t, expect, buf.String())
			}
		})
	}
}

func Test_Template_Names_Render_Order(t *testing.T) {
	t.Parallel()

	engine := New(writeViews(t, map[string]string{
		"page.jet":      `jet`,
		"page.html.jet": `html`,
	}), ".jet")

	// A template that is already cached must not answer for another name.
	for _, tc := range [][2]string{{"page.html.jet", "html"}, {"page", "jet"}, {"page.html", "html"}} {
		var buf bytes.Buffer
		require.NoError(t, engine.Render(&buf, tc[0], nil))
		require.Equal(t, tc[1], buf.String(), tc[0])
	}
}

func Test_Layout_Embed(t *testing.T) {
	t.Parallel()

	engine := New(writeViews(t, map[string]string{
		"page.jet":          `page`,
		"self.jet":          `{{ embed() }}`,
		"broken.jet":        `broken{{ Missing }}`,
		"flaky.jet":         `{{ flaky() }}`,
		"panics.jet":        `{{ panics() }}`,
		"layouts/once.jet":  `<{{ embed() }}>`,
		"layouts/twice.jet": `<{{ embed() }}|{{ embed() }}>`,
		"layouts/try.jet":   `<{{ try }}a-{{ embed() }}-b{{ catch }}caught{{ end }}>`,
		"layouts/retry.jet": `<{{ try }}{{ embed() }}{{ catch }}caught{{ end }}|{{ embed() }}>`,
	}), ".jet")
	calls := 0
	engine.AddFunc("flaky", func() string {
		if calls++; calls == 1 {
			panic(errors.New("first call fails"))
		}
		return "ok"
	})
	panicked := false
	engine.AddFunc("panics", func() string {
		if !panicked {
			panicked = true
			panic("not an error") // jet lets this through Execute
		}
		return "ok"
	})

	for _, tc := range []struct{ page, layout, expect, err string }{
		{page: "page", layout: "twice", expect: "<page|page>"},
		{page: "page", layout: "try", expect: "<a-page-b>"},
		{page: "panics", layout: "retry", expect: "<caught|ok>"},
		{page: "self", layout: "once", expect: "<", err: "embedded recursively"},
		// The layout stops where the page failed.
		{page: "broken", layout: "once", expect: "<broken", err: "Missing"},
		{page: "flaky", layout: "twice", expect: "<", err: "first call fails"},
		{page: "broken", layout: "try", expect: "<caught>", err: "Missing"},
	} {
		var buf bytes.Buffer
		err := engine.Render(&buf, tc.page, nil, "layouts/"+tc.layout)
		if tc.err == "" {
			require.NoError(t, err)
		} else {
			require.ErrorContains(t, err, tc.err)
		}
		require.Equal(t, tc.expect, buf.String(), "%s in %s", tc.page, tc.layout)
	}
}

func Test_Render_Reentrant(t *testing.T) {
	t.Parallel()

	engine := New(writeViews(t, map[string]string{
		"page.jet":    `page-{{ partial() }}`,
		"partial.jet": `partial`,
		"layout.jet":  `<{{ embed() }}>`,
	}), ".jet")
	engine.Reload(true)
	engine.AddFunc("partial", func() (string, error) {
		var buf bytes.Buffer
		err := engine.Render(&buf, "partial", nil)
		return buf.String(), err
	})

	var buf bytes.Buffer
	done := make(chan error, 1)
	go func() { done <- engine.Render(&buf, "page", nil, "layout") }()

	select {
	case err := <-done:
		require.NoError(t, err)
		require.Equal(t, "<page-partial>", buf.String())
	case <-time.After(10 * time.Second):
		t.Fatal("render deadlocked")
	}
}

func Test_Reload_Failure_Keeps_Templates(t *testing.T) {
	t.Parallel()

	dir := writeViews(t, map[string]string{"index.jet": `index`})
	engine := New(dir, ".jet")
	engine.Reload(true)
	require.NoError(t, engine.Load())
	loaded := engine.Templates

	// Concurrent renders may still read the set a failed reload leaves behind.
	require.NoError(t, os.RemoveAll(dir))
	require.Error(t, engine.Render(&bytes.Buffer{}, "index", nil))
	require.Same(t, loaded, engine.Templates)
}

func Test_Symlinked_Directory(t *testing.T) {
	t.Parallel()

	dir := writeViews(t, map[string]string{"release/index.jet": `index`})
	views := filepath.Join(dir, "views")
	if err := os.Symlink(filepath.Join(dir, "release"), views); err != nil {
		t.Skipf("symlinks are not available: %v", err)
	}

	var buf bytes.Buffer
	require.NoError(t, New(views, ".jet").Render(&buf, "index", nil))
	require.Equal(t, "index", buf.String())
}
