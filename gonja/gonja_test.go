package gonja

import (
	"bytes"
	"embed"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const (
	admin      = "admin"
	helloWorld = "Hello, World!"
	hello      = "Hello"
	userKey    = "User"
)

const expectLayout = `<!DOCTYPE html><html><head><title>Main</title></head><body><h2>Header</h2><h1>Hello, World!</h1><h2>Footer</h2></body></html>`

type customMap map[string]any

//go:embed views
var viewsAssets embed.FS

func trim(str string) string {
	trimmed := strings.TrimSpace(regexp.MustCompile(`\s+`).ReplaceAllString(str, " "))
	trimmed = strings.ReplaceAll(trimmed, " <", "<")
	trimmed = strings.ReplaceAll(trimmed, "> ", ">")
	return trimmed
}

func render(t *testing.T, engine *Engine, name string, binding any, layout ...string) string {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, engine.Render(&buf, name, binding, layout...))
	return trim(buf.String())
}

func writeViews(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		file := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o750))
		require.NoError(t, os.WriteFile(file, []byte(content), 0o600))
	}
	return dir
}

func Test_Render(t *testing.T) {
	t.Parallel()
	engine := New("./views", ".gonja")
	require.NoError(t, engine.Load())

	require.Equal(t, `<h2>Header</h2><h1>Hello, World!</h1><h2>Footer</h2>`, render(t, engine, "index", map[string]any{"Title": helloWorld}))
	require.Equal(t, `<h1>Hello, World!</h1>`, render(t, engine, "errors/404", map[string]any{"Title": helloWorld}))
	require.Equal(t, `<h2>Header</h2><p>Nested</p>`, render(t, engine, "pages/nested", map[string]any{"Title": "Nested"}))
	require.Equal(t, `<h1>Hello World! from ancestor</h1>`, render(t, engine, "descendant", map[string]any{"greeting": "World"}))
}

func Test_Render_LoadsOnFirstUse(t *testing.T) {
	t.Parallel()
	engine := New("./views", ".gonja")
	require.Equal(t, `<h1>Hello</h1>`, render(t, engine, "simple", map[string]any{"Title": hello}))
}

func Test_Layout(t *testing.T) {
	t.Parallel()
	engine := New("./views", ".gonja")
	engine.Debug(true)
	require.NoError(t, engine.Load())

	require.Equal(t, expectLayout, render(t, engine, "index", map[string]any{"Title": helloWorld}, "layouts/main"))
	require.Equal(t, `<h2>Header</h2><h1>Hello, World!</h1><h2>Footer</h2>`, render(t, engine, "index", map[string]any{"Title": helloWorld}, ""))
}

func Test_Layout_CustomName(t *testing.T) {
	t.Parallel()
	dir := writeViews(t, map[string]string{
		"page.gonja":   `<p>{{ Title }}</p>`,
		"layout.gonja": `<main>{{ content }}</main>`,
	})
	engine := New(dir, ".gonja")
	engine.Layout("content")

	require.Equal(t, `<main><p>x</p></main>`, render(t, engine, "page", map[string]any{"Title": "x"}, "layout"))
}

func Test_Invalid_Template_And_Layout(t *testing.T) {
	t.Parallel()
	engine := New("./views", ".gonja")
	require.NoError(t, engine.Load())

	var buf bytes.Buffer
	require.EqualError(t, engine.Render(&buf, "invalid", nil), "template invalid does not exist")
	require.EqualError(t, engine.Render(&buf, "index", nil, "invalid"), "layout invalid does not exist")
	require.Empty(t, buf.String())
}

func Test_Load_MissingDirectory(t *testing.T) {
	t.Parallel()
	engine := New(filepath.Join(t.TempDir(), "missing"), ".gonja")
	require.Error(t, engine.Load())

	var buf bytes.Buffer
	require.Error(t, engine.Render(&buf, "index", nil))
}

func Test_FileSystem(t *testing.T) {
	t.Parallel()
	engine := NewFileSystem(http.Dir("./views"), ".gonja")
	require.NoError(t, engine.Load())

	require.Equal(t, expectLayout, render(t, engine, "index", map[string]any{"Title": helloWorld}, "layouts/main"))
}

