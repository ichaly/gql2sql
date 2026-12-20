package graphjintest

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	up "github.com/dosco/graphjin/core/v3"
)

// The test host records only successfully validated development operations.
// Production constructs an immutable engine per namespace before accepting requests.
type documentFiles struct {
	fs        up.FS
	namespace string
}

func (my documentFiles) save(doc string) error {
	data := []byte(doc)
	return my.fs.Put(fmt.Sprintf("queries/%s.%x.gql", my.namespace, sha256.Sum256(data)), data)
}

func (my documentFiles) load(base *engine.Engine) (map[string]*engine.Engine, error) {
	files, err := my.fs.List("queries")
	if err != nil {
		return nil, err
	}
	groups := map[string][]string{}
	for _, file := range files {
		base, ok := strings.CutSuffix(file, ".gql")
		if !ok {
			continue
		}
		ns, _, ok := strings.Cut(base, ".")
		if !ok {
			ns = ""
		}
		doc, err := my.fs.Get("queries/" + file)
		if err != nil {
			return nil, err
		}
		groups[ns] = append(groups[ns], string(doc))
	}
	engines := make(map[string]*engine.Engine, len(groups))
	for ns, docs := range groups {
		api, err := base.WithDocuments(docs)
		if err != nil {
			return nil, err
		}
		engines[ns] = api
	}
	return engines, nil
}

func (my *candidate) registry(rc *up.RequestConfig) (*engine.Engine, error) {
	var ns string
	if rc != nil {
		ns, _ = rc.GetNamespace()
		var expected up.RequestConfig
		expected.SetNamespace(ns)
		if !reflect.DeepEqual(*rc, expected) {
			auditEvent("unmapped upstream request configuration")
			return nil, errors.New("unmapped request configuration")
		}
	}
	api := my.registries[ns]
	if api == nil {
		return nil, errors.New("unknown graphql query namespace")
	}
	return api, nil
}

func checkDocumentNamespaces(t *testing.T, db *sql.DB, d catalog.Dialect, cases inventory) {
	ctx := t.Context()
	fs := up.NewOsFS(t.TempDir())
	config := engine.Config{Resources: []engine.Resource{{Table: "products", Fields: []string{"id"}}}, NumericScalars: true, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }}
	files := documentFiles{fs: fs}
	ids := map[string]int{"web": 2, "api": 3}
	for ns, id := range ids {
		files.namespace = ns
		if err := files.save(fmt.Sprintf("query Lookup{products(id:%d){id}}", id)); err != nil {
			t.Fatal(err)
		}
	}
	dev, err := engine.New(ctx, db, d, config)
	if err != nil {
		t.Fatal(err)
	}
	registries, err := files.load(dev)
	if err != nil {
		t.Fatal(err)
	}
	client := candidate{registries: registries}
	for ns, id := range ids {
		var rc up.RequestConfig
		rc.SetNamespace(ns)
		var actual int
		if err := db.QueryRowContext(ctx, fmt.Sprintf("SELECT id FROM products WHERE id=%d", id)).Scan(&actual); err != nil {
			t.Fatal(err)
		}
		r, err := client.GraphQLByName(ctx, "Lookup", nil, &rc)
		if err != nil {
			t.Fatal(err)
		}
		want := []byte(fmt.Sprintf(`{"products":[{"id":%d}]}`, actual))
		if v := result(r.Data, nil, want); v.status != "matched" {
			t.Fatal(ns, v, string(r.Data))
		}
	}
	if _, err := client.GraphQLByName(ctx, "Lookup", nil, nil); err == nil {
		t.Fatal("unbound namespace")
	}
	t.Run("TestDisableProdSecurity", func(t *testing.T) {
		locked, err := dev.WithDocuments([]string{"query Registered{products(id:1){id}}"})
		if err != nil {
			t.Fatal(err)
		}
		ids := []int{2, 2, 3}
		for _, op := range cases.samples {
			if op.function != "TestDisableProdSecurity" {
				continue
			}
			if len(ids) == 0 {
				t.Fatal("unexpected production document")
			}
			counter := &queryCounter{Runner: db}
			r := locked.ExecuteOn(ctx, counter, op.query, "", nil)
			if len(r.Errors) != 1 || r.Errors[0].Message != "unregistered document" || r.Data != nil || counter.statements != 0 {
				t.Fatal(r, counter.statements)
			}
			checkListResult(t, db, dev, op.function, op.query, nil, map[string]any{"products": []map[string]int{{"id": ids[0]}}})
			ids = ids[1:]
		}
		if len(ids) != 0 {
			t.Fatal("missing production documents", ids)
		}
	})
	const fn = "TestAllowList"
	var docs []string
	for _, op := range cases.samples {
		if op.function == fn {
			docs = append(docs, op.query)
		}
	}
	if len(docs) != 3 {
		t.Fatal(fn, docs)
	}

	prod, err := dev.WithDocuments([]string{docs[0]})
	if err != nil {
		t.Fatal(err)
	}
	var id int
	if err := db.QueryRowContext(ctx, "SELECT id FROM products WHERE id=2").Scan(&id); err != nil || id != 2 {
		t.Fatal(err, id)
	}
	want := map[string]any{"products": []map[string]int{{"id": id}}}
	checkListResult(t, db, dev, fn, docs[0], nil, want)
	checkListResult(t, db, prod, fn, docs[0], nil, want)
	counter := &queryCounter{Runner: db}
	for _, q := range docs[1:] {
		r := prod.ExecuteOn(ctx, counter, q, "", nil)
		if len(r.Errors) != 1 || r.Errors[0].Message != "unregistered document" || r.Data != nil || counter.statements != 0 {
			t.Fatal(r, counter.statements)
		}
	}
	r := prod.ExecuteOn(ctx, counter, "", "getProducts", nil)
	got, err := json.Marshal(r.Data)
	expected, _ := json.Marshal(want)
	if v := result(got, err, expected); v.status != "matched" || len(r.Errors) != 0 || counter.statements != 1 {
		t.Fatal(r, v, counter.statements)
	}
	cases.verified(t, fn)
}

