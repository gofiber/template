//nolint:paralleltest // running these in parallel causes a data race
package amber

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/eknkc/amber"
	"github.com/stretchr/testify/require"
)

const (
	admin         = "admin"
	complexexpect = `<!DOCTYPE html><html><head><title>Main</title></head><body><h2>Header</h2><h1>Hello, World!</h1><h2>Footer</h2></body></html>`
)

func trim(str string) string {
	trimmed := strings.TrimSpace(regexp.MustCompile(`\s+`).ReplaceAllString(str, " "))
	trimmed = strings.ReplaceAll(trimmed, " <", "<")
	trimmed = strings.ReplaceAll(trimmed, "> ", ">")
	return trimmed
}

func Test_Render(t *testing.T) {
	engine := New("./views", ".amber")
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
	engine := New("./views", ".amber")
	engine.Debug(true)
	require.NoError(t, engine.Load())

	var buf bytes.Buffer
	err := engine.Render(&buf, "index", map[string]interface{}{
		"Title": "Hello, World!",
	}, "layouts/main")
	require.NoError(t, err)

	result := trim(buf.String())
	require.Equal(t, complexexpect, result)
}

func Test_Empty_Layout(t *testing.T) {
	engine := New("./views", ".amber")
	engine.Debug(true)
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

func Test_Layout_Isolation(t *testing.T) {
	t.Parallel()
	engine := New("./views", ".amber")
	engine.AddFunc("isAdmin", func(user string) bool {
		return user == admin
	})
	require.NoError(t, engine.Load())

	var first bytes.Buffer
	require.NoError(t, engine.Render(&first, "index", map[string]interface{}{
		"Title": "FIRST",
	}, "layouts/main"))
	before := first.String()
	require.Contains(t, before, "FIRST")

	// A standalone layout render must not reach another render's closure.
	var second bytes.Buffer
	require.Error(t, engine.Render(&second, "layouts/main", map[string]interface{}{"Title": "SECOND"}))
	require.Equal(t, before, first.String(), "a finished render's writer was written to again")
	require.NotContains(t, second.String(), "FIRST", "an earlier render's body leaked into a later one")

	// Concurrent layout renders must not disturb page renders or their output.
	const rounds = 20
	errs := make([]error, rounds)
	outs := make([]string, rounds)
	layErrs := make([]error, rounds)
	var wg sync.WaitGroup
	for i := range rounds {
		wg.Add(2)
		go func() {
			defer wg.Done()
			var buf bytes.Buffer
			errs[i] = engine.Render(&buf, "index", map[string]interface{}{"Title": "FIRST"}, "layouts/main")
			outs[i] = buf.String()
		}()
		go func() {
			defer wg.Done()
			var buf bytes.Buffer
			layErrs[i] = engine.Render(&buf, "layouts/main", map[string]interface{}{"Title": "SECOND"})
		}()
	}
	wg.Wait()

	for i := range rounds {
		require.NoError(t, errs[i])
		require.Equal(t, before, outs[i], "a concurrent layout render disturbed a page render")
		require.Error(t, layErrs[i], "a standalone layout render reached another render's closure")
	}
}

func Test_FileSystem(t *testing.T) {
	engine := NewFileSystem(http.Dir("./views"), ".amber")
	engine.Debug(true)
	require.NoError(t, engine.Load())

	var buf bytes.Buffer
	err := engine.Render(&buf, "index", map[string]interface{}{
		"Title": "Hello, World!",
	}, "layouts/main")
	require.NoError(t, err)

	result := trim(buf.String())
	require.Equal(t, complexexpect, result)
}

func Test_Reload(t *testing.T) {
	engine := NewFileSystem(http.Dir("./views"), ".amber")
	engine.Reload(true) // Optional. Default: false

	engine.AddFunc("isAdmin", func(user string) bool {
		return user == "admin"
	})
	require.NoError(t, engine.Load())

	err := os.WriteFile("./views/ShouldReload.amber", []byte("after ShouldReload\n"), 0o600)
	require.NoError(t, err)

	defer func() {
		err := os.WriteFile("./views/ShouldReload.amber", []byte("before ShouldReload\n"), 0o600)
		require.NoError(t, err)
	}()

	require.NoError(t, engine.Load())

	var buf bytes.Buffer
	err = engine.Render(&buf, "ShouldReload", nil)
	require.NoError(t, err)

	expect := "<after>ShouldReload</after>"
	result := trim(buf.String())
	require.Equal(t, expect, result)
}

func Test_AddFuncMap(t *testing.T) {
	// Create a temporary directory
	dir, err := os.MkdirTemp(".", "")
	require.NoError(t, err)

	defer func() {
		err := os.RemoveAll(dir)
		require.NoError(t, err)
	}()

	// Create a temporary template file.
	err = os.WriteFile(dir+"/func_map.amber", []byte(`
	h2 #{lower(Var1)}
	p #{upper(Var2)}`), 0o600)
	require.NoError(t, err)

	engine := New(dir, ".amber")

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

func Benchmark_Amber(b *testing.B) {
	expectSimple := `<h1>Hello, World!</h1>`
	expectExtended := `<!DOCTYPE html><html><head><title>Main</title></head><body><h2>Header</h2><h1>Hello, Admin!</h1><h2>Footer</h2></body></html>`
	engine := New("./views", ".amber")
	engine.AddFunc("isAdmin", func(user string) bool {
		return user == admin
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
				"User": admin,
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
				"User": admin,
			}, "layouts/main")
			require.NoError(bb, err)
			require.Equal(bb, expectExtended, trim(buf.String()))
		}
	})
}

