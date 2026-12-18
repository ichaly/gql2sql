// Package console serves versioned GraphQL configuration and its optional editor.
package console

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

//go:embed static
var assets embed.FS

func (my *Workspace) editor() []byte {
	index, _ := assets.ReadFile("static/dist/index.html")
	return []byte(strings.NewReplacer(
		`<base href="./">`, `<base href="`+my.options.Prefix+`console/">`,
		`name="engine-module" content=""`, `name="engine-module" content="`+my.options.Module+`"`,
	).Replace(string(index)))
}

// ServeHTTP accepts the public prefix or the path after a reverse proxy strips it.
func (my *Workspace) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	local, ok := strings.CutPrefix(r.URL.Path, my.options.Prefix)
	if !ok {
		local = strings.TrimPrefix(r.URL.Path, "/")
	}
	if local == "graphql" {
		my.live.Load().handler.ServeHTTP(w, r)
		return
	}
	file, ok := strings.CutPrefix(local, "console/")
	w.Header().Set("Cache-Control", "no-store")
	if !my.options.Enabled || !ok {
		http.NotFound(w, r)
		return
	}
	if _, status := my.actor(r.Context()); status != 0 {
		http.Error(w, http.StatusText(status), status)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if len(my.page) == 0 {
		http.Error(w, "console assets unavailable", http.StatusServiceUnavailable)
		return
	}
	if strings.HasPrefix(file, "assets/") && fs.ValidPath(file) && path.Ext(file) != "" {
		http.ServeFileFS(w, r, assets, "static/dist/"+file)
		return
	}
	if path.Ext(file) != "" || strings.HasPrefix(file, "assets/") {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if r.Method != http.MethodHead {
		_, _ = w.Write(my.page)
	}
}