func documentConfig(t *testing.T, db *sql.DB, tables map[string]int) engine.Config {
	t.Helper()
	cfg := engine.Config{NumericScalars: true, StripTablePrefixes: []string{"registered_"}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }}
	for table, id := range tables {
		table = "registered_" + table
		if _, err := db.Exec("CREATE TABLE " + table + "(id INTEGER PRIMARY KEY)"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if _, err := db.Exec("DROP TABLE " + table); err != nil {
				t.Error(err)
			}
		})
		if _, err := db.Exec(fmt.Sprintf("INSERT INTO %s VALUES(%d)", table, id)); err != nil {
			t.Fatal(err)
		}
		cfg.Resources = append(cfg.Resources, engine.Resource{Table: table, Fields: []string{"id"}})
	}
	return cfg
}

// The host publishes a new immutable registry for each revision. Exercise
// replacement by name without sharing fragments or variable types across versions.
func TestCompilerDocumentVersions(t *testing.T) {
	const dir = "core/internal/allow/"
	cases := checkedInventory(t)
	vars := compilerDocuments(t, cases, dir+"variables_test.go", 2)
	compilerDatabases(t, cases, dir+"allow_test.go", 7, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		ctx := t.Context()
		cfg := documentConfig(t, db, map[string]int{"products": 4, "users": 9})
		if docs[70] != docs[115] || docs[70] != vars[16] || vars[16] != vars[58] {
			t.Fatal(docs, vars)
		}
		rows := compilerRows(t, db)
		products := map[string]any{"products": rows("SELECT id FROM registered_products", 1, "id")}
		users := map[string]any{"users": rows("SELECT id FROM registered_users", 1, "id")}
		fragment := strings.Replace(docs[72], "on users", "on Users", 1)
		shop := strings.Replace(docs[71], "{ id }", "{ ...UserFields }", 1) + "\n" + fragment
		typed := strings.Replace(vars[16], "getProducts { products", "getProducts($id: ID!) { products(id: $id)", 1)
		base, err := engine.New(ctx, db, d.dialect, cfg)
		if err != nil {
			t.Fatal(err)
		}
		load := func(root string) *engine.Engine {
			t.Helper()
			files := documentFiles{fs: up.NewOsFS(t.TempDir())}
			for ns, doc := range map[string]string{"": root, "shop": shop} {
				files.namespace = ns
				if err := files.save(doc); err != nil {
					t.Fatal(err)
				}
			}
			names, err := files.fs.List("queries")
			if err != nil || len(names) != 2 || !strings.HasSuffix(names[0], ".gql") || !strings.HasSuffix(names[1], ".gql") {
				t.Fatal(names, err)
			}
			api, err := files.load(base)
			if err != nil {
				t.Fatal(err)
			}
			checkOperationResult(t, db, api["shop"], "shop", "", "user_fields", nil, users)
			return api[""]
		}
		check := func(api *engine.Engine, input, want map[string]any) {
			t.Helper()
			checkOperationResult(t, db, api, "root", "", "getProducts", input, want)
		}
		// Imports are comments. A separate fragment cannot satisfy a spread
		// in a registered operation, even if the host has it in storage.
		if docs[97] != docs[70] {
			t.Fatal(docs[97])
		}
		external := strings.Replace(docs[99], "on users", "on Users", 1)
		files := documentFiles{fs: up.NewOsFS(t.TempDir())}
		if err := files.fs.Put("secret.gql", []byte(external)); err != nil {
			t.Fatal(err)
		}
		partial := `#import "../secret"` + "\n" + strings.Replace(docs[71], "{ id }", "{ ...Secret }", 1)
		if err := files.save(partial); err != nil {
			t.Fatal(err)
		}
		if view, err := files.load(base); view != nil || err == nil || !strings.Contains(err.Error(), "Secret") {
			t.Fatal(view, err)
		}
		inline, err := base.WithDocuments([]string{partial + "\n" + external})
		if err != nil {
			t.Fatal(err)
		}
		checkOperationResult(t, db, inline, "inline", "", "user_fields", nil, users)
		first := load(docs[70])
		check(first, nil, products)
		withID := load(typed)
		check(withID, map[string]any{"id": 4}, products)
		missing := rows("SELECT id FROM registered_products WHERE id=5", 0, "id")
		check(withID, map[string]any{"id": 5}, map[string]any{"products": missing})
		check(load(vars[58]), nil, products)
		next := load(docs[130])
		check(next, nil, users)
		check(first, nil, products)
		for _, q := range []string{docs[115], shop, typed} {
			count := &queryCounter{Runner: db}
			r := next.ExecuteOn(ctx, count, q, "", nil)
			if len(r.Errors) != 1 || r.Errors[0].Message != "unregistered document" || r.Data != nil || count.statements != 0 {
				t.Fatal(q, r, count.statements)
			}
		}
	})
}

