package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/mysql"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"github.com/ettle/strcase"
	gql "github.com/gql-go/graphql"
)

// Uncommitted rows are private to a transaction. SQLite has one writer.
// Server databases also need distinct keys so concurrent inserts never wait
// on a shared row. Avoid connection variables that outlive a rollback.
func actorSlot(driver string) string {
	switch driver {
	case "pgx":
		return "pg_backend_pid()"
	case "mysql":
		return "CONNECTION_ID()"
	default:
		return "1"
	}
}

func dialectSlot(d catalog.Dialect) string {
	driver := "sqlite3"
	switch d.(type) {
	case postgres.Dialect:
		driver = "pgx"
	case mysql.Dialect:
		driver = "mysql"
	}
	return actorSlot(driver)
}

func activityScope(d catalog.Dialect) engine.MutationScope {
	slot := dialectSlot(d)
	insert := "INSERT INTO app_actor(slot,tenant_id,actor,ip,user_agent,origin,operation_id) VALUES(" + slot + "," + d.Bind(1) + "," + d.Bind(2) + ",NULLIF(" + d.Bind(3) + ",''),NULLIF(" + d.Bind(4) + ",''),NULLIF(" + d.Bind(5) + ",'')," + d.Bind(6) + ")"
	remove := "DELETE FROM app_actor WHERE slot=" + slot
	return func(ctx context.Context, r engine.Runner) (func() error, error) {
		who, _ := ctx.Value(identity{}).(session)
		if !who.edit && !who.writes {
			return nil, nil
		}
		tx, ok := r.(*sql.Tx)
		if !ok {
			return nil, errors.New("activity requires a transaction")
		}
		client, _ := ctx.Value(clientKey{}).(clientInfo)
		if _, err := tx.ExecContext(ctx, insert, who.tenant, who.id, client.ip, client.agent, client.origin, rand.Text()); err != nil {
			return nil, err
		}
		return func() error { _, err := tx.ExecContext(ctx, remove); return err }, nil
	}
}

func installTrigger(tx *sql.Tx, driver, name, table, timing, event, guard, body string) error {
	ddl := "CREATE TRIGGER " + name + " " + timing + " " + event + " ON " + table + " FOR EACH ROW "
	if guard != "" {
		if driver == "sqlite3" {
			ddl += "WHEN " + guard + " "
		} else {
			body = "IF " + guard + " THEN " + body + "; END IF"
		}
	}
	if driver == "pgx" {
		row := "NEW"
		if event == "DELETE" {
			row = "OLD"
		}
		fn := "log_" + name + "()"
		if _, err := tx.Exec("CREATE FUNCTION " + fn + " RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN " + body + "; RETURN " + row + "; END; $$"); err != nil {
			return err
		}
		ddl += "EXECUTE FUNCTION " + fn
	} else {
		ddl += "BEGIN " + body + "; END"
	}
	_, err := tx.Exec(ddl)
	return err
}

func jsonObject(driver string) string {
	if driver == "pgx" {
		return "json_build_object("
	}
	return "json_object("
}

// An external write describes one edge, never a full replacement. A move
// produces one removal and one addition. Both endpoints must still exist,
// so cascades already recorded on the deleted parent produce no extra rows.
func externalTagChange(driver, event string) string {
	object := jsonObject(driver)
	exact, equal := "", " IS NOT DISTINCT FROM "
	if driver == "mysql" {
		exact, equal = "BINARY ", " <=> "
	}
	var ids []string
	joins := ""
	side := func(row, alias string) string {
		ids = append(ids, row+".product_id")
		tenant := exact + row + ".tenant_id"
		joins += " LEFT JOIN app_tags " + alias + " ON " + alias + ".id=" + row + ".tag_id AND " + alias + ".tenant_id=" + tenant + " AND p.id=" + row + ".product_id AND p.tenant_id=" + tenant
		return alias + ".id"
	}
	old, next := "NULL", "NULL"
	if event != "INSERT" {
		old = side("OLD", "prev_tag")
	}
	if event != "DELETE" {
		next = side("NEW", "next_tag")
	}
	data := object + "'source','products','before'," + object + "'tagId'," + old + "),'after'," + object + "'tagId'," + next + "))"
	return eventInsert + "p.tenant_id,'products',p.id,'UPDATE',p.name,p.category_id,NULL,NULL,NULL,NULL,NULL," + data +
		" FROM app_products p" + joins + " WHERE p.id IN (" + strings.Join(ids, ",") + ") AND NOT (" + old + equal + next + ")"
}

