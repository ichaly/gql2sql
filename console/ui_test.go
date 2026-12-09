package console

import (
	"io/fs"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProxyPrefix(t *testing.T) {
	h, err := UI("/apps/catalog/", "catalog")
	if err != nil {
		t.Fatal(err)
	}
	assets, err := fs.Glob(assets, "dist/assets/*.js")
	if err != nil || len(assets) == 0 {
		t.Fatal("missing bundle", err)
	}
	for _, prefix := range []string{"/apps/catalog/console/", "/console/"} {
		for _, tc := range []struct {
			method, path string
			status       int
			body         string
		}{
			{"GET", "resources/products", 200, `<base href="/apps/catalog/console/">`},
			{"GET", strings.TrimPrefix(assets[0], "dist/"), 200, ""},
			{"HEAD", "history", 200, ""},
			{"GET", "assets/missing.css", 404, ""},
			{"POST", "", 405, ""},
		} {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(tc.method, prefix+tc.path, nil))
			if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.body) || tc.method == "HEAD" && w.Body.Len() != 0 {
				t.Fatalf("%s %s: %d", tc.method, prefix+tc.path, w.Code)
			}
		}
	}
}