// Resolve the upstream import at publication. The engine accepts only a
// self-contained GraphQL document, with the same byte budget for every revision.
func TestCompilerLongFragment(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "core/internal/allow/long_lines_test.go", 2, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		_, query, ok := strings.Cut(docs[44], "\n")
		if !ok || docs[53] != "\n"+query+"\n" {
			t.Fatal(docs)
		}
		const prefix = "fragment ProductFields on Products { "
		ctx := t.Context()
		cfg := documentConfig(t, db, map[string]int{"products": 37})
		base, err := engine.New(ctx, db, d.dialect, cfg)
		if err != nil {
			t.Fatal(err)
		}
		var previous *engine.Engine
		for _, alias := range []string{"old", "new"} {
			suffix := alias + ": id }" + docs[53]
			doc := prefix + strings.Repeat(" ", 32768-len(prefix)-len(suffix)) + suffix
			files := documentFiles{fs: up.NewOsFS(t.TempDir())}
			if err := files.save(doc); err != nil {
				t.Fatal(err)
			}
			apis, err := files.load(base)
			if err != nil {
				t.Fatal(err)
			}
			want := map[string]any{"products": compilerRows(t, db)("SELECT id FROM registered_products", 1, alias)}
			checkOperationResult(t, db, apis[""], alias, "", "getProducts", nil, want)
			checkListResult(t, db, apis[""], alias, doc, nil, want)
			if previous != nil {
				checkOperationResult(t, db, previous, "old", "", "getProducts", nil, map[string]any{"products": compilerRows(t, db)("SELECT id FROM registered_products", 1, "old")})
			}
			previous = apis[""]
		}
		suffix := "id }" + docs[53]
		for _, n := range []int{32769, 70 * 1024} {
			cfg.Documents = []string{prefix + strings.Repeat(" ", n-len(prefix)-len(suffix)) + suffix}
			if api, err := engine.New(ctx, db, d.dialect, cfg); api != nil || err == nil || err.Error() != "invalid registered document: document too large" {
				t.Fatal(n, err)
			}
		}
	})
}

