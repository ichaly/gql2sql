package graphjintest

import (
	"context"
	"database/sql"
	"slices"
	"strconv"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
)

// qcode checks compiler errors. Require the policy to see the physical
// dependency even when the response only contains an alias or an ID.
func checkColumnPolicy(t *testing.T, db *sql.DB, d catalog.Dialect, cases inventory) {
	fields := map[string]engine.Computed{}
	type probe struct{ doc, blocked string }
	var probes []probe
	mapped := map[int]probe{
		27:  {`{products(orderBy:{price:desc}){id}}`, "price"},
		40:  {`{products(orderBy:{name:asc}){id}}`, ""},
		66:  {`{products(distinct:[id]){id leaked:sumPrice}}`, "price"},
		86:  {`{products(distinct:[id],orderBy:{sumPrice:desc}){id}}`, "price"},
		278: {`{products(distinct:[price]){countRows}}`, "price"},
		291: {`{products(distinct:[name],orderBy:{name:asc}){name}}`, ""},
	}
	for _, s := range cases.samples {
		var p probe
		switch s.function {
		case "TestAnalyticsRoleAllowlist", "TestAnalyticsBlockedColumn":
			p.doc, _ = windowDocument(t, s, fields, "Case"+strconv.Itoa(s.line))
			switch s.line {
			case 29, 90:
				p.blocked = "owner_id"
			case 34, 39:
				p.blocked = "price"
			case 95:
				p.blocked = "created_at"
			case 57, 113:
			default:
				t.Fatal(s.location())
			}
		case "TestOrderByRoleAllowlist", "TestOrderByAggregateColumnAllowlist", "TestDistinctOnRoleAllowlist", "TestColumnArgAggregateRoleBlocked":
			p = mapped[s.line]
			if p.doc == "" {
				t.Fatal(s.location())
			}
		case "TestOrderByNestedRelationAllowlist":
			p.doc = strings.NewReplacer("order_by", "orderBy", "users:", "owner:", "full_name", "fullName").Replace(s.query)
			if s.line == 152 {
				p.blocked = "email"
			} else if s.line != 165 {
				t.Fatal(s.location())
			}
		default:
			continue
		}
		probes = append(probes, p)
	}
	if len(probes) != 15 {
		t.Fatal(probes)
	}
	ctx := t.Context()
	var denied string
	var canReadOwner bool
	cfg := engine.Config{NumericScalars: true, Resources: []engine.Resource{{
		Table: "products", Fields: []string{"id", "name", "price", "owner_id", "created_at"}, Groups: []string{"id", "name", "price"}, Sums: []string{"price"}, Computed: fields, Relations: map[string]string{"owner": "owner_id"},
	}, {Table: "users", Fields: []string{"id", "email", "full_name"}}}, Policy: func(_ context.Context, a engine.Access) (engine.Grant, error) {
		columns := []string{"owner_id", "price", "created_at"}
		if a.PublicName == "users" {
			columns = []string{"email"}
		}
		if a.PublicName == "products" && canReadOwner {
			columns = []string{"price", "created_at"}
		}
		for _, column := range columns {
			if slices.Contains(a.Fields(), column) {
				denied = column
				return engine.Grant{}, engine.ErrFieldDenied
			}
		}
		return engine.Grant{Match: map[string]any{"id": engine.IDSet{1, 2, 3}}}, nil
	}}
	api, err := engine.New(ctx, db, d, cfg)
	if err != nil {
		t.Fatal(err)
	}
	schema, err := discover(ctx, api)
	if err != nil {
		t.Fatal(err)
	}
	op := explicitSample(t, schema, cases, "TestExprRoleAllowlist")
	probes = append(probes, probe{op.query, "price"})
	// A registered query is still subject to both schema and request policy.
	for _, fn := range []string{"TestOrderByConfigVariantExemptFromAllowlist", "TestOrderByConfigVariantBlockedColumn"} {
		if !strings.Contains(cases.original(t, fn).query, "order_by: $order") {
			t.Fatal(fn)
		}
	}
	products, _ := findField(schema["Query"].Fields, "products")
	order, ok := findField(products.Args, "orderBy")
	if !ok {
		t.Fatal("missing orderBy")
	}
	cfg.Documents = []string{"query Sorted($order:" + order.Type.String() + "){products(orderBy:$order){id}}"}
	registered, err := engine.New(ctx, db, d, cfg)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "UPDATE products SET owner_id=4-id,name=CASE id WHEN 1 THEN 'zz' WHEN 2 THEN 'aa' ELSE 'mm' END WHERE id IN (1,2,3)"); err != nil {
		t.Fatal(err)
	}
	rows, err := tx.QueryContext(ctx, "SELECT id,name,ROW_NUMBER() OVER(PARTITION BY id ORDER BY name) FROM products WHERE id IN (1,2,3) ORDER BY name")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type row = map[string]any
	var ids, names, metrics []row
	for rows.Next() {
		var id, n int
		var name string
		if err := rows.Scan(&id, &name, &n); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, row{"id": id})
		names = append(names, row{"name": name})
		metrics = append(metrics, row{"metric": n})
	}
	if rows.Err() != nil || len(ids) != 3 || ids[0]["id"] != 2 {
		t.Fatal(ids, rows.Err())
	}
	related, err := tx.QueryContext(ctx, "SELECT p.id FROM products p JOIN users u ON u.id=p.owner_id WHERE p.id IN (1,2,3) ORDER BY u.full_name,p.id")
	if err != nil {
		t.Fatal(err)
	}
	defer related.Close()
	var owners []row
	for related.Next() {
		var id int
		if err := related.Scan(&id); err != nil {
			t.Fatal(err)
		}
		owners = append(owners, row{"id": id})
	}
	if related.Err() != nil || len(owners) != 3 {
		t.Fatal(owners, related.Err())
	}
	for _, p := range probes {
		// The relation fixture permits the local foreign key. The analytics
		// fixture blocks it. Check the local denial independently first.
		canReadOwner = false
		denied = ""
		if strings.Contains(p.doc, "owner:") {
			if p.blocked == "" {
				if msg := rejectDocument(t, tx, api, p.doc); msg != engine.ErrFieldDenied.Error() || denied != "owner_id" {
					t.Fatal(p.doc, msg, denied)
				}
			}
			canReadOwner = true
			denied = ""
		}
		if p.blocked != "" {
			msg := rejectDocument(t, tx, api, p.doc)
			if denied != p.blocked || msg != engine.ErrFieldDenied.Error() {
				t.Errorf("%s: denied %q, want %q: %s", p.doc, denied, p.blocked, msg)
			}
			continue
		}
		want := metrics
		if canReadOwner {
			want = owners
		} else if strings.Contains(p.doc, "distinct:") {
			want = names
		} else if strings.Contains(p.doc, "orderBy:") {
			want = ids
		}
		checkListResult(t, tx, api, p.doc, p.doc, nil, row{"products": want})
	}
	canReadOwner = false
	for _, column := range []string{"name", "price", "description", "name"} {
		vars := row{"order": []any{row{column: "asc"}}}
		if column == "name" {
			checkOperationResult(t, tx, registered, "registered order", "", "Sorted", vars, row{"products": ids})
			continue
		}
		denied = ""
		c := &queryCounter{Runner: tx}
		r := registered.ExecuteOn(ctx, c, "", "Sorted", vars)
		if c.statements != 0 || r.Data != nil || len(r.Errors) != 1 {
			t.Fatal(column, c.statements, r)
		}
		msg := r.Errors[0].Message
		if column == "price" {
			if denied != "price" || msg != engine.ErrFieldDenied.Error() {
				t.Fatal(column, msg, denied)
			}
		} else if denied != "" || !strings.Contains(msg, "description") {
			t.Fatal(column, msg, denied)
		}
	}

}
