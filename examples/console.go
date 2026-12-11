package main

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/admin"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
)

type identity struct{}

func serveConsole(db *sql.DB) error {
	opts := admin.Options{
		Module: "catalog",
		Base: engine.Config{Policy: func(context.Context, engine.Access) (engine.Grant, error) {
			return engine.Grant{Tenant: "A"}, nil
		}},
		Identify: func(ctx context.Context) (string, error) {
			if ctx.Value(identity{}) == "editor" {
				return "editor", nil
			}
			return "", errors.New("unauthorized")
		},
	}
	w, err := admin.OpenWorkspace(context.Background(), db, sqlite.Dialect{}, opts)
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	for _, base := range []string{"/", "/tools/gql/"} {
		mux.HandleFunc(base+"graphql", func(out http.ResponseWriter, r *http.Request) {
			w.ServeHTTP(out, r.WithContext(context.WithValue(r.Context(), identity{}, r.Header.Get("X-Test-Actor"))))
		})
	}
	return serve(mux)
}