// Host namespaces bind whole, typed documents. A fragment change or even a
// whitespace-only change must produce a new digest of the registered source.
func TestCompilerDocumentCatalog(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "core/internal/catalog/build_test.go", 7, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		cfg := documentConfig(t, db, map[string]int{"users": 9})
		for _, stmt := range []string{"ALTER TABLE registered_users ADD COLUMN email VARCHAR(80)", "UPDATE registered_users SET email='shop@example.invalid' WHERE id=9"} {
			if _, err := db.Exec(stmt); err != nil {
				t.Fatal(err)
			}
		}
		cfg.Resources[0].Fields = []string{"id", "email"}
		var id int
		var email string
		if err := db.QueryRow("SELECT id,email FROM registered_users WHERE id=9").Scan(&id, &email); err != nil || id != 9 || email != "shop@example.invalid" {
			t.Fatal(id, email, err)
		}
		if docs[343] != docs[383] {
			t.Fatal(docs[343], docs[383])
		}
		query := strings.NewReplacer("query {", "query UsersById($id: ID!) {", "{ id email }", "{ ...UserFields }").Replace(docs[683])
		totals := strings.Replace(docs[701], "count_id", "countId", 1)
		var count int
		if err := db.QueryRow("SELECT count(id) FROM registered_users").Scan(&count); err != nil || count != 1 {
			t.Fatal(count, err)
		}
		digest := func(doc string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(doc))) }
		if digest(totals) == digest(strings.TrimSpace(totals)) {
			t.Fatal("missing whitespace fixture")
		}
		previous := ""
		for _, line := range []int{378, 383} {
			doc := query + "\n" + strings.Replace(docs[line], "on users", "on Users", 1)
			cfg.Documents = []string{doc, totals, doc}
			api, err := engine.New(t.Context(), db, d.dialect, cfg)
			if err != nil {
				t.Fatal(err)
			}
			loaded, err := api.RegisteredDocuments()
			want := []engine.RegisteredDocument{
				{SourceHash: digest(totals), Operations: []engine.RegisteredOperation{{Operation: "query"}}},
				{SourceHash: digest(doc), Operations: []engine.RegisteredOperation{{Name: "UsersById", Operation: "query", Variables: []string{"$id: ID!"}}}, Fragments: []engine.RegisteredFragment{{Name: "UserFields", TypeCondition: "Users"}}},
			}
			if err != nil || !reflect.DeepEqual(loaded, want) || loaded[1].SourceHash == previous {
				t.Fatal(line, loaded, want, err)
			}
			previous = loaded[1].SourceHash
			type row = map[string]any
			record := row{"id": id}
			if line == 383 {
				record["email"] = email
			}
			checkOperationResult(t, db, api, doc, "", "UsersById", row{"id": id}, row{"users": []row{record}})
			checkOperationResult(t, db, api, doc, "", "UsersById", row{"id": 10}, row{"users": []row{}})
			checkListResult(t, db, api, totals, totals, nil, row{"users": []row{{"countId": count}}})
		}
	})
}