func Test_EmbedFileSystem(t *testing.T) {
	t.Parallel()
	views, err := fs.Sub(viewsAssets, "views")
	require.NoError(t, err)
	engine := NewFileSystem(http.FS(views), ".gonja")
	require.NoError(t, engine.Load())

	require.Equal(t, `<h1>Hello World! from ancestor</h1>`, render(t, engine, "descendant", map[string]any{"greeting": "World"}))
	require.Equal(t, `<h2>Header</h2><p>Embedded</p>`, render(t, engine, "pages/nested", map[string]any{"Title": "Embedded"}))
}

func Test_AddFunc(t *testing.T) {
	t.Parallel()
	engine := NewFileSystem(http.Dir("./views"), ".gonja")
	engine.AddFunc("isAdmin", func(user string) bool { return user == admin })
	require.NoError(t, engine.Load())

	require.Equal(t, `<h1>Hello, Admin!</h1>`, render(t, engine, admin, map[string]any{"user": admin}))
	require.Equal(t, `<h1>Access denied!</h1>`, render(t, engine, admin, map[string]any{"user": "guest"}))
	require.Equal(t, `<!DOCTYPE html><html><head><title>Main</title></head><body><h2>Header</h2><h1>Hello, Admin!</h1><h2>Footer</h2></body></html>`,
		render(t, engine, "extended", map[string]any{userKey: admin}, "layouts/main"))
}

func Test_AddFuncMap(t *testing.T) {
	t.Parallel()
	dir := writeViews(t, map[string]string{"func_map.gonja": `<h2>{{ lower(Var1) }}</h2><p>{{ upper(Var2) }}</p>`})
	engine := New(dir, ".gonja")
	engine.AddFuncMap(map[string]any{"lower": strings.ToLower, "upper": strings.ToUpper})
	require.NoError(t, engine.Load())

	require.Equal(t, `<h2>lower</h2><p>UPPER</p>`, render(t, engine, "func_map", map[string]any{"Var1": "LOwEr", "Var2": "upPEr"}))
	require.Contains(t, engine.FuncMap(), "lower")
	require.Contains(t, engine.FuncMap(), "upper")
}

func Test_Binding_Types(t *testing.T) {
	t.Parallel()
	engine := New("./views", ".gonja")
	require.NoError(t, engine.Load())

	require.Equal(t, `<h1>custom</h1>`, render(t, engine, "simple", customMap{"Title": "custom"}))
	require.Equal(t, `<h1>pointer</h1>`, render(t, engine, "simple", &map[string]any{"Title": "pointer"}))
	require.Equal(t, `<h1></h1>`, render(t, engine, "simple", nil))
	require.Equal(t, `<h1></h1>`, render(t, engine, "simple", "unsupported"))

	binding := map[string]any{"Title": helloWorld}
	require.Equal(t, expectLayout, render(t, engine, "index", binding, "layouts/main"))
	require.Equal(t, map[string]any{"Title": helloWorld}, binding)
}

func Test_XSS(t *testing.T) {
	t.Parallel()
	engine := New("./views", ".gonja")
	require.NoError(t, engine.Load())

	require.Equal(t,
		`<!DOCTYPE html><html><head><title>Main</title></head><body><h2>Header</h2><h1>&lt;script&gt;alert(&#39;XSS&#39;)&lt;/script&gt;</h1><h2>Footer</h2></body></html>`,
		render(t, engine, "index", map[string]any{"Title": "<script>alert('XSS')</script>"}, "layouts/main"))
}

func Test_SafeFilter(t *testing.T) {
	t.Parallel()
	dir := writeViews(t, map[string]string{"safe.gonja": `{{ html | safe }}|{{ html }}`})
	engine := New(dir, ".gonja")

	require.Equal(t, `<b>bold</b>|&lt;b&gt;bold&lt;/b&gt;`, render(t, engine, "safe", map[string]any{"html": "<b>bold</b>"}))
}

func Test_Super_Safe(t *testing.T) {
	t.Parallel()
	dir := writeViews(t, map[string]string{
		"parent.gonja": `{% block content %}<b>{{ Title }}</b>{% endblock %}`,
		"child.gonja":  `{% extends "parent.gonja" %}{% block content %}{{ super() | safe }}<i>child</i>{% endblock %}`,
	})
	engine := New(dir, ".gonja")

	require.Equal(t, `<b>&lt;x&gt;</b><i>child</i>`, render(t, engine, "child", map[string]any{"Title": "<x>"}))
}

