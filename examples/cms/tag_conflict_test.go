package main

import (
	"fmt"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
)

func TestTagConflict(t *testing.T) {
	db, d := storageDB(t)
	api, err := engine.New(t.Context(), db, d, config(db, d, security{}, nil))
	if err != nil {
		t.Fatal(err)
	}
	const label = "tenant tag conflict"
	const add = `mutation Tag($name:String!){tags(insert:{name:$name},onConflict:get){id name}}`
	type row = map[string]any
	for _, tc := range []struct{ owner, tenant string }{{"publisher", "A"}, {"other", "B"}} {
		ctx := session{id: tc.owner}.context(t.Context())
		var id string
		for range 2 {
			result := api.Execute(ctx, add, "", row{"name": label})
			if len(result.Errors) != 0 {
				t.Fatal(tc, result.Errors)
			}
			tags := result.Data.(row)["tags"].([]any)
			if len(tags) != 1 || len(tags[0].(row)) != 2 || tags[0].(row)["name"] != label {
				t.Fatal(tags)
			}
			got := fmt.Sprint(tags[0].(row)["id"])
			if id == "" {
				id = got
				defer func() {
					for _, q := range []string{"DELETE FROM app_tags WHERE id=", "DELETE FROM app_events WHERE collection='tags' AND item_id="} {
						if _, err := db.Exec(q+d.Bind(1), id); err != nil {
							t.Error(err)
						}
					}
				}()
			}
			var n int
			if err := db.QueryRow("SELECT count(*) FROM app_tags t JOIN app_events e ON e.collection='tags' AND e.tenant_id=t.tenant_id AND e.item_id=t.id WHERE t.tenant_id="+d.Bind(1)+" AND t.id="+d.Bind(2)+" AND t.name="+d.Bind(3), tc.tenant, got, label).Scan(&n); err != nil || n != 1 || got != id {
				t.Fatal(tc, id, got, n, err)
			}
		}
	}
}
