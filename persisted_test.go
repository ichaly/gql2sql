package gql2sql_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
)

func persistedBody(query, hash string, version, id int) string {
	return fmt.Sprintf(`{"query":%q,"extensions":{"persistedQuery":{"version":%d,"sha256Hash":%q}},"variables":{"id":%d}}`, query, version, hash, id)
}

func TestPersistedQuery(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE products(id integer primary key,tenant text,name text)")
	exec(t, db, "INSERT INTO products VALUES(1,'A','tea'),(2,'B','water')")
	const doc = "query Product($id:ID!){products(id:$id){name}}"
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(doc)))
	c := configured()
	c.Documents = []string{doc}
	calls := 0
	c.Authenticate = func(ctx context.Context, _ engine.Runner) (context.Context, error) { calls++; return ctx, nil }
	e := setup(t, db, sqlite.Dialect{}, c)
	check := func(api *engine.Engine, tenant, body, want string) {
		t.Helper()
		req := httptest.NewRequestWithContext(context.WithValue(t.Context(), identity{}, tenant), "POST", "/", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		api.ServeHTTP(w, req)
		if w.Code != 200 || !json.Valid(w.Body.Bytes()) || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("want %s: %s", want, w.Body.String())
		}
	}
	const miss = `"code":"PERSISTED_QUERY_NOT_FOUND"`
	hit := persistedBody("", hash, 1, 1)
	check(e, "A", hit, miss)
	check(e, "A", persistedBody(doc, hash, 2, 1), "invalid persisted query")
	check(e, "A", persistedBody(doc, strings.Repeat("x", 64), 1, 1), "invalid persisted query hash")
	check(e, "A", persistedBody(doc+" ", hash, 1, 1), "hash mismatch")
	other := fmt.Sprintf("%x", sha256.Sum256([]byte(doc+" ")))
	check(e, "A", persistedBody(doc+" ", other, 1, 1), "unregistered document")
	check(e, "A", persistedBody("", other, 1, 1), miss)
	if calls != 0 {
		t.Fatal("rejected document reached authentication")
	}
	full := persistedBody(doc, hash, 1, 1)
	check(e, "", full, "access denied")
	check(e, "A", hit, miss)
	check(e, "A", full, `"products":[{"name":"tea"}]`)
	check(e, "B", hit, `"products":[]`)
	check(e, "B", persistedBody("", hash, 1, 2), `"products":[{"name":"water"}]`)
	check(e, "", hit, "access denied")
	check(setup(t, db, sqlite.Dialect{}, c), "A", hit, miss)
	child, err := e.WithDocuments([]string{doc})
	if err != nil {
		t.Fatal(err)
	}
	check(child, "A", hit, miss)
	for _, docs := range [][]string{nil, {doc, doc + " "}} {
		if invalid, err := child.WithDocuments(docs); err == nil || invalid != nil {
			t.Fatal("expanded document set", docs)
		}
	}
	// The digest and registration still identify the submitted document,
	// even when the prepared string value equals its literal counterpart.
	const escaped = `query Match($id:ID!){products(where:{id:{eq:$id},name:{eq:"tea\uD83D\uDE00"}}){name}}`
	literal := strings.Replace(escaped, `\uD83D\uDE00`, "😀", 1)
	c.Documents = []string{escaped}
	api := setup(t, db, sqlite.Dialect{}, c)
	exec(t, db, "UPDATE products SET name='tea😀' WHERE id=1")
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(escaped)))
	alt := fmt.Sprintf("%x", sha256.Sum256([]byte(literal)))
	check(api, "A", persistedBody(escaped, key, 1, 1), `"products":[{"name":"tea😀"}]`)
	check(api, "A", persistedBody("", key, 1, 1), `"products":[{"name":"tea😀"}]`)
	check(api, "A", persistedBody(literal, key, 1, 1), "hash mismatch")
	check(api, "A", persistedBody(literal, alt, 1, 1), "unregistered document")
	check(api, "A", persistedBody("", alt, 1, 1), miss)
	if calls != 7 {
		t.Fatal("expected authentication for every execution", calls)
	}
}