func Test_XSS_WithAutoEscapeDisabled(t *testing.T) {
	t.Parallel()
	engine := New("./views", ".gonja")
	engine.SetAutoEscape(false)
	require.NoError(t, engine.Load())

	require.Equal(t,
		`<!DOCTYPE html><html><head><title>Main</title></head><body><h2>Header</h2><h1><script>alert('XSS')</script></h1><h2>Footer</h2></body></html>`,
		render(t, engine, "index", map[string]any{"Title": "<script>alert('XSS')</script>"}, "layouts/main"))
}

func Test_SetAutoEscape_AfterLoad(t *testing.T) {
	t.Parallel()
	engine := New("./views", ".gonja")
	require.NoError(t, engine.Load())
	binding := map[string]any{"Title": "<b>"}

	require.Equal(t, `<h1>&lt;b&gt;</h1>`, render(t, engine, "simple", binding))
	engine.SetAutoEscape(false)
	require.Equal(t, `<h1><b></h1>`, render(t, engine, "simple", binding))
	engine.SetAutoEscape(true)
	require.Equal(t, `<h1>&lt;b&gt;</h1>`, render(t, engine, "simple", binding))
}

func Test_Delims(t *testing.T) {
	t.Parallel()
	dir := writeViews(t, map[string]string{"delims.gonja": `<h1>[[ Title ]]</h1>{{ Title }}`})
	engine := New(dir, ".gonja")
	engine.Delims("[[", "]]")
	require.NoError(t, engine.Load())

	require.Equal(t, `<h1>Hello</h1>{{ Title }}`, render(t, engine, "delims", map[string]any{"Title": hello}))

	defaults := New(dir, ".gonja")
	defaults.Delims("", "")
	require.Equal(t, `<h1>[[ Title ]]</h1>Hello`, render(t, defaults, "delims", map[string]any{"Title": hello}))
}

func Test_Reload(t *testing.T) {
	t.Parallel()
	dir := writeViews(t, map[string]string{"reload.gonja": "before reload"})
	engine := New(dir, ".gonja")
	engine.Reload(true)
	require.NoError(t, engine.Load())
	require.Equal(t, "before reload", render(t, engine, "reload", nil))

	require.NoError(t, os.WriteFile(filepath.Join(dir, "reload.gonja"), []byte("after reload"), 0o600))
	require.Equal(t, "after reload", render(t, engine, "reload", nil))
}

func Test_Load_Retry(t *testing.T) {
	t.Parallel()
	dir := writeViews(t, map[string]string{"index.gonja": `{% if %}`})
	engine := New(dir, ".gonja")
	require.Error(t, engine.Load())

	require.NoError(t, os.WriteFile(filepath.Join(dir, "index.gonja"), []byte(`OK-{{ Title }}`), 0o600))
	require.Equal(t, "OK-1", render(t, engine, "index", map[string]any{"Title": "1"}))

	require.NoError(t, os.WriteFile(filepath.Join(dir, "index.gonja"), []byte(`{% if %}`), 0o600))
	require.Error(t, engine.Load())

	require.NoError(t, os.WriteFile(filepath.Join(dir, "index.gonja"), []byte(`OK-{{ Title }}`), 0o600))
	require.Equal(t, "OK-2", render(t, engine, "index", map[string]any{"Title": "2"}))
}

func Test_Render_Failure_Writes_Nothing(t *testing.T) {
	t.Parallel()
	dir := writeViews(t, map[string]string{
		"boom.gonja":   `PREFIX-{{ boom() }}-SUFFIX`,
		"page.gonja":   `<p>ok</p>`,
		"layout.gonja": `LAYOUT-{{ embed }}-{{ boom() }}`,
	})
	engine := New(dir, ".gonja")
	engine.AddFunc("boom", func() (string, error) { return "", errors.New("kaboom") })
	require.NoError(t, engine.Load())

	var buf bytes.Buffer
	require.ErrorContains(t, engine.Render(&buf, "boom", nil), "kaboom")
	require.ErrorContains(t, engine.Render(&buf, "boom", nil, "layout"), "kaboom")
	require.ErrorContains(t, engine.Render(&buf, "page", nil, "layout"), "kaboom")
	require.Empty(t, buf.String())
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) {
	return 0, io.ErrClosedPipe
}

func Test_Render_WriterError(t *testing.T) {
	t.Parallel()
	engine := New("./views", ".gonja")
	require.NoError(t, engine.Load())

	require.ErrorIs(t, engine.Render(failingWriter{}, "simple", nil), io.ErrClosedPipe)
	require.ErrorIs(t, engine.Render(failingWriter{}, "simple", nil, "layouts/main"), io.ErrClosedPipe)
}

