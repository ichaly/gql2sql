package gql2sql_test

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
)

func TestIDInput(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, `CREATE TABLE entries(id VARCHAR(40) PRIMARY KEY,title TEXT);
 INSERT INTO entries VALUES ('-2','negative'),('true','boolean'),('1.5','decimal'),('1','one'),('18446744073709551616','large')`)
	api := setup(t, db, sqlite.Dialect{}, &engine.Config{Refresh: time.Second, Policy: policy})
	ctx := context.WithValue(t.Context(), identity{}, "A")
	counter := &counting{Runner: db}
	const lookup = `query($v:ID!){entries(id:$v){id}}`
	const remove = `mutation($v:ID!){entries(id:$v,delete:true){id}}`
	const where = `query($v:EntriesWhere!){entries(where:$v){id}}`
	const live = `subscription($v:EntriesWhere!){entries(where:$v){id}}`
	type row = map[string]any
	for _, v := range []any{true, false, 1.5, float32(-1.25), math.Inf(1), math.NaN(), json.Number("1.5"), json.Number("true"), json.Number("1e0"), json.Number("-"), json.Number("01"), row{"id": "1"}, []any{1}} {
		vars := row{"v": v}
		for _, doc := range []string{lookup, remove, where} {
			if doc == where {
				vars["v"] = row{"id": row{"in": []any{1, v}}}
			}
			r := api.ExecuteOn(ctx, counter, doc, "", vars)
			if len(r.Errors) != 1 || r.Errors[0].Message != "invalid scalar value in $v" || r.Data != nil || counter.queries.Load()+counter.execs.Load() != 0 {
				t.Fatalf("%T %v: %s %v %v", v, v, doc, r.Data, r.Errors)
			}
		}
		// Subscription variables are snapshotted as JSON before validation.
		if _, err := json.Marshal(vars); err == nil {
			if stream, err := api.Subscribe(ctx, live, "", vars); err == nil || err.Error() != "invalid scalar value in $v" || stream != nil {
				t.Fatal(v, err)
			}
		}
	}
	for _, v := range []any{"true", "1.5", 1, uint64(1), float64(1), json.Number("-2"), json.Number("18446744073709551616")} {
		data := success(t, api.Execute(ctx, lookup, "", row{"v": v}))
		if !reflect.DeepEqual(data, row{"entries": []any{row{"id": fmt.Sprint(v)}}}) {
			t.Fatal(v, data)
		}
	}
}
