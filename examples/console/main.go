package main

import (
	"context"
	"errors"
	"log"
	"net/http"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/examples/internal/products"
	"gitee.com/ichaly/gql2sql/extensions/console"
)

type identity struct{}

func main() {
	db, err := products.Open()
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	opts := console.Options{
		Enabled: true,
		Module:  "catalog",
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
	w, err := console.Open(context.Background(), db, sqlite.Dialect{}, opts)
	if err != nil {
		log.Fatal(err)
	}
	mux := http.NewServeMux()
	// Loopback-only fixture. The real host supplies its authenticated identity.
	mux.HandleFunc("/", func(out http.ResponseWriter, r *http.Request) {
		w.ServeHTTP(out, r.WithContext(context.WithValue(r.Context(), identity{}, r.Header.Get("X-Test-Actor"))))
	})
	if err = serve(mux); err != nil {
		log.Fatal(err)
	}
}
