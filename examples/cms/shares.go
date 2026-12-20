package main

import (
	"context"
	"crypto/rand"
	"strings"
	"time"
	"unicode/utf8"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/examples/cmsmeta"
	gql "github.com/gql-go/graphql"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/time/rate"
)

// A guest receives the whole item. Suspend the link while its publisher
// cannot access even one of the target fields, including for live tokens.
const ownerActive = `(owner_id='admin' OR EXISTS (
 WITH RECURSIVE actor AS (SELECT id,tenant_id,role FROM app_accounts WHERE id=owner_id AND status='active')` + lineage + effectivePolicies + `
 SELECT 1 FROM effective WHERE access_level='publisher'
 AND NOT EXISTS (SELECT 1 FROM app_restrictions p JOIN lineage l ON p.tenant_id=l.tenant_id AND p.role=l.name WHERE
 (p.operation='access' OR (p.operation='scope' AND NOT EXISTS (
 SELECT 1 FROM app_products q WHERE q.id=product_id AND q.tenant_id=p.tenant_id AND q.category_id=p.category_id)))
 AND p.collection=CASE WHEN article_id IS NOT NULL THEN 'articles'
 WHEN product_id IS NOT NULL THEN 'products' ELSE 'assets' END)))`
const shareDDL = `
CREATE TABLE app_shares(id VARCHAR(32) PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,owner_id VARCHAR(32) NOT NULL,name VARCHAR(100) NOT NULL,password_hash VARCHAR(80),starts BIGINT NOT NULL,ends BIGINT NOT NULL,uses INTEGER NOT NULL DEFAULT 0,use_limit INTEGER NOT NULL,revision INTEGER NOT NULL DEFAULT 0,created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
 article_id INTEGER,product_id INTEGER,asset_id INTEGER,
 FOREIGN KEY(article_id) REFERENCES app_articles(id) ON DELETE CASCADE,FOREIGN KEY(product_id) REFERENCES app_products(id) ON DELETE CASCADE,FOREIGN KEY(asset_id) REFERENCES app_assets(id) ON DELETE CASCADE);
CREATE INDEX share_owner ON app_shares(tenant_id,owner_id,id);
CREATE TABLE app_share_sessions(digest VARCHAR(64) PRIMARY KEY,share_id VARCHAR(32) NOT NULL,expires BIGINT NOT NULL,FOREIGN KEY(share_id) REFERENCES app_shares(id) ON DELETE CASCADE);
CREATE INDEX share_access ON app_share_sessions(share_id,expires);
`

var shareTargets = map[string]struct{ table, column, resource, zh, en string }{
	"articles": {"app_articles", "article_id", "AppArticles", "文章", "Article"},
	"products": {"app_products", "product_id", "AppProducts", "商品", "Product"},
	"assets":   {"app_assets", "asset_id", "AppAssets", "文件", "File"},
}