// Only capture explicitly listed fields. Files, previews, upload keys and
// arbitrary JSON properties must never enter the activity table.
func (my eventSource) snapshot(driver, event, kind string) string {
	object := jsonObject(driver)
	var dialect catalog.JSONObjects = sqlite.Dialect{}
	switch driver {
	case "pgx":
		dialect = postgres.Dialect{}
	case "mysql":
		dialect = mysql.Dialect{}
	}
	cols := my.cols
	if cols == "" {
		cols = my.display
	}
	if kind == "translations" {
		cols += ",article_id,locale"
	}
	capture := func(row string) string {
		var pairs []string
		for col := range strings.SplitSeq(cols, ",") {
			value := row + "." + col
			// Do not duplicate unchanged long text on e.g. status transitions.
			if event == "UPDATE" && (col == "body" || col == "description" || col == "bio") {
				equal := "OLD." + col + " IS NOT DISTINCT FROM NEW." + col
				if driver == "mysql" {
					equal = "BINARY OLD." + col + " <=> BINARY NEW." + col
				}
				value = "CASE WHEN NOT (" + equal + ") THEN " + value + " END"
			}
			pairs = append(pairs, "'"+strcase.ToCamel(col)+"'", value)
		}
		// Both directions are captured before the foreign key cascade. The
		// product category is private and only used for historical visibility.
		if event == "DELETE" && (kind == "products" || kind == "tags") {
			list, byID, exact := "json_group_array", "json_group_object", ""
			switch driver {
			case "pgx":
				list, byID = "json_agg", "json_object_agg"
			case "mysql":
				list, byID, exact = "JSON_ARRAYAGG", "JSON_OBJECTAGG", "BINARY "
			}
			field, aggregate, target, source := "tags", list+"(t.id)", "tag", "product"
			if kind == "tags" {
				field, aggregate, target, source = "products", byID+"(t.id,t.category_id)", "product", "tag"
			}
			members := "(SELECT " + aggregate + " FROM app_product_tags j JOIN app_" + field + " t ON t.id=j." + target + "_id AND t.tenant_id=" + exact + "j.tenant_id WHERE j." + source + "_id=OLD.id AND j.tenant_id=" + exact + "OLD.tenant_id)"
			if driver == "sqlite3" {
				members = "json(" + members + ")"
			}
			pairs = append(pairs, "'"+field+"'", members)
		}
		if kind == "products" {
			for _, spec := range [][2]string{{"material", "text"}, {"weight_grams", "int"}, {"recyclable", "boolean"}} {
				field := strcase.ToCamel(spec[0])
				pairs = append(pairs, "'"+field+"'", dialect.JSONMember(row+".specs", spec[0], spec[1]), "'_"+field+"'", dialect.JSONHas(row+".specs", spec[0]))
			}
		}
		return object + strings.Join(pairs, ",") + ")"
	}
	before, after := "NULL", "NULL"
	if event != "INSERT" {
		before = capture("OLD")
	}
	if event != "DELETE" {
		after = capture("NEW")
	}
	data := object + "'source','" + kind + "','before'," + before + ",'after'," + after + ")"
	if event == "UPDATE" {
		sameTenant := "OLD.tenant_id=NEW.tenant_id"
		if driver == "mysql" {
			sameTenant = "BINARY OLD.tenant_id=BINARY NEW.tenant_id"
		}
		data = "CASE WHEN " + sameTenant + " THEN " + data + " END"
	}
	return data
}

// A missing flag means this is a plain column or a pre-presence snapshot.
func memberPresent(v json.RawMessage) any {
	if len(v) == 0 {
		return nil
	}
	return string(v) == "true" || string(v) == "1"
}

