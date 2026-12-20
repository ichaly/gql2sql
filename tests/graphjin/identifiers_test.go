package graphjintest

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
)

// Resolve each physical spelling on its owning table, including aliases
// that coincide with another column. Only PostgreSQL has the archive schema.
func TestCompilerIdentifiers(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "core/internal/psql/identifier_mapping_test.go", 4, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		type row = map[string]any
		ctx := t.Context()
		exec := func(q string) {
			t.Helper()
			if _, err := db.ExecContext(ctx, q); err != nil {
				t.Fatal(q, err)
			}
		}
		quote := d.dialect.Quote
		crm, id, name := quote("CRM"), quote("Id"), quote("Name")
		exec("CREATE TABLE " + crm + "(" + id + " INTEGER PRIMARY KEY," + name + " VARCHAR(30))")
		defer exec("DROP TABLE " + crm)
		exec("CREATE TABLE da(id INTEGER PRIMARY KEY,name VARCHAR(30),crm_id INTEGER,FOREIGN KEY(crm_id) REFERENCES " + crm + "(" + id + "))")
		defer exec("DROP TABLE da")
		exec("INSERT INTO " + crm + " VALUES (7,'customer')")
		exec("INSERT INTO da VALUES (1,'record',7)")
		cfg := engine.Config{NumericScalars: true, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }, Resources: []engine.Resource{
			{Table: "da", Fields: []string{"id", "name", "crm_id"}, Writable: []string{"name"}, Operations: []string{"get", "list", "count", "stats", "create", "update", "delete"}, Relations: map[string]string{"crm": "crm_id"}},
			{Table: "CRM", PublicName: "customer", Fields: []string{"Id", "Name"}, Writable: []string{"Name"}, Operations: []string{"get", "list", "count", "stats", "create", "update", "delete"}},
		}}
		if d.name == "postgres" {
			exec(`CREATE SCHEMA "Archive"`)
			defer exec(`DROP SCHEMA "Archive" CASCADE`)
			exec(`CREATE TABLE "Archive"."DA"("ID" INTEGER PRIMARY KEY)`)
			exec(`INSERT INTO "Archive"."DA" VALUES(91)`)
			dialect, err := postgres.WithSchemas(ctx, db, "public", "Archive")
			if err != nil {
				t.Fatal(err)
			}
			d.dialect = dialect
			cfg.Resources = append(cfg.Resources, engine.Resource{Table: "DA", Name: "ArchiveDa", PublicName: "archivedDa", Fields: []string{"ID"}})
		}
		api, err := engine.New(ctx, db, d.dialect, cfg)
		if err != nil {
			t.Fatal(err)
		}
		control := compilerRows(t, db)
		if d.name == "postgres" {
			q := strings.NewReplacer(`da @schema(name: "public")`, "da", `da @schema(name: "archive")`, "archivedDa").Replace(docs[37])
			checkListResult(t, db, api, docs[37], q, nil, row{"current": control("SELECT id FROM public.da", 1, "id"), "old": control(`SELECT "ID" FROM "Archive"."DA"`, 1, "id")})
		}
		var local, remote int
		var title, owner string
		if err := db.QueryRow("SELECT d.id,d.name,c."+id+",c."+name+" FROM da d JOIN "+crm+" c ON c."+id+"=d.crm_id").Scan(&local, &title, &remote, &owner); err != nil || local != 1 || remote != 7 {
			t.Fatal(err, local, remote)
		}
		checkListResult(t, db, api, docs[50], docs[50], nil, row{"da": []row{{"id": local, "name": title, "crm": row{"id": remote, "name": owner}}}})
		for _, tc := range []struct {
			field, table, id, name string
			key                    int
			title                  string
		}{{"da", "da", "id", "name", local, title}, {"customer", crm, id, name, remote, owner}} {
			q := "{" + tc.field + strings.TrimSuffix(docs[71], "}") + " counts:" + tc.field + strings.Replace(docs[72], "count_id", "countId", 1)
			checkListResult(t, db, api, docs[71]+docs[72], q, nil, row{tc.field: []row{{"name": tc.key, "id": tc.title}}, "counts": []row{{"name": 1}}})
			for _, op := range []struct {
				args, want string
				n          int
			}{
				{`insert:{id:42,name:"new"}`, "new", 1},
				{`where:{id:{eq:42}},update:{name:"changed"}`, "changed", 1},
				{`where:{id:{eq:42}},delete:true`, "changed", 0},
			} {
				doc := fmt.Sprintf("mutation{%s(%s){id name}}", tc.field, op.args)
				r := api.Execute(ctx, doc, "", nil)
				got, err := json.Marshal(r.Data)
				want, _ := json.Marshal(row{tc.field: []row{{"id": 42, "name": op.want}}})
				if len(r.Errors) != 0 || result(got, err, want).status != "matched" {
					t.Fatal(doc, r.Errors, string(got))
				}
				var n int
				var actual sql.NullString
				if err := db.QueryRow("SELECT COUNT(*),MAX("+tc.name+") FROM "+tc.table+" WHERE "+tc.id+"=42").Scan(&n, &actual); err != nil || n != op.n || actual.Valid != (n == 1) || n == 1 && actual.String != op.want {
					t.Fatal(doc, n, actual, err)
				}
				checkListResult(t, db, api, "unchanged row", fmt.Sprintf("{%s(where:{id:{eq:%d}},orderBy:{name:asc}){id name}}", tc.field, tc.key), nil, row{tc.field: []row{{"id": tc.key, "name": tc.title}}})
			}
		}
	})
}

func TestAdventureWorksDiscovery(t *testing.T) {
	dsn := os.Getenv("GRAPHJIN_TEST_ADVENTUREWORKS")
	if dsn == "" {
		t.Skip("requires the rebuilt AdventureWorks fixture")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := t.Context()
	d, err := postgres.WithSchemas(ctx, db, "sales", "person", "production", "humanresources", "purchasing")
	if err != nil {
		t.Fatal(err)
	}
	names, err := (engine.Config{}).CatalogTables(ctx, db, d)
	if err != nil {
		t.Fatal(err)
	}
	for i, name := range names {
		names[i] = d.QuoteTable(name)
	}
	slices.Sort(names)
	want, err := catalog.ReadTables(ctx, db, `SELECT format('"%s"."%s"', table_schema, table_name)
 FROM information_schema.tables WHERE table_type='BASE TABLE'
 AND table_schema IN ('sales','person','production','humanresources','purchasing')`)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(want)
	if !slices.Equal(names, want) {
		t.Fatalf("catalog %v, want %v", names, want)
	}
	for _, table := range []string{`"sales"."salesorderheader"`, `"sales"."salesorderdetail"`, `"production"."product"`, `"humanresources"."employee"`, `"purchasing"."vendor"`, `"person"."person"`} {
		if !slices.Contains(names, table) {
			t.Fatal("missing", table)
		}
	}
}
