package main

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
)

func testAPI(t *testing.T) http.Handler {
	open := func(seed string) *sql.DB {
		t.Helper()
		db, err := database(seed)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		return db
	}
	api, err := routes(t.Context(), open(articles), open(authors))
	if err != nil {
		t.Fatal(err)
	}
	return api
}

func TestModuleIsolation(t *testing.T) {
	api := testAPI(t)
	const body = `{"query":"query Feed { articles { id title author { name } } }"}`
	for _, tc := range []struct{ tenant, want string }{
		{"A", `[{"author":{"name":"小林"},"id":"1","title":"入门指南"},{"author":null,"id":"2","title":"旧版手册"}]`},
		{"B", `[{"author":{"name":"小周"},"id":"4","title":"产品目录"}]`},
		{"", ""},
	} {
		t.Run("tenant"+tc.tenant, func(t *testing.T) {
			t.Parallel()
			h := api
			if tc.tenant != "" {
				h = demo(api, tc.tenant)
			}
			var pages atomic.Int32
			ctx := engine.WithQueryObserver(t.Context(), engine.QueryObserver{Page: func(engine.PageInfo) { pages.Add(1) }})
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/graphql", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Tenant", "B") // 客户端不能指定或覆盖宿主选择的租户。
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			var result struct {
				Data   map[string]json.RawMessage
				Errors []struct{ Message string }
			}
			if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil {
				t.Fatal(w.Code, w.Body.String())
			}
			if tc.tenant == "" {
				if len(result.Errors) == 0 || pages.Load() != 0 || len(result.Data) != 0 {
					t.Fatal(w.Body.String(), pages.Load())
				}
				return
			}
			// 文章列表一页，按作者键批量读取一页。
			if len(result.Errors) != 0 || string(result.Data["articles"]) != tc.want || pages.Load() != 2 {
				t.Fatal(w.Body.String(), pages.Load())
			}
		})
	}
}
