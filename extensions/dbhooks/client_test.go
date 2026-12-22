//go:build graphql_client

package dbhooks_test

import (
	"context"
	"database/sql"
	"net/http"
	"testing"

	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/tests/client"
)

func TestHooksClient(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		f := newHookFixture(t, db, d)
		admin := f.maintenance(t, d)
		client.Run(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			api := f.api
			if r.URL.Path == "/maintenance" {
				api = admin
			}
			api.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), identity{}, "client")))
		}), "dbhooks")
	})
}
