package router

import (
	"net/http"
	"os"
	"path/filepath"
)

// serveStatic serves a file with content-type detection, ranges and conditional requests.
func serveStatic(w http.ResponseWriter, r *http.Request, file string) {
	f, err := os.Open(file)
	if err != nil {
		pageNotFound(w)
		return
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		pageNotFound(w)
		return
	}
	http.ServeContent(w, r, filepath.Base(file), info.ModTime(), f)
}