// The normal event filter can hide the end of a mutation that moved a
// product out of scope. Never offer a partial undo of its visible prefix.
func operationVisible(d catalog.Dialect) engine.Loader {
	return engine.Loader{Key: "id", Type: gql.Boolean, Description: "同次操作中该集合的活动是否都在当前分类范围内。", Load: func(ctx context.Context, r engine.Runner, keys []string) (map[string]any, error) {
		who, _ := ctx.Value(identity{}).(session)
		out := make(map[string]any, len(keys))
		for _, key := range keys {
			out[key] = true
		}
		if who.productScope == nil || len(keys) == 0 {
			return out, nil
		}
		b := d.Bind
		args := []any{who.tenant, who.productScope["category_id"]}
		params := make([]string, len(keys))
		for i, key := range keys {
			args = append(args, key)
			params[i] = b(len(args))
		}
		rows, err := r.QueryContext(ctx, `SELECT e.id FROM app_events e
			WHERE e.collection='products' AND e.tenant_id=`+b(1)+` AND EXISTS (
				SELECT 1 FROM app_events p WHERE p.tenant_id=e.tenant_id AND p.operation_id=e.operation_id
				AND p.collection=e.collection
				AND (p.category_at_event IS NULL OR p.category_at_event<>`+b(2)+`))
			AND e.id IN (`+strings.Join(params, ",")+")", args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var key string
			if err := rows.Scan(&key); err != nil {
				return nil, err
			}
			out[key] = false
		}
		return out, rows.Err()
	}}
}

func (my session) visibleCategory(raw json.RawMessage) bool {
	return my.productScope == nil || string(raw) == strconv.FormatInt(my.productScope["category_id"].(int64), 10)
}

