// Package console serves the prebuilt Vue application. Import it only when a host mounts the UI.
package console

import (
	"embed"
	"errors"
	"html"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"strings"
)

//go:embed dist
var assets embed.FS

// UI returns a handler for base+"console/". base is the browser-visible application prefix.
func UI(base, module string) (http.Handler, error) {
	if base == "" {
		base = "/"
	}
	if !regexp.MustCompile(`^/(?:[A-Za-z0-9_-]+/)*$`).MatchString(base) || module == "" {
		return nil, errors.New("expected a normalized application base path and module")
	}
	root := base + "console/"
	index, err := assets.ReadFile("dist/index.html")
	if err != nil {
		return nil, err
	}
	page := strings.NewReplacer(`<base href="./">`, `<base href="`+root+`">`, `name="engine-module" content=""`, `name="engine-module" content="`+html.EscapeString(module)+`"`).Replace(string(index))
	dir, err := fs.Sub(assets, "dist")
	if err != nil {
		return nil, err
	}
	files := http.FileServerFS(dir)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" && r.Method != "HEAD" {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", 405)
			return
		}
		local, ok := strings.CutPrefix(r.URL.Path, root)
		prefix := root
		if !ok && root != "/console/" {
			prefix = "/console/"
			local, ok = strings.CutPrefix(r.URL.Path, prefix)
		}
		if !ok {
			http.NotFound(w, r)
			return
		}
		if strings.HasPrefix(local, "assets/") {
			if !fs.ValidPath(local) || path.Ext(local) == "" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			http.StripPrefix(prefix, files).ServeHTTP(w, r)
			return
		}
		if path.Ext(local) != "" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.Method != "HEAD" {
			_, _ = w.Write([]byte(page))
		}
	}), nil
}
