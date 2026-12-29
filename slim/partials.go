package slim

import (
	"bytes"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"syscall"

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
		view = filepath.ToSlash(view)
		buf, err := core.ReadFile(view, v.files)
		if err == nil {
			return source{bytes.NewReader(buf)}, nil
		}
		if !missing(err) && !isDir(view, v.files) {
			return nil, withoutPath(name, err)
		}
	}
	// go-slim drops the leading slash of an absolute name.
	for _, file := range []string{v.abs(name), "/" + name} {
		buf, err := os.ReadFile(file) // #nosec G304 -- the name comes from a template
		if err == nil {
			return source{bytes.NewReader(buf)}, nil
		}
		if !missing(err) && !isDir(file, nil) {
			return nil, withoutPath(name, err)
		}
	}
	return nil, withoutPath(name, fs.ErrNotExist)
}

// missing reports whether err means that there is no such file, or that a part of its
// path is one.
func missing(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

// isDir is asked after a failed read, whose error differs by platform and file system.
func isDir(name string, files http.FileSystem) bool {
	var info fs.FileInfo
	var err error
	if files == nil {
		info, err = os.Stat(name)
	} else {
		var file http.File
		if file, err = files.Open(name); err != nil {
			return false
		}
		defer file.Close() //nolint:errcheck // Nothing was written
		info, err = file.Stat()
	}
	return err == nil && info.IsDir()
}

// withoutPath leaves the server's path out: go-slim prints the error into the page.
func withoutPath(name string, err error) error {
	if pathErr, ok := errors.AsType[*fs.PathError](err); ok {
		err = pathErr.Err
	}
	return &fs.PathError{Op: "render", Path: name, Err: err}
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