func Benchmark_Amber_Parallel(b *testing.B) {
	expectSimple := `<h1>Hello, Parallel!</h1>`
	expectExtended := `<!DOCTYPE html><html><head><title>Main</title></head><body><h2>Header</h2><h1>Hello, Admin!</h1><h2>Footer</h2></body></html>`
	engine := New("./views", ".amber")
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
					"User": admin,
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
					"User": admin,
				}, "layouts/main")
				require.NoError(bb, err)
				require.Equal(bb, expectExtended, trim(buf.String()))
			}
		})
	})
}

func Test_Render_Reentrant(t *testing.T) {
	dir, err := os.MkdirTemp(".", "")
	require.NoError(t, err)

	defer func() {
		err := os.RemoveAll(dir)
		require.NoError(t, err)
	}()

	err = os.WriteFile(dir+"/child.amber", []byte("| C"), 0o600)
	require.NoError(t, err)
	err = os.WriteFile(dir+"/layout.amber", []byte("| L[#{embed()}]L"), 0o600)
	require.NoError(t, err)
	err = os.WriteFile(dir+"/page.amber", []byte("| X#{partial()}Y"), 0o600)
	require.NoError(t, err)

	engine := New(dir, ".amber")
	// A template function that calls Render again must not deadlock.
	engine.AddFunc("partial", func() (string, error) {
		var buf bytes.Buffer
		err := engine.Render(&buf, "child", nil, "layout")
		return buf.String(), err
	})
	require.NoError(t, engine.Load())

	done := make(chan error, 1)
	var buf bytes.Buffer
	go func() {
		done <- engine.Render(&buf, "page", nil)
	}()
	select {
	case err := <-done:
		require.NoError(t, err)
		// amber evaluates the call before the line's own text, so the body lands first.
		require.Equal(t, "XCL[]LY", strings.ReplaceAll(trim(buf.String()), " ", ""))
	case <-time.After(5 * time.Second):
		t.Fatal("re-entrant render deadlocked")
	}
}

func Test_Render_SelfEmbed_Errors(t *testing.T) {
	dir, err := os.MkdirTemp(".", "")
	require.NoError(t, err)

	defer func() {
		err := os.RemoveAll(dir)
		require.NoError(t, err)
	}()

	err = os.WriteFile(dir+"/self.amber", []byte("| S#{embed()}S"), 0o600)
	require.NoError(t, err)
	err = os.WriteFile(dir+"/layout.amber", []byte("| L[#{embed()}]L"), 0o600)
	require.NoError(t, err)

	engine := New(dir, ".amber")
	require.NoError(t, engine.Load())

	// A page holding the layout action must fail its render, not recurse.
	var buf bytes.Buffer
	require.Error(t, engine.Render(&buf, "self", nil, "layout"))
}

func Test_AddFunc_Layout_Override(t *testing.T) {
	dir, err := os.MkdirTemp(".", "")
	require.NoError(t, err)

	defer func() {
		err := os.RemoveAll(dir)
		require.NoError(t, err)
	}()

	err = os.WriteFile(dir+"/plain.amber", []byte("| A-#{embed()}-B"), 0o600)
	require.NoError(t, err)
	err = os.WriteFile(dir+"/child.amber", []byte("| C"), 0o600)
	require.NoError(t, err)
	err = os.WriteFile(dir+"/layout.amber", []byte("| L[#{embed()}]L"), 0o600)
	require.NoError(t, err)

	engine := New(dir, ".amber")
	// A layout render must not clobber an AddFunc override of the layout function.
	engine.AddFunc(engine.LayoutName, func() string { return "CUSTOM" })
	require.NoError(t, engine.Load())

	var before bytes.Buffer
	require.NoError(t, engine.Render(&before, "plain", nil))
	require.Contains(t, before.String(), "CUSTOM")

	var lay bytes.Buffer
	require.NoError(t, engine.Render(&lay, "child", nil, "layout"))

	var after bytes.Buffer
	require.NoError(t, engine.Render(&after, "plain", nil))
	require.Equal(t, before.String(), after.String())
}

func Test_Load_Retry(t *testing.T) {
	dir, err := os.MkdirTemp(".", "")
	require.NoError(t, err)

	defer func() {
		err := os.RemoveAll(dir)
		require.NoError(t, err)
	}()

	views := dir + "/views"
	engine := New(views, ".amber")
	require.Error(t, engine.Load())

	// Once the cause is gone, the next render has to reload and serve.
	require.NoError(t, os.MkdirAll(views, 0o700))
	require.NoError(t, os.WriteFile(views+"/index.amber", []byte("| OK"), 0o600))

	var buf bytes.Buffer
	require.NoError(t, engine.Render(&buf, "index", nil))
	require.Equal(t, "OK", trim(buf.String()))
}

