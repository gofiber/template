//nolint:paralleltest // running these in parallel causes a data race
package django

import (
	"bytes"
	"embed"
	"errors"
	"io/fs"
	"math/rand"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
	"unicode"

	"github.com/flosch/pongo2/v6"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type customMap map[string]interface{}

type customKey string

const (
	admin = "admin"
)

func trim(str string) string {
	trimmed := strings.TrimSpace(regexp.MustCompile(`\s+`).ReplaceAllString(str, " "))
	trimmed = strings.ReplaceAll(trimmed, " <", "<")
	trimmed = strings.ReplaceAll(trimmed, "> ", ">")
	return trimmed
}

func Test_Render(t *testing.T) {
	engine := New("./views", ".django")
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
	engine := New("./views", ".django")
	engine.Debug(true)
	require.NoError(t, engine.Load())

	var buf bytes.Buffer
	err := engine.Render(&buf, "index", map[string]interface{}{
		"Title": "Hello, World!",
	}, "layouts/main")
	require.NoError(t, err)

	expect := `<!DOCTYPE html><html><head><title>Main</title></head><body><h2>Header</h2><h1>Hello, World!</h1><h2>Footer</h2></body></html>`
	result := trim(buf.String())
	require.Equal(t, expect, result)
}

func Test_Empty_Layout(t *testing.T) {
	engine := New("./views", ".django")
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

func Test_Invalid_Identifiers(t *testing.T) {
	engine := New("./views", ".django")
	engine.Debug(true)
	require.NoError(t, engine.Load())

	var buf bytes.Buffer
	err := engine.Render(&buf, "index", map[string]interface{}{
		"Title":               "Hello, World!",
		"Invalid.Identifiers": "Don't return error from checkForValidIdentifiers!",
	}, "")
	require.NoError(t, err)

	expect := `<h2>Header</h2><h1>Hello, World!</h1><h2>Footer</h2>`
	result := trim(buf.String())
	require.Equal(t, expect, result)
}

func Test_GetPongoBinding(t *testing.T) {
	// Test with pongo2.Context
	ctx := pongo2.Context{"key1": "value1"}
	result := getPongoBinding(ctx)
	assert.Equal(t, ctx, result, "Expected the same context")

	// Test with map[string]interface{}
	mapBinding := map[string]interface{}{"key2": "value2"}
	result = getPongoBinding(mapBinding)
	assert.Equal(t, pongo2.Context(mapBinding), result, "Expected the same context")

	// Test with custom map type (fiber.Map compatible)
	custom := customMap{"key3": "value3"}
	result = getPongoBinding(custom)
	assert.Equal(t, pongo2.Context{"key3": "value3"}, result, "Expected the same context")

	// Test with a pointer to a map
	result = getPongoBinding(&custom)
	assert.Equal(t, pongo2.Context{"key3": "value3"}, result, "Expected the pointer to be followed")
	assert.Nil(t, getPongoBinding((*customMap)(nil)), "Expected nil for a nil pointer")

	// Test with named key and value types
	result = getPongoBinding(map[customKey]int{"key4": 4, "invalid.key": 5})
	assert.Equal(t, pongo2.Context{"key4": 4}, result, "Expected the entries to be copied")

	// Test with unsupported type
	result = getPongoBinding("unsupported")
	assert.Nil(t, result, "Expected nil for unsupported type")

	// Test with invalid key
	invalidCtx := pongo2.Context{"key1": "value1", "invalid.key": "value2"}
	result = getPongoBinding(invalidCtx)
	assert.Equal(t, pongo2.Context{"key1": "value1"}, result, "Expected the same context")
}

func Test_IsValidKey(t *testing.T) {
	assert.True(t, isValidKey("key1"), "Expected true for valid key")
	assert.False(t, isValidKey(""), "Expected false for empty key")
	assert.False(t, isValidKey("invalid.key"), "Expected false for invalid key")
	assert.False(t, isValidKey("invalid-key"), "Expected false for invalid key")
	assert.False(t, isValidKey("key1\n"), "Expected false for invalid key")
	assert.False(t, isValidKey("key1 "), "Expected false for invalid key")
	assert.False(t, isValidKey("👍"), "Expected false for invalid key")
	assert.False(t, isValidKey("你好"), "Expected false for invalid key")

	// do sume fuzzing where we generate 1000 random strings and check if they are valid keys
	// valid keys match the following regex: [a-zA-Z0-9_]+
	reValidkeys := regexp.MustCompile(`^[a-zA-Z0-9_]+$`)
	for i := 0; i < 1000; i++ {
		key := generateRandomString(10)
		assert.Equal(t, reValidkeys.MatchString(key), isValidKey(key), "Expected the same result for key")
	}
}

// generateRandomString generates a random string of length n
// with printable, non-whitespace characters
//
// helper function for Test_IsValidKey
func generateRandomString(n int) string {
	b := make([]rune, n)
	for i := range b {
		for {
			c := rune(rand.Intn(0x10FFFF))                 // generate a random rune
			if !unicode.IsSpace(c) && unicode.IsPrint(c) { // check if it's a printable, non-whitespace character
				b[i] = c
				break
			}
		}
	}
	return string(b)
}

func Test_FileSystem(t *testing.T) {
	engine := NewFileSystem(http.Dir("./views"), ".django")
	engine.Debug(true)
	require.NoError(t, engine.Load())

	var buf bytes.Buffer
	err := engine.Render(&buf, "index", map[string]interface{}{
		"Title": "Hello, World!",
	}, "layouts/main")
	require.NoError(t, err)

	expect := `<!DOCTYPE html><html><head><title>Main</title></head><body><h2>Header</h2><h1>Hello, World!</h1><h2>Footer</h2></body></html>`
	result := trim(buf.String())
	require.Equal(t, expect, result)
}

func Test_AddFunc(t *testing.T) {
	engine := NewFileSystem(http.Dir("./views"), ".django")
	engine.Debug(true)

	engine.AddFunc("isAdmin", func(user string) bool {
		return user == admin
	})
	require.NoError(t, engine.Load())

	var buf bytes.Buffer
	err := engine.Render(&buf, admin, map[string]interface{}{
		"user": admin,
	},
	)
	require.NoError(t, err)

	expect := `<h1>Hello, Admin!</h1>`
	result := trim(buf.String())
	require.Equal(t, expect, result)
}

func Test_Reload(t *testing.T) {
	engine := NewFileSystem(http.Dir("./views"), ".django")
	engine.Reload(true) // Optional. Default: false

	engine.AddFunc("isAdmin", func(user string) bool {
		return user == admin
	})
	require.NoError(t, engine.Load())

	err := os.WriteFile("./views/ShouldReload.django", []byte("after ShouldReload\n"), 0o600)
	require.NoError(t, err)

	defer func() {
		err := os.WriteFile("./views/ShouldReload.django", []byte("before ShouldReload\n"), 0o600)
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

//go:embed views
var viewsAsssets embed.FS

func Test_PathForwardingFileSystem(t *testing.T) {
	engine := NewPathForwardingFileSystem(http.FS(viewsAsssets), "/views", ".django")
	engine.Debug(true)
	require.NoError(t, engine.Load())

	var buf bytes.Buffer
	err := engine.Render(&buf, "descendant", map[string]interface{}{
		"greeting": "World",
	})
	require.NoError(t, err)

	expect := `<h1>Hello World! from ancestor</h1>`
	result := trim(buf.String())
	require.Equal(t, expect, result)
}

func Test_PathForwardingFileSystem_Root(t *testing.T) {
	views, err := fs.Sub(viewsAsssets, "views")
	require.NoError(t, err)

	for _, directory := range []string{"/", "."} {
		engine := NewPathForwardingFileSystem(http.FS(views), directory, ".django")
		require.NoError(t, engine.Load(), directory)
	}
}

func Test_Load_Missing_Directory(t *testing.T) {
	require.Error(t, New("./missing", ".django").Load())
}

func Test_Load_Symlinked_Directory(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(dir+"/release", 0o750))
	require.NoError(t, os.WriteFile(dir+"/release/index.django", []byte(`{% include "partial.django" %}!`), 0o600))
	require.NoError(t, os.WriteFile(dir+"/release/partial.django", []byte(`OK`), 0o600))
	if err := os.Symlink(dir+"/release", dir+"/views"); err != nil {
		t.Skipf("symlinks are not available: %v", err)
	}

	var buf bytes.Buffer
	require.NoError(t, New(dir+"/views", ".django").Render(&buf, "index", nil))
	require.Equal(t, "OK!", buf.String())
}

// countingFS counts the files that are open.
type countingFS struct {
	http.FileSystem
	open int
}

type countedFile struct {
	http.File
	fs *countingFS
}

func (c *countingFS) Open(name string) (http.File, error) {
	file, err := c.FileSystem.Open(name)
	if err != nil {
		return nil, err
	}
	c.open++
	return countedFile{File: file, fs: c}, nil
}

func (f countedFile) Close() error {
	f.fs.open--
	return f.File.Close()
}

func Test_FileSystem_Closes_Files(t *testing.T) {
	files := &countingFS{FileSystem: http.FS(fstest.MapFS{
		"index.django":   {Data: []byte(`{% include "partial.django" %}{% include name %}`)},
		"partial.django": {Data: []byte(`P`)},
	})}
	engine := NewFileSystem(files, ".django")
	require.NoError(t, engine.Load())
	require.Zero(t, files.open, "load left files open")

	// An include with a computed name is read on every render.
	var buf bytes.Buffer
	require.NoError(t, engine.Render(&buf, "index", map[string]interface{}{"name": "partial.django"}))
	require.Equal(t, "PP", buf.String())
	require.Zero(t, files.open, "render left files open")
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
	err = os.WriteFile(dir+"/func_map.django", []byte(`<h2>{{Var1|lower}}</h2><p>{{Var2|upper}}</p>`), 0o600)
	require.NoError(t, err)

	engine := New(dir, ".django")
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

func Test_Invalid_Template(t *testing.T) {
	engine := New("./views", ".django")
	require.NoError(t, engine.Load())

	var buf bytes.Buffer
	err := engine.Render(&buf, "invalid", nil)
	require.Error(t, err)
}

func Test_Render_Failure_Writes_Nothing(t *testing.T) {
	dir, err := os.MkdirTemp(".", "")
	require.NoError(t, err)

	defer func() {
		err := os.RemoveAll(dir)
		require.NoError(t, err)
	}()

	err = os.WriteFile(dir+"/boom.django", []byte(`PREFIX-{{ boom() }}-SUFFIX`), 0o600)
	require.NoError(t, err)

	engine := New(dir, ".django")
	require.NoError(t, engine.Load())

	// A render that fails part way through must leave the writer untouched.
	var buf bytes.Buffer
	err = engine.Render(&buf, "boom", map[string]interface{}{
		"boom": func() (string, error) { return "", errors.New("kaboom") },
	})
	require.Error(t, err)
	require.Empty(t, buf.String())
}

func Test_Invalid_Layout(t *testing.T) {
	engine := New("./views", ".django")
	require.NoError(t, engine.Load())

	var buf bytes.Buffer
	err := engine.Render(&buf, "index", nil, "invalid")
	require.Error(t, err)
}

func Test_XSS(t *testing.T) {
	engine := New("./views", ".django")
	require.NoError(t, engine.Load())

	var buf bytes.Buffer
	err := engine.Render(&buf, "index", map[string]interface{}{
		"Title": "<script>alert('XSS')</script>",
	}, "layouts/main")
	require.NoError(t, err)

	expect := `<!DOCTYPE html><html><head><title>Main</title></head><body><h2>Header</h2><h1>&lt;script&gt;alert(&#39;XSS&#39;)&lt;/script&gt;</h1><h2>Footer</h2></body></html>`
	result := trim(buf.String())
	require.Equal(t, expect, result)
}

func Test_XSS_WithAutoEscapeDisabled(t *testing.T) {
	engine := New("./views", ".django")
	engine.SetAutoEscape(false)
	require.NoError(t, engine.Load())

	var buf bytes.Buffer
	err := engine.Render(&buf, "index", map[string]interface{}{
		"Title": "<script>alert('XSS')</script>",
	}, "layouts/main")
	require.NoError(t, err)

	expect := `<!DOCTYPE html><html><head><title>Main</title></head><body><h2>Header</h2><h1><script>alert('XSS')</script></h1><h2>Footer</h2></body></html>`
	result := trim(buf.String())
	require.Equal(t, expect, result)
}

func Benchmark_Django(b *testing.B) {
	expectSimple := `<h1>Hello, World!</h1>`
	expectExtended := `<!DOCTYPE html><html><head><title>Main</title></head><body><h2>Header</h2><h1>Hello, Admin!</h1><h2>Footer</h2></body></html>`
	engine := New("./views", ".django")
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

	b.Run("simple_with_invalid_binding_keys", func(bb *testing.B) {
		bb.ReportAllocs()
		bb.ResetTimer()
		var buf bytes.Buffer
		for i := 0; i < bb.N; i++ {
			buf.Reset()
			//nolint:gosec,errcheck // Return value not needed for benchmark
			_ = engine.Render(&buf, "simple", map[string]interface{}{
				"Title":       "Hello, World!",
				"Invalid_Key": "Don't return error from checkForValidIdentifiers!",
			})
		}
	})

	b.Run("extended_with_invalid_binding_keys", func(bb *testing.B) {
		bb.ReportAllocs()
		bb.ResetTimer()
		var buf bytes.Buffer
		for i := 0; i < bb.N; i++ {
			buf.Reset()
			//nolint:gosec,errcheck // Return value not needed for benchmark
			_ = engine.Render(&buf, "extended", map[string]interface{}{
				"User":        admin,
				"Invalid_Key": "Don't return error from checkForValidIdentifiers!",
			}, "layouts/main")
		}
	})

	named := customMap{
		"Title": "Hello, World!", "User": admin, "Path": "/", "Year": 2026, "Debug": false, "Items": []string{"a"},
	}
	b.Run("simple_named_map", func(bb *testing.B) {
		bb.ReportAllocs()
		var buf bytes.Buffer
		for bb.Loop() {
			buf.Reset()
			//nolint:gosec,errcheck // Return value not needed for benchmark
			_ = engine.Render(&buf, "simple", named)
		}
	})

	b.Run("extended_named_map", func(bb *testing.B) {
		bb.ReportAllocs()
		var buf bytes.Buffer
		for bb.Loop() {
			buf.Reset()
			//nolint:gosec,errcheck // Return value not needed for benchmark
			_ = engine.Render(&buf, "extended", named, "layouts/main")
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

	b.Run("simple_with_invalid_binding_keys_asserted", func(bb *testing.B) {
		bb.ReportAllocs()
		bb.ResetTimer()
		var buf bytes.Buffer
		for i := 0; i < bb.N; i++ {
			buf.Reset()
			err := engine.Render(&buf, "simple", map[string]interface{}{
				"Title":       "Hello, World!",
				"Invalid_Key": "Don't return error from checkForValidIdentifiers!",
			})
			require.NoError(bb, err)
			require.Equal(bb, expectSimple, trim(buf.String()))
		}
	})

	b.Run("extended_with_invalid_binding_keys_asserted", func(bb *testing.B) {
		bb.ReportAllocs()
		bb.ResetTimer()
		var buf bytes.Buffer
		for i := 0; i < bb.N; i++ {
			buf.Reset()
			err := engine.Render(&buf, "extended", map[string]interface{}{
				"User":        admin,
				"Invalid_Key": "Don't return error from checkForValidIdentifiers!",
			}, "layouts/main")
			require.NoError(bb, err)
			require.Equal(bb, expectExtended, trim(buf.String()))
		}
	})
}

func Benchmark_Django_Parallel(b *testing.B) {
	expectSimple := `<h1>Hello, Parallel!</h1>`
	expectExtended := `<!DOCTYPE html><html><head><title>Main</title></head><body><h2>Header</h2><h1>Hello, Admin!</h1><h2>Footer</h2></body></html>`
	engine := New("./views", ".django")
	engine.AddFunc("isAdmin", func(user string) bool {
		return user == "admin"
	})
	require.NoError(b, engine.Load())

	b.Run("simple", func(bb *testing.B) {
		bb.ReportAllocs()
		bb.ResetTimer()
		bb.RunParallel(func(pb *testing.PB) {
			var buf bytes.Buffer
			for pb.Next() {
				buf.Reset()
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
			var buf bytes.Buffer
			for pb.Next() {
				buf.Reset()
				//nolint:gosec,errcheck // Return value not needed for benchmark
				_ = engine.Render(&buf, "extended", map[string]interface{}{
					"User": "admin",
				}, "layouts/main")
			}
		})
	})

	b.Run("simple_with_invalid_binding_keys", func(bb *testing.B) {
		bb.ReportAllocs()
		bb.ResetTimer()
		bb.RunParallel(func(pb *testing.PB) {
			var buf bytes.Buffer
			for pb.Next() {
				buf.Reset()
				//nolint:gosec,errcheck // Return value not needed for benchmark
				_ = engine.Render(&buf, "simple", map[string]interface{}{
					"Title":       "Hello, Parallel!",
					"Invalid_Key": "Don't return error from checkForValidIdentifiers!",
				})
			}
		})
	})

	b.Run("extended_with_invalid_binding_keys", func(bb *testing.B) {
		bb.ReportAllocs()
		bb.ResetTimer()
		bb.RunParallel(func(pb *testing.PB) {
			var buf bytes.Buffer
			for pb.Next() {
				buf.Reset()
				//nolint:gosec,errcheck // Return value not needed for benchmark
				_ = engine.Render(&buf, "extended", map[string]interface{}{
					"User":        "admin",
					"Invalid_Key": "Don't return error from checkForValidIdentifiers!",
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

	b.Run("simple_with_invalid_binding_keys_asserted", func(bb *testing.B) {
		bb.ReportAllocs()
		bb.ResetTimer()
		bb.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				var buf bytes.Buffer
				err := engine.Render(&buf, "simple", map[string]interface{}{
					"Title":       "Hello, Parallel!",
					"Invalid_Key": "Don't return error from checkForValidIdentifiers!",
				})
				require.NoError(bb, err)
				require.Equal(bb, expectSimple, trim(buf.String()))
			}
		})
	})

	b.Run("extended_with_invalid_binding_keys_asserted", func(bb *testing.B) {
		bb.ReportAllocs()
		bb.ResetTimer()
		bb.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				var buf bytes.Buffer
				err := engine.Render(&buf, "extended", map[string]interface{}{
					"User":        "admin",
					"Invalid_Key": "Don't return error from checkForValidIdentifiers!",
				}, "layouts/main")
				require.NoError(bb, err)
				require.Equal(bb, expectExtended, trim(buf.String()))
			}
		})
	})
}

func Test_Render_Concurrent(t *testing.T) {
	engine := New("./views", ".django")
	require.NoError(t, engine.Load())

	var first bytes.Buffer
	require.NoError(t, engine.Render(&first, "index", map[string]interface{}{"Title": "C"}))
	before := first.String()

	// Concurrent renders pin pongo2's executes-without-writes claim under -race.
	const rounds = 20
	errs := make([]error, rounds)
	outs := make([]string, rounds)
	var wg sync.WaitGroup
	for i := range rounds {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var buf bytes.Buffer
			errs[i] = engine.Render(&buf, "index", map[string]interface{}{"Title": "C"})
			outs[i] = buf.String()
		}()
	}
	wg.Wait()

	for i := range rounds {
		require.NoError(t, errs[i])
		require.Equal(t, before, outs[i])
	}
}

func Test_Render_TrimBlocks_Concurrent(t *testing.T) {
	engine := New("./views", ".django")
	require.NoError(t, engine.Load())

	// Trim options make pongo2 rewrite tokens at execution; these must serialize.
	engine.Templates["index"].Options.TrimBlocks = true

	const rounds = 8
	errs := make([]error, rounds)
	var wg sync.WaitGroup
	for i := range rounds {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var buf bytes.Buffer
			errs[i] = engine.Render(&buf, "index", map[string]interface{}{"Title": "x"})
		}()
	}
	wg.Wait()

	for i := range rounds {
		require.NoError(t, errs[i])
	}
}

func Test_Load_Retry(t *testing.T) {
	dir, err := os.MkdirTemp(".", "")
	require.NoError(t, err)

	defer func() {
		err := os.RemoveAll(dir)
		require.NoError(t, err)
	}()

	err = os.WriteFile(dir+"/index.django", []byte(`{% if %}`), 0o600)
	require.NoError(t, err)

	engine := New(dir, ".django")
	require.Error(t, engine.Load())

	// Once the cause is gone, the next render has to reload and serve.
	err = os.WriteFile(dir+"/index.django", []byte(`OK-{{ Title }}`), 0o600)
	require.NoError(t, err)

	var buf bytes.Buffer
	require.NoError(t, engine.Render(&buf, "index", map[string]interface{}{"Title": "1"}))
	require.Equal(t, "OK-1", buf.String())

	// A failed reload of a loaded engine must not stick either.
	err = os.WriteFile(dir+"/index.django", []byte(`{% if %}`), 0o600)
	require.NoError(t, err)
	require.Error(t, engine.Load())

	err = os.WriteFile(dir+"/index.django", []byte(`OK-{{ Title }}`), 0o600)
	require.NoError(t, err)

	buf.Reset()
	require.NoError(t, engine.Render(&buf, "index", map[string]interface{}{"Title": "2"}))
	require.Equal(t, "OK-2", buf.String())
}

func Test_Load_Failure_Keeps_Templates(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(dir+"/index.django", []byte(`OK`), 0o600))

	engine := New(dir, ".django")
	engine.Reload(true)
	require.NoError(t, engine.Load())
	loaded := engine.Templates["index"]

	// A render that is already past its reload check must still find its template.
	require.NoError(t, os.WriteFile(dir+"/broken.django", []byte(`{% if %}`), 0o600))
	var buf bytes.Buffer
	require.ErrorContains(t, engine.Render(&buf, "index", nil), "parser")
	require.Same(t, loaded, engine.Templates["index"])
}

func Test_AutoEscape_Isolation(t *testing.T) {
	title := "<script>alert('XSS')</script>"
	expEscaped := `<!DOCTYPE html><html><head><title>Main</title></head><body><h2>Header</h2><h1>&lt;script&gt;alert(&#39;XSS&#39;)&lt;/script&gt;</h1><h2>Footer</h2></body></html>`
	expRaw := `<!DOCTYPE html><html><head><title>Main</title></head><body><h2>Header</h2><h1><script>alert('XSS')</script></h1><h2>Footer</h2></body></html>`

	escaped := New("./views", ".django")
	require.NoError(t, escaped.Load())

	unescaped := New("./views", ".django")
	unescaped.SetAutoEscape(false)
	require.NoError(t, unescaped.Load())

	render := func(e *Engine) string {
		t.Helper()
		var buf bytes.Buffer
		require.NoError(t, e.Render(&buf, "index", map[string]interface{}{"Title": title}, "layouts/main"))
		return trim(buf.String())
	}

	// One engine's autoescape setting must not bleed into the other's renders.
	require.Equal(t, expEscaped, render(escaped))
	require.Equal(t, expRaw, render(unescaped))
	require.Equal(t, expEscaped, render(escaped))

	// And not under contention either.
	const rounds = 10
	errs := make([]error, rounds*2)
	outs := make([]string, rounds*2)
	var wg sync.WaitGroup
	for i := range rounds {
		wg.Add(2)
		go func() {
			defer wg.Done()
			var buf bytes.Buffer
			errs[i*2] = escaped.Render(&buf, "index", map[string]interface{}{"Title": title}, "layouts/main")
			outs[i*2] = trim(buf.String())
		}()
		go func() {
			defer wg.Done()
			var buf bytes.Buffer
			errs[i*2+1] = unescaped.Render(&buf, "index", map[string]interface{}{"Title": title}, "layouts/main")
			outs[i*2+1] = trim(buf.String())
		}()
	}
	wg.Wait()

	for i := range rounds {
		require.NoError(t, errs[i*2])
		require.Equal(t, expEscaped, outs[i*2], "another engine's setting bled into an escaped render")
		require.NoError(t, errs[i*2+1])
		require.Equal(t, expRaw, outs[i*2+1], "another engine's setting bled into an unescaped render")
	}
}

func Test_Render_Reentrant(t *testing.T) {
	dir, err := os.MkdirTemp(".", "")
	require.NoError(t, err)
	defer func() { require.NoError(t, os.RemoveAll(dir)) }()

	require.NoError(t, os.WriteFile(dir+"/outer.django", []byte(`X{{ inner() }}Y`), 0o600))
	require.NoError(t, os.WriteFile(dir+"/child.django", []byte(`[{{ Title }}]`), 0o600))

	engine := New(dir, ".django")

	started := make(chan struct{})
	var once sync.Once
	engine.AddFunc("inner", func() string {
		once.Do(func() { close(started) })
		// Give the concurrent SetAutoEscape time to queue on the engine mutex.
		time.Sleep(300 * time.Millisecond)
		var buf bytes.Buffer
		if err := engine.Render(&buf, "child", map[string]interface{}{"Title": "C"}); err != nil {
			return "ERR:" + err.Error()
		}
		return buf.String()
	})
	require.NoError(t, engine.Load())

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-started
		engine.SetAutoEscape(true)
	}()

	done := make(chan error, 1)
	var buf bytes.Buffer
	go func() {
		done <- engine.Render(&buf, "outer", nil)
	}()

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("re-entrant render deadlocked")
	}
	wg.Wait()
	require.Equal(t, "X[C]Y", buf.String())
}

func Test_Render_Nested_Engines(t *testing.T) {
	dir, err := os.MkdirTemp(".", "")
	require.NoError(t, err)
	defer func() { require.NoError(t, os.RemoveAll(dir)) }()

	require.NoError(t, os.WriteFile(dir+"/outer.django", []byte(`A{{ nested() }}Z`), 0o600))
	require.NoError(t, os.WriteFile(dir+"/child.django", []byte(`[{{ Title }}]`), 0o600))

	inner := New(dir, ".django")
	require.NoError(t, inner.Load())

	flipper := New(dir, ".django")
	flipper.SetAutoEscape(false)
	require.NoError(t, flipper.Load())

	started := make(chan struct{})
	var once sync.Once
	outer := New(dir, ".django")
	outer.AddFunc("nested", func() string {
		once.Do(func() { close(started) })
		// Give the opposite-setting render time to queue for the flag flip.
		time.Sleep(300 * time.Millisecond)
		var buf bytes.Buffer
		if err := inner.Render(&buf, "child", map[string]interface{}{"Title": "C"}); err != nil {
			return "ERR:" + err.Error()
		}
		return buf.String()
	})
	require.NoError(t, outer.Load())

	var flipErr error
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-started
		var fbuf bytes.Buffer
		flipErr = flipper.Render(&fbuf, "child", map[string]interface{}{"Title": "F"})
	}()

	done := make(chan error, 1)
	var buf bytes.Buffer
	go func() {
		done <- outer.Render(&buf, "outer", nil)
	}()

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("nested cross-engine render deadlocked")
	}
	wg.Wait()
	require.NoError(t, flipErr)
	require.Equal(t, "A[C]Z", buf.String())
}
