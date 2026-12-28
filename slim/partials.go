package slim

import (
	"bytes"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"

	core "github.com/gofiber/template/v2"
)

// viewFS is where go-slim reads a template from, and the partials it renders.
type viewFS struct {
	files     http.FileSystem
	directory string
	// working directory at load time, which relative names keep referring to
	workDir string
	// source of the template itself, which go-slim opens under an empty name
	template []byte
}

// Open looks a partial up in the views first, then below the working directory.
func (v viewFS) Open(name string) (fs.File, error) {
	if name == "" {
		return source{bytes.NewReader(v.template)}, nil
	}
	if filepath.IsLocal(name) {
		view := filepath.Join(v.directory, name)
		if v.files == nil {
			view = v.abs(view)
		}
		if buf, err := core.ReadFile(filepath.ToSlash(view), v.files); err == nil {
			return source{bytes.NewReader(buf)}, nil
		}
	}
	// go-slim drops the leading slash of an absolute name.
	for _, file := range []string{v.abs(name), "/" + name} {
		if buf, err := os.ReadFile(file); err == nil { // #nosec G304 -- the name comes from a template
			return source{bytes.NewReader(buf)}, nil
		}
	}
	// go-slim prints the error into the page, so it leaves the server's path out.
	return nil, &fs.PathError{Op: "render", Path: name, Err: fs.ErrNotExist}
}

func (v viewFS) abs(file string) string {
	if filepath.IsAbs(file) {
		return file
	}
	return filepath.Join(v.workDir, file)
}

// source is a template held in memory.
type source struct {
	*bytes.Reader
}

func (source) Stat() (fs.FileInfo, error) { return nil, errors.ErrUnsupported }

func (source) Close() error { return nil }