func Test_Layout_Concurrent_Rename(t *testing.T) {
	engine := New("./views", ".amber")
	require.NoError(t, engine.Load())

	// Layout writes LayoutName while layout renders read it.
	errs := make([]error, 4)
	var wg sync.WaitGroup
	for g := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				var buf bytes.Buffer
				if err := engine.Render(&buf, "index", map[string]interface{}{"Title": "Hello, World!"}, "layouts/main"); err != nil {
					errs[g] = err
					return
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range 200 {
			engine.Layout("embed")
		}
	}()
	wg.Wait()

	for _, err := range errs {
		require.NoError(t, err)
	}
}

func Test_Load_Engines_Isolated(t *testing.T) {
	views := http.FS(fstest.MapFS{"index.amber": {Data: []byte("| #{who()}")}})

	// Engines loading at the same time must each keep their own functions.
	names := []string{"one", "two", "three", "four"}
	errs := make([]error, len(names))
	outs := make([]string, len(names))
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			engine := NewFileSystem(views, ".amber")
			engine.AddFunc("who", func() string { return name })
			var buf bytes.Buffer
			errs[i] = engine.Render(&buf, "index", nil)
			outs[i] = trim(buf.String())
		}()
	}
	wg.Wait()
	for i, name := range names {
		require.NoError(t, errs[i])
		require.Equal(t, name, outs[i])
	}

	// An engine that never registered the function must not reach it.
	require.NotContains(t, amber.FuncMap, "who")
	var buf bytes.Buffer
	require.Error(t, NewFileSystem(views, ".amber").Render(&buf, "index", nil))
}

func Test_Layout_Renamed(t *testing.T) {
	views := http.FS(fstest.MapFS{
		"page.amber":   {Data: []byte("| BODY")},
		"layout.amber": {Data: []byte("p #{content()}")},
	})
	engine := NewFileSystem(views, ".amber")
	engine.Layout("content")

	var buf bytes.Buffer
	require.NoError(t, engine.Render(&buf, "page", nil, "layout"))
	require.Contains(t, buf.String(), "BODY")
	require.ErrorContains(t, engine.Render(&buf, "layout", nil), "called unexpectedly")

	// A function registered under the layout name wins outside layout renders.
	engine = NewFileSystem(views, ".amber")
	engine.Layout("content")
	engine.AddFunc("content", func() string { return "CUSTOM" })
	buf.Reset()
	require.NoError(t, engine.Render(&buf, "layout", nil))
	require.Equal(t, "<p>CUSTOM</p>", trim(buf.String()))
}

// countingFS tracks how many of its files are open.
type countingFS struct {
	http.FileSystem
	open int
}

type countingFile struct {
	http.File
	fs *countingFS
}

func (c *countingFS) Open(name string) (http.File, error) {
	file, err := c.FileSystem.Open(name)
	if err != nil {
		return nil, err
	}
	c.open++
	return countingFile{file, c}, nil
}

func (f countingFile) Close() error {
	f.fs.open--
	return f.File.Close()
}

func Test_FileSystem_Import(t *testing.T) {
	// The import path has a directory in it, which amber joins with OS separators.
	views := &countingFS{FileSystem: http.FS(fstest.MapFS{
		"index.amber":         {Data: []byte("import shared/header")},
		"shared/header.amber": {Data: []byte("h2 Header")},
	})}
	engine := NewFileSystem(views, ".amber")

	var buf bytes.Buffer
	require.NoError(t, engine.Render(&buf, "index", nil))
	require.Equal(t, "<h2>Header</h2>", trim(buf.String()))
	require.Zero(t, views.open, "Load left files open")
}

func Test_Load_Failure_Keeps_Templates(t *testing.T) {
	views := fstest.MapFS{"index.amber": {Data: []byte("| OK")}}
	engine := NewFileSystem(http.FS(views), ".amber")
	engine.Reload(true)
	require.NoError(t, engine.Load())

	// A render already past PreRenderCheck must not find a half-built set.
	views["broken.amber"] = &fstest.MapFile{Data: []byte("p #{(}")}
	var buf bytes.Buffer
	require.Error(t, engine.Render(&buf, "index", nil))
	require.Contains(t, engine.Templates, "index")
	require.NotContains(t, engine.Templates, "broken")
}

func Test_Load_Symlinked_Directory(t *testing.T) {
	dir := t.TempDir()
	release, views := filepath.Join(dir, "release"), filepath.Join(dir, "views")
	require.NoError(t, os.Mkdir(release, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(release, "index.amber"), []byte("| OK"), 0o600))
	if err := os.Symlink(release, views); err != nil {
		t.Skipf("symlinks are not available: %v", err)
	}

	var buf bytes.Buffer
	require.NoError(t, New(views, ".amber").Render(&buf, "index", nil))
	require.Equal(t, "OK", trim(buf.String()))
}
