package graphjintest

import (
	"context"
	"database/sql"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
)

type documentTrace struct {
	*sql.Tx
	queries []string
	args    [][]any
}

func (my *documentTrace) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	my.queries = append(my.queries, q)
	my.args = append(my.args, args)
	return my.Tx.QueryContext(ctx, q, args...)
}

// Compare both the compiled statement and bindings. Equal empty results do
// not establish that an escaped character survived parsing.
func checkDocuments(t *testing.T, f fixture, d catalog.Dialect, cases inventory) {
	ctx := t.Context()
	tx, err := f.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	t.Run("embedded_strings", func(t *testing.T) {
		// GraphJin graph/lex_test.go and Test_lex_JSON. The embedded operation
		// exceeds the upstream name limit, so compare the full description.
		lex := compilerDocuments(t, cases, "core/internal/graph/lex_test.go", 9)
		for _, source := range []string{
			lex[60], lex[64], lex[68], lex[72], lex[76], lex[103],
			cases.documentAt(t, "core/internal/graph/parse_test.go", 52, 28),
			`"{\"field1\":\"value1\", \"field2\":\"value2\"}"`,
		} {
			start, end := strings.IndexByte(source, '"'), strings.LastIndexByte(source, '"')
			if start < 0 || end <= start {
				t.Fatal(source)
			}
			raw := source[start : end+1]
			var value string
			if err := json.Unmarshal([]byte(raw), &value); err != nil {
				t.Fatal(err)
			}
			if source == lex[60] && value != lex[61] {
				t.Fatal(value, lex[61])
			}
			if _, err := tx.ExecContext(ctx, "UPDATE products SET description="+d.Bind(1)+" WHERE id=1", value); err != nil {
				t.Fatal(err)
			}
			var actual string
			if err := tx.QueryRowContext(ctx, "SELECT description FROM products WHERE id=1").Scan(&actual); err != nil || actual != value {
				t.Fatal(err, actual, value)
			}
			doc := `{products(where:{id:{eq:1},description:{eq:` + raw + `}}){id description}}`
			checkListResult(t, tx, f.api, raw, doc, nil, map[string]any{"products": []any{map[string]any{"id": 1, "description": actual}}})
		}
		rejectDocument(t, tx, f.api, `{products(where:{description:{eq:"keep\q"}}){id}}`)
		for _, line := range []int{144, 150} {
			if msg := rejectDocument(t, tx, f.api, lex[line]); !strings.Contains(msg, "Syntax Error") {
				t.Fatal(line, msg)
			}
		}
	})
	t.Run("strings", func(t *testing.T) {
		for _, raw := range []string{`"C:\\"`, `"\\"`, `"\uD83D\uDE00"`, `"\uD834\uDD1E"`, `"a\uFEFFb"`, `"\\uD83D\\uDE00"`} {
			t.Run(raw, func(t *testing.T) {
				// The upstream products table requires names longer than one character.
				valueWithPrefix := `"X` + raw[1:]
				var name string
				if err := json.Unmarshal([]byte(valueWithPrefix), &name); err != nil {
					t.Fatal(err)
				}
				if _, err := tx.ExecContext(ctx, "UPDATE products SET name="+d.Bind(1)+" WHERE id=1", name); err != nil {
					t.Fatal(err)
				}
				var id int
				if err := tx.QueryRowContext(ctx, "SELECT id FROM products WHERE id=1 AND name="+d.Bind(1), name).Scan(&id); err != nil {
					t.Fatal(err)
				}
				literal, _ := json.Marshal(name)
				trace := &documentTrace{Tx: tx}
				for _, value := range []string{string(literal), valueWithPrefix} {
					doc := `{products(where:{name:{eq:` + value + `}}){id name}}`
					checkListResult(t, trace, f.api, doc, doc, nil, map[string]any{"products": []any{map[string]any{"id": id, "name": name}}})
				}
				if trace.queries[0] != trace.queries[1] || !reflect.DeepEqual(trace.args[0], trace.args[1]) {
					t.Fatal(trace.queries, trace.args)
				}
			})
		}
		for _, value := range []string{`"\uD83D"`, `"\uDE00"`, `"\uD834\u0041"`} {
			rejectDocument(t, tx, f.api, `{products(where:{name:{eq:`+value+`}}){id}}`)
		}
	})
	productIDs := func(t *testing.T, predicate string, args ...any) []map[string]int {
		t.Helper()
		rows, err := tx.QueryContext(ctx, "SELECT id FROM products WHERE "+predicate+" ORDER BY id", args...)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		ids := []map[string]int{}
		for rows.Next() {
			var id int
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			ids = append(ids, map[string]int{"id": id})
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return ids
	}
	t.Run("source_unicode", func(t *testing.T) {
		// A single character is too short for products.name. Use description
		// without changing the source literal, including an embedded BOM.
		const bom = "a\ufeffb"
		for id, value := range []string{bom, "😀", `C:\`} {
			if _, err := tx.ExecContext(ctx, "UPDATE products SET description="+d.Bind(1)+" WHERE id="+d.Bind(2), value, id+1); err != nil {
				t.Fatal(err)
			}
		}
		trace := &documentTrace{Tx: tx}
		count := 0
		for _, s := range cases.samples {
			var value string
			switch s.function {
			case "TestByteOrderMarkAcrossDialects":
			case "TestParseIgnoresByteOrderMark":
				if s.line == 15 {
					value = bom
				}
			case "TestStringEscapesAcrossDialects":
				value = "😀"
				if s.line == 15 {
					value = `C:\`
				}
			default:
				continue
			}
			count++
			doc := strings.NewReplacer("users", "products", "name", "description").Replace(s.query)
			plain := "{ products(id:1) { id } }"
			ids := productIDs(t, "id=1")
			if value == "" {
				doc = strings.Replace(doc, "products", "products(id:1)", 1)
			} else {
				ids = productIDs(t, "description="+d.Bind(1), value)
				if len(ids) != 1 {
					t.Fatal(s.location(), ids)
				}
				literal, _ := json.Marshal(value)
				plain = `{products(where:{description:{eq:` + string(literal) + `}}){id}}`
			}
			i := len(trace.queries)
			for _, q := range []string{doc, plain} {
				checkListResult(t, trace, f.api, s.location(), q, nil, map[string]any{"products": ids})
			}
			if trace.queries[i] != trace.queries[i+1] || !reflect.DeepEqual(trace.args[i], trace.args[i+1]) {
				t.Fatal(s.location(), trace.args[i:])
			}
		}
		if count != 7 {
			t.Fatal(count)
		}
	})
	t.Run("nested_defaults", func(t *testing.T) {
		root, _ := findField(f.schema["Query"].Fields, "products")
		where, ok := findField(root.Args, "where")
		if !ok {
			t.Fatal("missing products.where")
		}
		// TestTypedVariableDefaults uses an unused list. Bind it through the
		// introspected ID filter and exercise a complete input object as well.
		for _, doc := range []string{
			`query q($ids:[ID!]! = [1,2]){products(where:{id:{in:$ids}}){id}}`,
			`query q($filter:` + where.Type.base() + `! = {or:[{id:{in:[1,2]}},{id:{eq:3}}]}){products(where:$filter){id}}`,
		} {
			first := "id IN (1,2)"
			override := map[string]any{"ids": []any{"4", "2"}}
			if strings.Contains(doc, "$filter") {
				first = "id IN (1,2,3)"
				override = map[string]any{"filter": map[string]any{"or": []any{map[string]any{"id": map[string]any{"in": []any{"4", "2"}}}}}}
			}
			for i, vars := range []map[string]any{nil, override, nil} {
				predicate := first
				if i == 1 {
					predicate = "id IN (2,4)"
				}
				ids := productIDs(t, predicate)
				if len(ids) < 2 {
					t.Fatal(ids)
				}
				checkListResult(t, tx, f.api, doc, doc, vars, map[string]any{"products": ids})
			}
		}
		rejectDocument(t, tx, f.api, cases.original(t, "TestTypedVariableDefaults").query)
	})
	t.Run("exponents", func(t *testing.T) {
		if _, err := tx.ExecContext(ctx, "UPDATE products SET price=CASE id WHEN 1 THEN -20000 WHEN 2 THEN 0 WHEN 3 THEN 1000 ELSE 1001 END WHERE id<=4"); err != nil {
			t.Fatal(err)
		}
		for _, raw := range []string{"1e3", "1.25e-3", "-2E+4"} {
			items := productIDs(t, "id<=4 AND price>"+raw)
			if len(items) == 0 {
				t.Fatal(raw)
			}
			doc := `{products(where:{id:{lte:4},price:{gt:` + raw + `}}){id}}`
			checkListResult(t, tx, f.api, raw, doc, nil, map[string]any{"products": items})
		}
		for _, raw := range []string{"1e", "1e+", "1.25E-", "1e3x", "1.e2", "-2.E+3", "-e2", "+e2", "-.2e2", "+1e2", "01e2", "01.2e2", "1e2i"} {
			rejectDocument(t, tx, f.api, `{products(where:{price:{gt:`+raw+`}}){id}}`)
		}
	})
	t.Run("fragments", func(t *testing.T) {
		var id int
		var name string
		if err := tx.QueryRowContext(ctx, "SELECT id,name FROM products WHERE id=1").Scan(&id, &name); err != nil {
			t.Fatal(err)
		}
		trace := &documentTrace{Tx: tx}
		for _, doc := range []string{"{products(id:1){id name}}", "\ufeff{\ufeffproducts\ufeff(id:1){id name}}", "{products(id:1){id id} products(id:1){name}}"} {
			checkListResult(t, trace, f.api, doc, doc, nil, map[string]any{"products": []any{map[string]any{"id": id, "name": name}}})
		}
		invalid := 0
		for _, s := range cases.samples {
			if !strings.Contains(s.path, "/fragment_forward") {
				continue
			}
			doc := strings.ReplaceAll(strings.ReplaceAll(s.query, "on products", "on Products"), "products {", "products(id:1) {")
			switch s.function {
			case "TestFragmentDefinitionOrderAcrossDialects", "TestFragmentsCanReferenceLaterDefinitions":
				checkListResult(t, trace, f.api, s.location(), doc, nil, map[string]any{"products": []any{map[string]any{"id": id, "name": name}}})
			case "TestSharedFragmentDependenciesRemainReusable":
				checkListResult(t, tx, f.api, s.location(), doc, nil, map[string]any{"products": []map[string]int{{"id": id}}})
			case "TestFragmentReferenceCyclesAndMissingNamesFail":
				rejectDocument(t, tx, f.api, doc)
				invalid++
			}
		}
		if len(trace.queries) != 7 || invalid != 5 {
			t.Fatal(len(trace.queries), invalid)
		}
		for i, q := range trace.queries {
			if q != trace.queries[0] || !reflect.DeepEqual(trace.args[i], trace.args[0]) {
				t.Fatal(i, q, trace.queries[0], trace.args)
			}
		}
	})
	t.Run("user_fragments", func(t *testing.T) {
		// qcode's three layouts split the same projection across the operation.
		if _, err := tx.ExecContext(ctx, "UPDATE users SET created_at='2024-01-23 12:34:56', phone=NULL WHERE id=1"); err != nil {
			t.Fatal(err)
		}
		var id int
		var email, fullName string
		var phone *string
		var created time.Time
		if err := tx.QueryRowContext(ctx, "SELECT id,email,full_name,phone,created_at FROM users WHERE id=1").Scan(&id, &email, &fullName, &phone, &created); err != nil {
			t.Fatal(err)
		}
		stamp := created.Format(time.RFC3339Nano)
		want := map[string]any{"users": []any{map[string]any{"id": id, "email": email, "fullName": fullName, "phone": phone, "createdAt": stamp}}}
		trace := &documentTrace{Tx: tx}
		replace := strings.NewReplacer("on user {", "on Users {", "users {", "users(id:1) {", "created_at", "createdAt", "full_name", "fullName")
		for _, s := range cases.samples {
			switch s.function {
			case "TestFragmentsCompile1", "TestFragmentsCompile2", "TestFragmentsCompile3":
				checkListResult(t, trace, f.api, s.location(), replace.Replace(s.query), nil, want)
			}
		}
		if len(trace.queries) != 3 || trace.queries[0] != trace.queries[1] || trace.queries[1] != trace.queries[2] {
			t.Fatal(trace.queries)
		}
	})
	t.Run("duplicate_names", func(t *testing.T) {
		rel, ok := f.schema.relationField("Users", "products")
		if !ok {
			t.Fatal("missing reverse products relation")
		}
		if _, err := tx.ExecContext(ctx, "UPDATE products SET owner_id=1 WHERE id IN (1,2)"); err != nil {
			t.Fatal(err)
		}
		rows, err := tx.QueryContext(ctx, "SELECT id,name FROM products WHERE owner_id=1 ORDER BY id LIMIT 2")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var ids, both []map[string]any
		for rows.Next() {
			var id int
			var name string
			if err := rows.Scan(&id, &name); err != nil {
				t.Fatal(err)
			}
			ids = append(ids, map[string]any{"id": id})
			both = append(both, map[string]any{"id": id, "name": name})
		}
		if rows.Err() != nil || len(ids) != 2 || ids[0]["id"] != 1 || ids[1]["id"] != 2 {
			t.Fatal(rows.Err(), ids)
		}
		names := []map[string]any{{"name": both[0]["name"]}}
		checked := 0
		for _, s := range cases.samples {
			if s.function != "TestDuplicateSelectionNamesAreRefused" {
				continue
			}
			checked++
			doc := s.query
			nested := strings.Contains(doc, "users {")
			if nested {
				doc = strings.NewReplacer("users {", "users(id:1) {", "products", rel.Name).Replace(doc)
			}
			// Keep identical arguments identical and distinct arguments distinct.
			doc = strings.ReplaceAll(doc, "products {", "products(limit:2) {")
			if nested {
				doc = strings.ReplaceAll(doc, rel.Name+" {", rel.Name+"(limit:2) {")
			}
			switch s.line {
			case 16, 18:
				msg := rejectDocument(t, tx, f.api, doc)
				if !strings.Contains(msg, "differing arguments") || !strings.Contains(msg, "aliases") {
					t.Fatal(msg)
				}
			case 17, 27:
				checkListResult(t, tx, f.api, s.location(), doc, nil, map[string]any{"products": both})
			case 26:
				checkListResult(t, tx, f.api, s.location(), doc, nil, map[string]any{"a": ids, "b": names})
			case 28:
				checkListResult(t, tx, f.api, s.location(), doc, nil, map[string]any{"users": []any{map[string]any{"id": 1, "a": ids, "b": names}}})
			default:
				t.Fatal(s.location())
			}
		}
		if checked != 6 {
			t.Fatal(checked)
		}
	})
	t.Run("defaults", func(t *testing.T) {
		root, _ := findField(f.schema["Query"].Fields, "products")
		where, _ := findField(root.Args, "where")
		price, _ := findField(f.schema[where.Type.base()].InputFields, "price")
		gt, ok := findField(f.schema[price.Type.base()].InputFields, "gt")
		if !ok {
			t.Fatal("missing price condition")
		}
		if _, err := tx.ExecContext(ctx, "UPDATE products SET price=CASE id WHEN 12 THEN 100 WHEN 13 THEN 5.5 ELSE 90 END WHERE id BETWEEN 12 AND 14"); err != nil {
			t.Fatal(err)
		}
		checked := 0
		for _, s := range cases.samples {
			var doc string
			var vars []map[string]any
			var predicates []string
			switch s.function {
			case "TestTypedVariableDefaultAcrossDialects":
				doc = strings.NewReplacer("Float =", gt.Type.base()+" =", "where: {price:", "where: {id:{gte:12,lte:14},price:").Replace(s.query)
				vars = []map[string]any{nil, {"minimum": 90}, nil}
				predicates = []string{"price>5.5", "price>90", "price>5.5"}
			case "TestVariableDefaultsOwnTheirJSONAcrossDialects":
				doc = strings.NewReplacer("$first =", "$first:ID =", "$second =", "$second:"+gt.Type.base()+" =").Replace(s.query)
				vars = []map[string]any{nil, {"first": 14}, {"first": 14, "second": 89}, nil}
				predicates = []string{"id=12 AND price>99", "id=14 AND price>99", "id=14 AND price>89", "id=12 AND price>99"}
			default:
				continue
			}
			checked++
			for i, predicate := range predicates {
				ids := productIDs(t, "id BETWEEN 12 AND 14 AND "+predicate)
				checkListResult(t, tx, f.api, s.location(), doc, vars[i], map[string]any{"products": ids})
			}
		}
		if checked != 2 {
			t.Fatal(checked)
		}
	})
}

// Use real SQL keyword columns. Successful parsing alone cannot detect
// accidental SELECT true instead of a quoted identifier.
func checkKeywords(t *testing.T, db *sql.DB, d catalog.Dialect, cases inventory) {
	ctx := t.Context()
	columns := []string{"id", "on", "true", "false", "fragment"}
	ddl := "CREATE TABLE switches (id VARCHAR(8) PRIMARY KEY"
	for _, key := range columns[1:] {
		ddl += "," + d.Quote(key) + " VARCHAR(40) NOT NULL"
	}
	if _, err := db.ExecContext(ctx, ddl+")"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := db.Exec("DROP TABLE switches"); err != nil {
			t.Error(err)
		}
	})
	if _, err := db.ExecContext(ctx, "INSERT INTO switches VALUES ('1','fragment','off','yes','on')"); err != nil {
		t.Fatal(err)
	}
	api, err := engine.New(ctx, db, d, engine.Config{Resources: []engine.Resource{{Table: "switches", Fields: columns}}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var id, on, yes, no, fragment string
	if err := tx.QueryRowContext(ctx, "SELECT * FROM switches WHERE "+d.Quote("on")+"='fragment'").Scan(&id, &on, &yes, &no, &fragment); err != nil {
		t.Fatal(err)
	}
	row := map[string]string{"id": id, "on": on, "true": yes, "false": no}
	want := map[string]any{"switches": []any{row}}
	trace := &documentTrace{Tx: tx}
	op := cases.original(t, "TestKeywordColumnNamesAcrossDialects")
	checkListResult(t, trace, api, op.location(), op.query, nil, want)
	for _, key := range columns[1:4] {
		if !strings.Contains(trace.queries[0], d.Quote(key)) {
			t.Fatal(key, trace.queries)
		}
	}
	row["alias"], row["fragment"], row["ON"], row["True"] = on, fragment, on, yes
	names := compilerDocuments(t, cases, "core/internal/graph/contextual_names_test.go", 5)
	for line, source := range names {
		doc := strings.NewReplacer("on products", "on Switches", "products", "switches").Replace(source)
		switch line {
		case 6:
			// Only canonical fields are exposed. Preserve casing in response aliases.
			doc = strings.Replace(doc, "ON True", "ON:on True:true", 1)
			checkListResult(t, tx, api, doc, doc, nil, map[string]any{"switches": []map[string]string{
				{"on": on, "true": yes, "false": no, "ON": on, "True": yes, "alias": on},
			}})
		case 21:
			// Enum and boolean literals are not valid for these string columns.
			rejectDocument(t, tx, api, doc)
		case 35:
			doc = strings.NewReplacer("(where: {available: {eq: ", "{ id @include(if:", "}}) { id }", ") }").Replace(doc)
			if msg := rejectDocument(t, tx, api, doc); !strings.Contains(msg, "Boolean") {
				t.Fatal(msg)
			}
		case 43:
			if msg := rejectDocument(t, tx, api, doc); !strings.Contains(msg, "Syntax Error") {
				t.Fatal(msg)
			}
		case 46:
			checkListResult(t, tx, api, doc, doc, nil, map[string]any{"switches": []map[string]string{{"id": id}}})
		default:
			t.Fatal(line, source)
		}
	}
	// A contextual name can be an operation name or a column, but variables must have types.
	fragments := compilerDocuments(t, cases, "core/internal/graph/fragment_forward_test.go", 11)
	for _, tc := range []struct {
		line         int
		field, value string
	}{{79, "fragment", fragment}, {80, "id", id}} {
		doc := strings.Replace(fragments[tc.line], "products", "switches", 1)
		checkListResult(t, tx, api, doc, doc, nil, map[string]any{"switches": []map[string]string{{tc.field: tc.value}}})
	}
	if msg := rejectDocument(t, tx, api, fragments[81]); !strings.Contains(msg, "Syntax Error") {
		t.Fatal(msg)
	}
	argument := func(line, column int) string {
		return "{switches(where:" + cases.documentAt(t, "core/internal/graph/complete_argument_test.go", line, column) + "){id}}"
	}
	checkListResult(t, tx, api, "complete argument", argument(31, 33), nil, map[string]any{"switches": []map[string]string{{"id": id}}})
	for _, col := range []int{33, 58} {
		if msg := rejectDocument(t, tx, api, argument(6, col)); !strings.Contains(msg, "Syntax Error") {
			t.Fatal(msg)
		}
	}
	for _, doc := range []string{
		`query q($count:Int = 5){switches(limit:$count){id on true false fragment alias:on ON:on True:true}}`,
		`query q($count:Int! = 5){switches(limit:$count){id on true false fragment alias:on ON:on True:true}}`,
		`query on {switches(where:{on:{eq:"fragment"},true:{eq:"off"},false:{eq:"yes"}}){id on true false fragment alias:on ON:on True:true}}`,
		`query fragment {switches {...true ...false}} fragment true on Switches{id on true false} fragment false on Switches{fragment alias:on ON:on True:true}`,
		`query($ids:[ID!]! = ["1","2"]){switches(where:{id:{in:$ids}}){id on true false fragment alias:on ON:on True:true}}`,
	} {
		checkListResult(t, tx, api, doc, doc, nil, want)
	}
	for _, doc := range []string{
		`fragment on on Switches{id} query{switches{...on}}`,
		`{switches{id @include(if:False)}}`,
		`{switches{on.true}}`,
		`{switches{on .true}}`,
		`{switches{on. true}}`,
		`{switches{on.}}`,
		`{switches(limit:.5){on}}`,
		`{switches(limit:1 2){id}}`,
		`{switches(where:{id:{eq:"1"}} {id:{eq:"2"}}){id}}`,
		`{switches(where:{id:{eq:"1" "2"}}){id}}`,
		`{switches(where:{id:{in:["1","2"}}){id}}`,
		`{switches(where:{id:{eq:"1"}){id}}`,
		`query q($count = 5){switches(limit:$count){id}}`,
	} {
		rejectDocument(t, tx, api, doc)
	}
}

func rejectDocument(t *testing.T, tx engine.Runner, api *engine.Engine, doc string) string {
	t.Helper()
	c := &queryCounter{Runner: tx}
	r := api.ExecuteOn(t.Context(), c, doc, "", nil)
	if len(r.Errors) == 0 || r.Data != nil || c.statements != 0 {
		t.Fatalf("expected validation failure before SQL: %s %v %v %d", doc, r.Errors, r.Data, c.statements)
	}
	return r.Errors[0].Message
}

// GraphJin TestOperationQueryText stores an operation slice. Registered
// documents here must keep comments and fragment definitions byte for byte.
func checkRegisteredText(t *testing.T, db *sql.DB, d catalog.Dialect, cases inventory) {
	ctx := t.Context()
	var id string
	if err := db.QueryRowContext(ctx, "SELECT id FROM users ORDER BY id LIMIT 1").Scan(&id); err != nil {
		t.Fatal(err)
	}
	const path = "core/internal/graph/op_query_text_test.go"
	adapt := strings.NewReplacer("on users {", "on Users {", "users {", "users(limit:1) {")
	for _, tc := range []struct {
		name                string
		line, column, slice int
	}{{"getUser", 9, 13, 0}, {"q", 10, 23, 0}, {"q", 11, 22, 80}, {"", 12, 32, 82}, {"q", 13, 23, 0}} {
		doc := adapt.Replace(cases.documentAt(t, path, tc.line, tc.column))
		api, err := engine.New(ctx, db, d, engine.Config{Resources: []engine.Resource{{Table: "users", Fields: []string{"id"}}}, Documents: []string{doc}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }})
		if err != nil {
			t.Fatal(doc, err)
		}
		want := map[string]any{"users": []map[string]string{{"id": id}}}
		checkListResult(t, db, api, doc, doc, nil, want)
		if tc.name != "" {
			checkOperationResult(t, db, api, doc, "", tc.name, nil, want)
		}
		if tc.slice != 0 {
			partial := adapt.Replace(cases.documentAt(t, path, tc.line, tc.slice))
			if msg := rejectDocument(t, db, api, partial); msg != "unregistered document" {
				t.Fatal(msg)
			}
		}
		changed, comment := strings.CutPrefix(doc, "# saved\n")
		if !comment {
			changed += " "
		}
		if msg := rejectDocument(t, db, api, changed); msg != "unregistered document" {
			t.Fatal(msg)
		}
	}
}

// Only schema-declared cursor fields are tokens. Text containing upstream
// cursor markers, even invalid ones, is ordinary application data.
func TestCursorLiterals(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "core/crypt_test.go", 4, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		const bad = "__gj:enc:12345678901212345"
		if !strings.Contains(docs[43], bad) || strings.Replace(docs[18], "%s", "", 1) != docs[21] || strings.Count(docs[58], "%s") != 2 {
			t.Fatal(docs)
		}
		if _, err := db.Exec("CREATE TABLE cursor_literals(id INTEGER PRIMARY KEY,name TEXT NOT NULL)"); err != nil {
			t.Fatal(err)
		}
		defer db.Exec("DROP TABLE cursor_literals")
		for i, line := range []int{18, 21, 43, 58} {
			value := strings.ReplaceAll(docs[line], "%s", "__gj:foobar:")
			if _, err := db.Exec("INSERT INTO cursor_literals VALUES("+d.dialect.Bind(1)+","+d.dialect.Bind(2)+")", i+1, value); err != nil {
				t.Fatal(err)
			}
		}
		api, err := engine.New(t.Context(), db, d.dialect, engine.Config{NumericScalars: true, Resources: []engine.Resource{{Table: "cursor_literals", Fields: []string{"id", "name"}}}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }})
		if err != nil {
			t.Fatal(err)
		}
		type row = map[string]any
		const q = "query($pos:ID){cursorLiterals(limit:2,orderBy:{id:asc},after:$pos){id name a:cursor b:cursor}}"
		control := compilerRows(t, db)
		vars := row{}
		for _, where := range []string{"id<=2", "id>2"} {
			want := control("SELECT id,name FROM cursor_literals WHERE "+where+" ORDER BY id", 2, "id", "name")
			count := &queryCounter{Runner: db}
			r := api.ExecuteOn(t.Context(), count, q, "", vars)
			if len(r.Errors) != 0 || count.statements != 1 {
				t.Fatal(r.Errors, count.statements)
			}
			data := r.Data.(row)["cursorLiterals"].([]any)
			if len(data) != len(want) {
				t.Fatal(len(data))
			}
			for i, item := range data {
				fields := item.(row)
				token, _ := fields["a"].(string)
				if token == "" || token != fields["b"] || token == vars["pos"] {
					t.Fatal("invalid cursor projection", i)
				}
				vars["pos"] = token
				want[i]["a"], want[i]["b"] = token, token
			}
			got, err := json.Marshal(data)
			expected, _ := json.Marshal(want)
			if v := result(got, err, expected); v.status != "matched" {
				t.Fatal(v)
			}
		}
		checkListResult(t, db, api, "exhausted", q, vars, row{"cursorLiterals": []row{}})
		counter := &queryCounter{Runner: db}
		r := api.ExecuteOn(t.Context(), counter, q, "", row{"pos": bad})
		if len(r.Errors) != 1 || r.Errors[0].Message != "invalid or out-of-scope cursor" || r.Data != nil || counter.statements != 0 {
			t.Fatal(r.Errors, counter.statements)
		}
	})
}