// TestUserArtifactSavedQueryOverridesGlobalOnlyForOwner. The host picks the
// registered instance after identifying the caller. No request selects a scope.
func TestServiceSavedQueryOwner(t *testing.T) {
	cases := checkedInventory(t)
	runner := compilerDocuments(t, cases, "agent/eval/runner_test.go", 19)
	compilerDatabases(t, cases, "serv/artifact_overlay_test.go", 35, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		cfg := documentConfig(t, db, map[string]int{"users": 1})
		for _, stmt := range []string{"ALTER TABLE registered_users ADD COLUMN name VARCHAR(20)", "UPDATE registered_users SET name='Alice' WHERE id=1", "INSERT INTO registered_users VALUES(2,'Bob')"} {
			if _, err := db.Exec(stmt); err != nil {
				t.Fatal(err)
			}
		}
		cfg.Resources[0].Fields = []string{"id", "name"}
		cfg.DefaultLimit = 2
		t.Run("read_only", func(t *testing.T) {
			readonly := cfg
			readonly.ReadOnly = true
			api, err := engine.New(t.Context(), db, d.dialect, readonly)
			if err != nil {
				t.Fatal(err)
			}
			defer api.Retire()
			const blocked = "mutation blocked on read-only data source"
			for _, doc := range []string{runner[733], docs[201], docs[221], docs[267]} {
				if msg := rejectDocument(t, db, api, doc); msg != blocked {
					t.Fatal(doc, msg)
				}
			}
			if saved, err := api.WithDocuments([]string{docs[201]}); saved != nil || err == nil || !strings.Contains(err.Error(), blocked) {
				t.Fatal("registered mutation", err)
			}
			checkListResult(t, db, api, "unchanged", "{users(orderBy:{id:asc}){id name}}", nil, map[string]any{"users": []map[string]any{{"id": 1, "name": "Alice"}, {"id": 2, "name": "Bob"}}})
		})
		base, err := engine.New(t.Context(), db, d.dialect, cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Run("held_saved_write", func(t *testing.T) {
			write := cfg
			write.Resources = []engine.Resource{cfg.Resources[0]}
			write.Resources[0].Operations = []string{"get", "list", "count", "stats", "create", "update", "delete"}
			api, err := engine.New(t.Context(), db, d.dialect, write)
			if err != nil {
				t.Fatal(err)
			}
			defer api.Retire()
			doc := strings.Replace(docs[244], "delete: true", "id: 1, delete: true", 1)
			saved, err := api.WithDocuments([]string{doc})
			if err != nil {
				t.Fatal(err)
			}
			counter := &queryCounter{Runner: db}
			const op = "held_workflow_write"
			r := saved.ExecuteOn(engine.WithWritesHeld(t.Context()), counter, "", op, nil)
			if len(r.Errors) != 1 || r.Errors[0].Message != "mutation requires approval" || r.Data != nil || counter.statements != 0 {
				t.Fatal(r.Errors, r.Data, counter.statements)
			}
			tx, err := db.BeginTx(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			r = saved.ExecuteOn(t.Context(), tx, "", op, nil)
			if got, _ := json.Marshal(r.Data); len(r.Errors) != 0 || string(got) != `{"users":[{"id":1}]}` {
				t.Fatal(r.Errors, string(got))
			}
			var count, id int
			if err := tx.QueryRow("SELECT COUNT(*),MIN(id) FROM registered_users").Scan(&count, &id); err != nil || count != 1 || id != 2 {
				t.Fatal(count, id, err)
			}
		})
		global, err := base.WithDocuments([]string{docs[173], docs[328]})
		if err != nil {
			t.Fatal(err)
		}
		// Registries contain complete standard documents. Import comments
		// cannot supply definitions or cause a filesystem lookup.
		if api, err := base.WithDocuments([]string{docs[279]}); err == nil || api != nil || !strings.Contains(err.Error(), "UserFields") {
			t.Fatal(err)
		}
		_, query, ok := strings.Cut(docs[279], "\n")
		if !ok || docs[276] != docs[334] {
			t.Fatal("unexpected fragment source")
		}
		card := query + "\n" + strings.Replace(docs[276], "on users", "on Users", 1)
		owner, err := base.WithDocuments([]string{docs[176], docs[328], docs[331], card})
		if err != nil {
			t.Fatal(err)
		}
		rows := compilerRows(t, db)
		alice := map[string]any{"users": rows("SELECT id,name FROM registered_users WHERE id=1", 1, "id", "name")}
		bob := map[string]any{"users": rows("SELECT id,name FROM registered_users WHERE id=2", 1, "id", "name")}
		for _, tc := range []struct {
			api   *engine.Engine
			other string
			want  map[string]any
		}{{owner, docs[173], bob}, {global, docs[176], alice}} {
			if msg := rejectDocument(t, db, tc.api, tc.other); msg != "unregistered document" {
				t.Fatal(msg)
			}
			for range 2 {
				checkOperationResult(t, db, tc.api, "saved query", "", "user_lookup", nil, tc.want)
			}
		}
		checkOperationResult(t, db, owner, "fragment", "", "user_card", nil, bob)
		checkOperationResult(t, db, owner, "private", "", "user_query", nil, map[string]any{"users": rows("SELECT id,name FROM registered_users ORDER BY id", 2, "id", "name")})
		public := map[string]any{"users": rows("SELECT id FROM registered_users ORDER BY id", 2, "id")}
		for _, api := range []*engine.Engine{owner, global} {
			checkOperationResult(t, db, api, "public", "", "global_query", nil, public)
			if msg := rejectDocument(t, db, api, docs[292]); msg != "unregistered document" {
				t.Fatal(msg)
			}
			entries, err := api.RegisteredDocuments()
			if err != nil {
				t.Fatal(err)
			}
			names := map[string]bool{}
			for _, entry := range entries {
				for _, op := range entry.Operations {
					names[op.Name] = true
				}
				for _, fragment := range entry.Fragments {
					names[fragment.Name] = true
				}
			}
			want := map[string]bool{"user_lookup": true, "global_query": true}
			if api == owner {
				want["user_query"], want["user_card"], want["UserFields"] = true, true, true
			}
			if !reflect.DeepEqual(names, want) {
				t.Fatal(names, want)
			}
		}
		for _, doc := range []string{card, docs[331]} {
			if msg := rejectDocument(t, db, global, doc); msg != "unregistered document" {
				t.Fatal(msg)
			}
		}

		// TestArtifactProjectionLoadsPastGraphQLDefaultLimit: a data page
		// bound must not truncate the registered operation catalog.
		if _, err := db.Exec("INSERT INTO registered_users VALUES(3,'Carol')"); err != nil {
			t.Fatal(err)
		}
		batch := make([]string, 5)
		expected := map[string]string{}
		for i := range batch {
			name := fmt.Sprintf("paged_projection_%02d", i)
			batch[i] = fmt.Sprintf(docs[475], name)
			expected[name] = fmt.Sprintf("%x", sha256.Sum256([]byte(batch[i])))
		}
		paged, err := base.WithDocuments(batch)
		if err != nil {
			t.Fatal(err)
		}
		catalog, err := paged.RegisteredDocuments()
		if err != nil || len(catalog) != len(batch) {
			t.Fatal(err, catalog)
		}
		page := map[string]any{"users": rows("SELECT id FROM registered_users ORDER BY id LIMIT 2", 2, "id")}
		for _, entry := range catalog {
			if len(entry.Operations) != 1 {
				t.Fatal(entry)
			}
			name := entry.Operations[0].Name
			if hash, ok := expected[name]; !ok || entry.SourceHash != hash {
				t.Fatal(entry)
			}
			delete(expected, name)
			checkOperationResult(t, db, paged, "catalog page", "", name, nil, page)
		}

	})
}

// Use complete documents instead of loading fragments on demand. The budget
// counts both definitions even when they are in one source.
func TestServiceDocumentLimit(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "serv/artifact_overlay_test.go", 35, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		cfg := documentConfig(t, db, map[string]int{"users": 1})
		for _, stmt := range []string{"ALTER TABLE registered_users ADD COLUMN name VARCHAR(20)", "UPDATE registered_users SET name='Alice' WHERE id=1"} {
			if _, err := db.Exec(stmt); err != nil {
				t.Fatal(err)
			}
		}
		cfg.Resources[0].Fields = []string{"id", "name"}
		cfg.MaxRegisteredDefinitions = 2
		base, err := engine.New(t.Context(), db, d.dialect, cfg)
		if err != nil {
			t.Fatal(err)
		}
		fragment := strings.Replace(docs[131], "on users", "on Users", 1)
		build := func(line int) *engine.Engine {
			t.Helper()
			doc := strings.Replace(docs[line], "users { id", "users { ...user_fields", 1) + "\n" + fragment
			api, err := base.WithDocuments([]string{doc, doc})
			if err != nil {
				t.Fatal(err)
			}
			for _, extra := range []string{docs[148], docs[739]} {
				over, err := base.WithDocuments([]string{doc, extra})
				if limit, ok := errors.AsType[*engine.DocumentLimitError](err); over != nil || !ok || limit.Limit != 2 {
					t.Fatal(over, err)
				}
				if msg := rejectDocument(t, db, api, extra); msg != "unregistered document" {
					t.Fatal(msg)
				}
			}
			return api
		}
		old, updated := build(128), build(141)
		rows := compilerRows(t, db)
		ids := map[string]any{"users": rows("SELECT id FROM registered_users", 1, "id")}
		full := map[string]any{"users": rows("SELECT id,name FROM registered_users", 1, "id", "name")}
		checkOperationResult(t, db, updated, "new", "", "query_one", nil, full)
		checkOperationResult(t, db, old, "old", "", "query_one", nil, ids)
		other, err := base.WithDocuments([]string{docs[739], docs[753]})
		if err != nil {
			t.Fatal(err)
		}
		checkOperationResult(t, db, other, "other", "", "global_query", nil, ids)
		checkOperationResult(t, db, other, "other", "", "user_query", nil, full)
		if msg := rejectDocument(t, db, updated, docs[753]); msg != "unregistered document" {
			t.Fatal(msg)
		}
	})
}