func registerShares(cfg *engine.Config, collections map[string]cmsmeta.Collection, d catalog.Dialect) {
	b := d.Bind
	cfg.Discovery.Exclude = append(cfg.Discovery.Exclude, "app_share_sessions", "app_shares.password_hash")
	cfg.Discovery.Overrides = append(cfg.Discovery.Overrides, engine.Resource{Table: "app_shares", Operations: []string{"list", "get", "count", "delete"}})
	fields := map[string]cmsmeta.Label{"name": {Zh: "分享名称", En: "Share name"}, "starts": {Zh: "开始时间", En: "Starts"}, "ends": {Zh: "截止时间", En: "Expires"}, "uses": {Zh: "访问次数", En: "Visits"}, "use_limit": {Zh: "次数上限", En: "Visit limit"}, "owner_id": {Zh: "创建人", En: "Owner"}, "created_at": {Zh: "创建时间", En: "Created"}}
	for _, target := range shareTargets {
		fields[target.column] = cmsmeta.Label{Zh: target.zh, En: target.en, Control: "share"}
	}
	collections["app_shares"] = cmsmeta.Collection{Zh: "分享链接", En: "Shares", Display: "name", Fields: fields}
	id := &gql.ArgumentConfig{Type: gql.NewNonNull(gql.ID)}
	text := &gql.ArgumentConfig{Type: gql.NewNonNull(gql.String)}
	number := &gql.ArgumentConfig{Type: gql.NewNonNull(gql.Int)}
	cfg.Actions["saveShare"] = engine.Action{Resource: "AppShares", Type: gql.ID, Args: gql.FieldConfigArgument{
		"id": {Type: gql.ID}, "collection": text, "item": id, "name": text, "password": {Type: gql.String}, "starts": number, "ends": number, "limit": number,
	}, Run: func(ctx context.Context, r engine.Runner, g engine.Grant, a map[string]any) (any, error) {
		collection := a["collection"].(string)
		who := ctx.Value(identity{}).(session)
		for rule := range who.denied {
			if rule.collection == collection && rule.operation == "access" {
				return nil, unavailable
			}
		}
		target, ok := shareTargets[collection]
		name := strings.TrimSpace(a["name"].(string))
		start, end, limit := a["starts"].(int), a["ends"].(int), a["limit"].(int)
		if !ok || name == "" || utf8.RuneCountInString(name) > 100 || start < 0 || end < 0 || end != 0 && end <= start || limit < 0 {
			return nil, unavailable
		}
		var hash any
		password, change := a["password"].(string)
		if change && password != "" {
			if len(password) < 8 || len(password) > 72 {
				return nil, unavailable
			}
			encoded, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
			if err != nil {
				return nil, err
			}
			hash = string(encoded)
		}
		owner := who.id
		key, _ := a["id"].(string)
		var query string
		args := []any{name, start, end, limit}
		creating := key == ""
		if creating {
			key = rand.Text()
			args = append(args, owner, key, hash, g.Tenant, a["item"])
			query = "INSERT INTO app_shares(name,starts,ends,use_limit,tenant_id," + target.column + ",owner_id,id,password_hash) SELECT " + b(1) + "," + b(2) + "," + b(3) + "," + b(4) + ",tenant_id,id," + b(5) + "," + b(6) + "," + b(7) + " FROM " + target.table + " WHERE tenant_id=" + b(8) + " AND id=" + b(9)
		} else {
			query = "UPDATE app_shares SET revision=revision+1,name=" + b(1) + ",starts=" + b(2) + ",ends=" + b(3) + ",use_limit=" + b(4)
			if change {
				query += ",password_hash=" + b(5)
				args = append(args, hash)
			}
			n := len(args)
			query += " WHERE tenant_id=" + b(n+1) + " AND " + target.column + "=" + b(n+2) + " AND owner_id=" + b(n+3) + " AND id=" + b(n+4)
			args = append(args, g.Tenant, a["item"], owner, key)
		}
		if collection == "products" && who.productScope != nil {
			args = append(args, who.productScope["category_id"])
			if creating {
				query += " AND category_id=" + b(len(args))
			} else {
				query += " AND product_id IN (SELECT id FROM app_products WHERE category_id=" + b(len(args)) + ")"
			}
		}
		res, err := r.ExecContext(ctx, query, args...)
		if err != nil {
			return nil, err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return nil, unavailable
		}
		if !creating {
			_, err = r.ExecContext(ctx, "DELETE FROM app_share_sessions WHERE share_id="+b(1), key)
		}
		return key, err
	}}
	info := gql.NewObject(gql.ObjectConfig{Name: "ShareInfo", Fields: gql.Fields{"name": {Type: gql.NewNonNull(gql.String)}, "protected": {Type: gql.NewNonNull(gql.Boolean)}}})
	valid := " WHERE id=" + b(1) + " AND starts<=" + b(2) + " AND (ends=0 OR ends>" + b(3) + ") AND (use_limit=0 OR uses<use_limit) AND " + ownerActive
	cfg.Queries["shareInfo"] = engine.Action{Resource: "AppShares", Type: info, Args: gql.FieldConfigArgument{"id": id}, Run: func(ctx context.Context, r engine.Runner, _ engine.Grant, a map[string]any) (any, error) {
		now := time.Now().Unix()
		rows, err := r.QueryContext(ctx, "SELECT name,(password_hash IS NOT NULL) FROM app_shares"+valid, a["id"], now, now)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		if !rows.Next() {
			return nil, rows.Err()
		}
		var name string
		var locked bool
		if err = rows.Scan(&name, &locked); err != nil {
			return nil, err
		}
		return map[string]any{"name": name, "protected": locked}, nil
	}}
	attempts := rate.NewLimiter(5, 20)
	cfg.Actions["accessShare"] = engine.Action{Resource: "AppShares", Type: gql.String, Args: gql.FieldConfigArgument{"id": id, "password": {Type: gql.String}}, Run: func(ctx context.Context, r engine.Runner, _ engine.Grant, a map[string]any) (any, error) {
		if !attempts.Allow() {
			return nil, unavailable
		}
		now := time.Now().Unix()
		key := a["id"]
		rows, err := r.QueryContext(ctx, "SELECT coalesce(password_hash,'') FROM app_shares"+valid, key, now, now)
		if err != nil {
			return nil, err
		}
		var hash string
		if rows.Next() {
			err = rows.Scan(&hash)
		} else {
			err = unavailable
		}
		rows.Close()
		password, _ := a["password"].(string)
		if err != nil || hash != "" && (len(password) > 72 || bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil) {
			return nil, unavailable
		}
		now = time.Now().Unix()
		res, err := r.ExecContext(ctx, "UPDATE app_shares SET uses=uses+1"+valid+" AND coalesce(password_hash,'')="+b(4), key, now, now, hash)
		if err != nil {
			return nil, err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return nil, unavailable
		}
		token := "gqh." + rand.Text()
		_, err = r.ExecContext(ctx, "INSERT INTO app_share_sessions(digest,share_id,expires) VALUES("+b(1)+","+b(2)+","+b(3)+")", digest(token), key, now+900)
		return token, err
	}}
}

func authenticateShare(ctx context.Context, r engine.Runner, d catalog.Dialect, hash string) (context.Context, error) {
	b := d.Bind
	now := time.Now().Unix()
	rows, err := r.QueryContext(ctx, `SELECT s.tenant_id,case when s.article_id IS NOT NULL THEN 'articles' WHEN s.product_id IS NOT NULL THEN 'products' ELSE 'assets' END,coalesce(s.article_id,s.product_id,s.asset_id) FROM app_share_sessions t JOIN app_shares s ON s.id=t.share_id WHERE t.digest=`+b(1)+" AND t.expires>"+b(2)+" AND s.starts<="+b(3)+" AND (s.ends=0 OR s.ends>"+b(4)+") AND "+ownerActive, hash, now, now, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, rows.Err()
	}
	var who session
	var collection string
	if err = rows.Scan(&who.tenant, &collection, &who.item); err != nil {
		return nil, err
	}
	who.share = shareTargets[collection].resource
	return context.WithValue(ctx, identity{}, who), nil
}