// Only expose sorted IDs, never the stored category map.
func (my session) deletedMembers(field string, raw json.RawMessage) (json.RawMessage, error) {
	var ids []string
	if field == "products" {
		var categories map[string]json.RawMessage
		if err := json.Unmarshal(raw, &categories); err != nil {
			return nil, err
		}
		for id, category := range categories {
			if my.visibleCategory(category) {
				ids = append(ids, id)
			}
		}
	} else {
		var keys []json.Number
		if err := json.Unmarshal(raw, &keys); err != nil {
			return nil, err
		}
		for _, key := range keys {
			ids = append(ids, key.String())
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	slices.Sort(ids)
	return json.Marshal(ids)
}

func eventChanges() engine.Loader {
	change := gql.NewObject(gql.ObjectConfig{Name: "ActivityChange", Fields: gql.Fields{
		"field": {Type: gql.NewNonNull(gql.String)}, "before": {Type: gql.String}, "after": {Type: gql.String},
		"beforePresent": {Type: gql.Boolean, Description: "变更前 JSON 成员是否存在。普通字段和旧快照为空。"},
		"afterPresent":  {Type: gql.Boolean, Description: "变更后 JSON 成员是否存在。普通字段和旧快照为空。"},
		"reversible":    {Type: gql.NewNonNull(gql.Boolean), Description: "该商品更新的快照可完整读取。保存时仍需通过写入授权与并发校验。"},
	}})
	return engine.Loader{Key: "change_data", Description: "当前账号可查看的字段变更。旧记录没有快照时为空。", Type: gql.NewList(gql.NewNonNull(change)), Load: func(ctx context.Context, _ engine.Runner, keys []string) (map[string]any, error) {
		who, _ := ctx.Value(identity{}).(session)
		out := make(map[string]any, len(keys))
		for _, key := range keys {
			var entry struct {
				Source        string
				Before, After map[string]json.RawMessage
			}
			if err := json.Unmarshal([]byte(key), &entry); err != nil {
				return nil, err
			}
			changes := make([]map[string]any, 0)
			out[key] = changes
			deny := func(field string) bool { return who.denied[restriction{entry.Source, "access", field}] }
			if !who.publish || deny("*") {
				continue
			}
			if previous, ok := entry.Before["categoryId"]; entry.Source == "products" && ok && !who.visibleCategory(previous) {
				continue
			}
			fields := entry.After
			if fields == nil {
				fields = entry.Before
			}
			reversible := entry.Source == "products" && entry.Before != nil && entry.After != nil
			for _, field := range slices.Sorted(maps.Keys(fields)) {
				if strings.HasPrefix(field, "_") {
					continue
				}
				target := field
				if entry.Source == "products" && field == "tagId" {
					target = "tags"
					reversible = false
				}
				membership := entry.Source == "products" && target == "tags" || entry.Source == "tags" && target == "products"
				if deny(field) || membership && (who.denied[restriction{target, "access", "*"}] || who.denied[productTagsAccess]) {
					reversible = false
					continue
				}
				old, newValue := entry.Before[field], entry.After[field]
				if membership && entry.After == nil {
					var err error
					old, err = who.deletedMembers(field, old)
					if err != nil {
						return nil, err
					}
					if old == nil {
						continue
					}
				}
				before := memberPresent(entry.Before["_"+field])
				after := memberPresent(entry.After["_"+field])
				if before == after && bytes.Equal(old, newValue) || len(old) == 0 && string(newValue) == "null" || len(newValue) == 0 && string(old) == "null" {
					continue
				}
				changes = append(changes, map[string]any{"field": field, "before": activityValue(field, old), "after": activityValue(field, newValue), "beforePresent": before, "afterPresent": after})
			}
			for _, change := range changes {
				change["reversible"] = reversible
			}
			out[key] = changes
		}
		return out, nil
	}}
}

// Preserve nulls and empty strings. SQLite and MySQL encode extracted
// booleans as integers while PostgreSQL emits JSON true and false.
func activityValue(field string, v json.RawMessage) any {
	if len(v) == 0 || string(v) == "null" {
		return nil
	}
	if v[0] == '"' {
		var text string
		if json.Unmarshal(v, &text) == nil {
			return text
		}
	}
	if field == "recyclable" {
		return strconv.FormatBool(string(v) == "true" || string(v) == "1")
	}
	return string(v)
}

type clientKey struct{}
type clientInfo struct{ ip, agent, origin string }

func clientField(name string) bool {
	return name == "ip" || name == "origin" || name == "user_agent"
}

// Headers describe the caller, never its authority. Discard malformed or
// overlong values rather than recording partial URLs or failing the write.
func requestClient(r *http.Request) clientInfo {
	var c clientInfo
	c.ip, _, _ = net.SplitHostPort(r.RemoteAddr)
	if agent := r.UserAgent(); len(agent) <= 512 && utf8.ValidString(agent) && !strings.ContainsRune(agent, 0) {
		c.agent = agent
	}
	if raw := r.Header.Get("Origin"); raw != "" && len(raw) <= 512 && utf8.ValidString(raw) {
		if u, err := url.Parse(raw); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" && raw == u.Scheme+"://"+u.Host {
			c.origin = raw
		}
	}
	return c
}

const eventInsert = "INSERT INTO app_events(tenant_id,collection,item_id,event,label,category_at_event,actor,ip,user_agent,origin,operation_id,change_data) SELECT "
const eventClient = ",NULLIF(a.actor,''),a.ip,a.user_agent,a.origin,a.operation_id,"

func tagActivity(d catalog.Dialect) engine.MembershipHook {
	query := eventInsert + "p.tenant_id,'products',p.id,'UPDATE',p.name,p.category_id" + eventClient + d.Bind(1) +
		" FROM app_products p JOIN app_actor a ON a.slot=" + dialectSlot(d) + " AND a.tenant_id=p.tenant_id WHERE p.id=" + d.Bind(2) + " AND p.tenant_id=" + d.Bind(3)
	snapshot := func(ids []string) map[string][]string {
		if ids == nil {
			ids = []string{}
		}
		return map[string][]string{"tags": ids}
	}
	return func(ctx context.Context, r engine.Runner, g engine.Grant, change engine.MembershipChange) error {
		data, err := json.Marshal(map[string]any{"source": "products", "before": snapshot(change.Before), "after": snapshot(change.After)})
		if err != nil {
			return err
		}
		result, err := r.ExecContext(ctx, query, string(data), change.ID, g.Tenant)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return errors.New("membership activity missing")
		}
		return nil
	}
}