func Test_Include_StaysInsideViews(t *testing.T) {
	t.Parallel()
	root := writeViews(t, map[string]string{
		"secret.gonja":                  "SECRET",
		"views/partial.gonja":           "PARTIAL",
		"views/parent.gonja":            `{% include "../secret.gonja" %}`,
		"views/absolute.gonja":          `{% include "/../secret.gonja" %}`,
		"views/clamped.gonja":           `{% include "../partial.gonja" %}`,
		"views/clamped_absolute.gonja":  `{% include "/../partial.gonja" %}`,
		"views/sub/relative.gonja":      `{% include "partial.gonja" %}`,
		"views/sub/dotdot.gonja":        `{% include "sub/../partial.gonja" %}`,
		"views/sub/outside_extends.txt": "ignored, wrong extension",
	})
	engine := New(filepath.Join(root, "views"), ".gonja")
	require.NoError(t, engine.Load())

	for _, name := range []string{"parent", "absolute"} {
		var buf bytes.Buffer
		require.ErrorContains(t, engine.Render(&buf, name, nil), "secret.gonja does not exist", name)
		require.NotContains(t, buf.String(), "SECRET")
	}
	for _, name := range []string{"clamped", "clamped_absolute"} {
		var buf bytes.Buffer
		require.ErrorContains(t, engine.Render(&buf, name, nil), "partial.gonja does not exist", name)
		require.NotContains(t, buf.String(), "PARTIAL")
	}
	require.Equal(t, "PARTIAL", render(t, engine, "sub/relative", nil))
	require.Equal(t, "PARTIAL", render(t, engine, "sub/dotdot", nil))
}

func Test_Extends_Missing_FailsLoad(t *testing.T) {
	t.Parallel()
	dir := writeViews(t, map[string]string{"child.gonja": `{% extends "../outside.gonja" %}`})
	engine := New(dir, ".gonja")
	require.ErrorContains(t, engine.Load(), "outside.gonja does not exist")
}

func Test_ViewLoader(t *testing.T) {
	t.Parallel()
	loader := viewLoader{"/a.gonja": "A", "/dir/b.gonja": "B"}

	resolved, err := loader.Resolve("dir/../a.gonja")
	require.NoError(t, err)
	require.Equal(t, "/a.gonja", resolved)

	resolved, err = loader.Resolve("/dir/b.gonja")
	require.NoError(t, err)
	require.Equal(t, "/dir/b.gonja", resolved)

	for _, name := range []string{"../../a.gonja/../etc/passwd", "../a.gonja", "/../a.gonja", "dir/../../a.gonja", "..", "/"} {
		_, err = loader.Resolve(name)
		require.EqualError(t, err, "gonja: template "+name+" does not exist")
	}

	reader, err := loader.Read("dir/b.gonja")
	require.NoError(t, err)
	content, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.Equal(t, "B", string(content))

	_, err = loader.Read("missing.gonja")
	require.Error(t, err)

	inherited, err := loader.Inherit("dir/b.gonja")
	require.NoError(t, err)
	require.Equal(t, loader, inherited)
}

func Test_Render_Concurrent(t *testing.T) {
	t.Parallel()
	engine := New("./views", ".gonja")
	engine.AddFunc("isAdmin", func(user string) bool { return user == admin })
	require.NoError(t, engine.Load())

	const rounds = 20
	errs := make([]error, rounds)
	outs := make([]string, rounds)
	var wg sync.WaitGroup
	for i := range rounds {
		wg.Go(func() {
			var buf bytes.Buffer
			errs[i] = engine.Render(&buf, "index", map[string]any{"Title": helloWorld}, "layouts/main")
			outs[i] = trim(buf.String())
		})
	}
	wg.Wait()

	for i := range rounds {
		require.NoError(t, errs[i])
		require.Equal(t, expectLayout, outs[i])
	}
}

func Test_Render_Reentrant(t *testing.T) {
	t.Parallel()
	dir := writeViews(t, map[string]string{
		"outer.gonja": `X{{ inner() }}Y`,
		"child.gonja": `[{{ Title }}]`,
	})
	engine := New(dir, ".gonja")
	engine.AddFunc("inner", func() (string, error) {
		var buf bytes.Buffer
		if err := engine.Render(&buf, "child", map[string]any{"Title": "C"}); err != nil {
			return "", err
		}
		return buf.String(), nil
	})
	require.NoError(t, engine.Load())

	done := make(chan string, 1)
	go func() {
		var buf bytes.Buffer
		if err := engine.Render(&buf, "outer", nil); err != nil {
			done <- "ERR:" + err.Error()
			return
		}
		done <- buf.String()
	}()

	select {
	case out := <-done:
		require.Equal(t, "X[C]Y", out)
	case <-time.After(5 * time.Second):
		t.Fatal("re-entrant render deadlocked")
	}
}