// A registered name selects a version only when the client omits the text.
// Submitting a different selection under that name must fail before SQL.
func TestServicePublishedSelection(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "serv/api_service_test.go", 5, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		type row = map[string]any
		cfg := exampleConfig("published_")
		addAgentTables(t, db, &cfg,
			agentFixture{"orders", "id INTEGER PRIMARY KEY,tenant VARCHAR(2),total INTEGER,user_id INTEGER", "(1,'A',30,7),(2,'B',50,8),(3,'A',10,7)", "id total user_id"},
			agentFixture{"notes", "id INTEGER PRIMARY KEY,tenant VARCHAR(2),body VARCHAR(12)", "(1,'A','hello'),(2,'B','hidden')", "id body"})
		api := exampleEngine(t, db, d, cfg)
		defer api.Retire()
		schema, err := discover(t.Context(), api)
		if err != nil {
			t.Fatal(err)
		}
		published := map[int]string{}
		for _, line := range []int{127, 131, 148, 160, 164} {
			q, err := schema.explicit(docs[line], nil)
			if err != nil {
				t.Fatal(line, err)
			}
			published[line] = q
		}
		orders := func(fields string) row {
			return row{"orders": exampleRows(t, db, fields, "published_orders r WHERE tenant='A' ORDER BY id", 2)}
		}
		notes := row{"notes": exampleRows(t, db, "id body", "published_notes r WHERE tenant='A'", 1)}
		old, current := orders("id total"), orders("id")
		checkListResult(t, db, api, "development", published[160], nil, orders("id total user_id"))
		for _, version := range []struct {
			line, other int
			want        row
		}{{127, 148, old}, {148, 127, current}} {
			saved, err := api.WithDocuments([]string{published[version.line], published[131]})
			if err != nil {
				t.Fatal(err)
			}

			for _, line := range []int{version.other, 160, 164} {
				if msg := rejectDocument(t, db, saved, published[line]); msg != "unregistered document" {
					t.Fatal(line, msg)
				}
			}
			checkOperationResult(t, db, saved, "published", "", "myOrders", nil, version.want)
			checkOperationResult(t, db, saved, "published", "", "myNotes", nil, notes)
			checkDenied(t, saved, context.WithValue(t.Context(), exampleDenied{}, "orders"), db, published[version.line], nil, 0)
		}
	})
}