func Benchmark_Gonja(b *testing.B) {
	expectSimple := `<h1>Hello, World!</h1>`
	expectExtended := `<!DOCTYPE html><html><head><title>Main</title></head><body><h2>Header</h2><h1>Hello, Admin!</h1><h2>Footer</h2></body></html>`
	engine := New("./views", ".gonja")
	engine.AddFunc("isAdmin", func(user string) bool { return user == admin })
	require.NoError(b, engine.Load())

	b.Run("simple", func(bb *testing.B) {
		bb.ReportAllocs()
		var buf bytes.Buffer
		for bb.Loop() {
			buf.Reset()
			//nolint:errcheck // Return value not needed for benchmark
			_ = engine.Render(&buf, "simple", map[string]any{"Title": helloWorld})
		}
	})

	b.Run("extended", func(bb *testing.B) {
		bb.ReportAllocs()
		var buf bytes.Buffer
		for bb.Loop() {
			buf.Reset()
			//nolint:errcheck // Return value not needed for benchmark
			_ = engine.Render(&buf, "extended", map[string]any{userKey: admin}, "layouts/main")
		}
	})

	b.Run("simple_asserted", func(bb *testing.B) {
		bb.ReportAllocs()
		var buf bytes.Buffer
		for bb.Loop() {
			buf.Reset()
			require.NoError(bb, engine.Render(&buf, "simple", map[string]any{"Title": helloWorld}))
			require.Equal(bb, expectSimple, trim(buf.String()))
		}
	})

	b.Run("extended_asserted", func(bb *testing.B) {
		bb.ReportAllocs()
		var buf bytes.Buffer
		for bb.Loop() {
			buf.Reset()
			require.NoError(bb, engine.Render(&buf, "extended", map[string]any{userKey: admin}, "layouts/main"))
			require.Equal(bb, expectExtended, trim(buf.String()))
		}
	})
}

func Benchmark_Gonja_Parallel(b *testing.B) {
	expectSimple := `<h1>Hello, Parallel!</h1>`
	expectExtended := `<!DOCTYPE html><html><head><title>Main</title></head><body><h2>Header</h2><h1>Hello, Admin!</h1><h2>Footer</h2></body></html>`
	engine := New("./views", ".gonja")
	engine.AddFunc("isAdmin", func(user string) bool { return user == admin })
	require.NoError(b, engine.Load())

	b.Run("simple", func(bb *testing.B) {
		bb.ReportAllocs()
		bb.RunParallel(func(pb *testing.PB) {
			var buf bytes.Buffer
			for pb.Next() {
				buf.Reset()
				//nolint:errcheck // Return value not needed for benchmark
				_ = engine.Render(&buf, "simple", map[string]any{"Title": "Hello, Parallel!"})
			}
		})
	})

	b.Run("extended", func(bb *testing.B) {
		bb.ReportAllocs()
		bb.RunParallel(func(pb *testing.PB) {
			var buf bytes.Buffer
			for pb.Next() {
				buf.Reset()
				//nolint:errcheck // Return value not needed for benchmark
				_ = engine.Render(&buf, "extended", map[string]any{userKey: admin}, "layouts/main")
			}
		})
	})

	b.Run("simple_asserted", func(bb *testing.B) {
		bb.ReportAllocs()
		bb.RunParallel(func(pb *testing.PB) {
			var buf bytes.Buffer
			for pb.Next() {
				buf.Reset()
				require.NoError(bb, engine.Render(&buf, "simple", map[string]any{"Title": "Hello, Parallel!"}))
				require.Equal(bb, expectSimple, trim(buf.String()))
			}
		})
	})

	b.Run("extended_asserted", func(bb *testing.B) {
		bb.ReportAllocs()
		bb.RunParallel(func(pb *testing.PB) {
			var buf bytes.Buffer
			for pb.Next() {
				buf.Reset()
				require.NoError(bb, engine.Render(&buf, "extended", map[string]any{userKey: admin}, "layouts/main"))
				require.Equal(bb, expectExtended, trim(buf.String()))
			}
		})
	})
}
