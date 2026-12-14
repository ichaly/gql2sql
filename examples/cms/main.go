// 本地示例宿主。内容应用只依赖 /graphql，不挂载配置控制台。
package main

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/mysql"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/extensions/cms"
	mysqldriver "github.com/go-sql-driver/mysql"
	gql "github.com/gql-go/graphql"
	_ "github.com/jackc/pgx/v5/stdlib"
	_ "github.com/mattn/go-sqlite3"
)

type session struct {
	id, tenant, role, hash, share string
	item                          int64
	edit, publish, factor         bool
}
type identity struct{}

// Mutations read identity and versions before writing. Acquire the SQLite
// writer slot at BEGIN so concurrent instances never upgrade stale snapshots.
func sqliteDSN(path string) string {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	return path + sep + "_foreign_keys=on&_txlock=immediate"
}

func main() {
	addr := flag.String("addr", "127.0.0.1:18670", "本机监听地址")
	path := flag.String("db", ":memory:", "SQLite 示例数据库")
	flag.Parse()
	var dialect catalog.Dialect = sqlite.Dialect{}
	driver, dsn := "sqlite3", sqliteDSN(*path)
	switch os.Getenv("CMS_TEST_DRIVER") {
	case "pgx":
		driver, dsn, dialect = "pgx", os.Getenv("GQL2SQL_TEST_POSTGRES"), postgres.Dialect{}
	case "mysql":
		driver, dsn, dialect = "mysql", os.Getenv("GQL2SQL_TEST_MYSQL"), mysql.Dialect{}
	}
	if dsn == "" {
		log.Fatal("missing test database")
	}
	// A noisy 256px RGBA preview alone exceeds MySQL's default 256 KiB
	// sort buffer. Bound the session's incremental filesort allocation.
	if driver == "mysql" {
		cfg, err := mysqldriver.ParseDSN(dsn)
		if err != nil {
			log.Fatal("invalid MySQL configuration")
		}
		if cfg.Params == nil {
			cfg.Params = make(map[string]string)
		}
		if _, set := cfg.Params["sort_buffer_size"]; !set {
			cfg.Params["sort_buffer_size"] = "4194304"
		}
		dsn = cfg.FormatDSN()
	}
	db, err := sql.Open(driver, dsn)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err = seed(db, driver); err != nil {
		log.Fatal(err)
	}
	sec, err := newSecurity(*path)
	if err != nil {
		log.Fatal(err)
	}
	store, err := newObjects(dialect)
	if err != nil {
		log.Fatal(err)
	}
	if store != nil && driver == "sqlite3" && *path == ":memory:" {
		log.Fatal("S3 存储需指定持久化 -db")
	}
	if err = store.bind(db, dialect); err != nil {
		log.Fatal(err)
	}
	cfg := config(dialect, sec, store)
	if err = registerImports(&cfg, dialect, os.Getenv("CMS_IMPORT_ORIGINS")); err != nil {
		log.Fatal(err)
	}
	e, err := engine.New(context.Background(), db, dialect, cfg)
	if err != nil {
		log.Fatal(err)
	}
	tokens := map[string]string{}
	for _, id := range []string{"admin", "editor", "reader", "other", "publisher"} {
		if token := os.Getenv("CMS_" + strings.ToUpper(id) + "_TOKEN"); token != "" {
			hash := digest(token)
			if tokens[hash] != "" {
				log.Fatal("各身份必须使用不同的令牌")
			}
			tokens[hash] = id
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/graphql", func(w http.ResponseWriter, r *http.Request) {
		var who session
		if token, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); bearer {
			key := digest(token)
			if id := tokens[key]; id != "" {
				who.id = id
			} else if strings.HasPrefix(token, "gqh.") {
				who.share = key
			} else if strings.HasPrefix(token, "gqs.") {
				who.hash = key
			} else {
				http.Error(w, "Unauthorized", 401)
				return
			}
		} else if len(tokens) == 0 {
			who.id = "admin"
		}
		e.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), identity{}, who)))
	})
	mux.Handle("/", http.FileServer(http.Dir("../../cms/dist")))
	if !strings.HasPrefix(*addr, "127.0.0.1:") {
		log.Fatal("示例仅允许本机访问")
	}
	if store != nil {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go store.cleanup(ctx, db, dialect)
	}
	if sec.smtp != "" {
		go sec.deliver(db, dialect)
	}
	server := &http.Server{Addr: *addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	log.Printf("CMS http://%s", *addr)
	log.Fatal(server.ListenAndServe())
}

// Use one registry for the SQL audit triggers and their GraphQL union.
var eventSources = []struct{ table, display, log, key, cols string }{
	{"app_articles", "title", "app_activity", "article_id", "title,body,author_id,category_id,date,status"},
	{"app_translations", "title", "app_translation_history", "translation_id", "title,body,status"},
	{table: "app_products", display: "name"}, {table: "app_assets", display: "name"},
	{table: "app_authors", display: "name"}, {table: "app_categories", display: "name"},
	{table: "app_tags", display: "name"}, {table: "app_folders", display: "name"},
}

func config(d catalog.Dialect, sec security, store *objects) engine.Config {
	var tagSearch engine.Search
	if _, ok := d.(postgres.Dialect); ok {
		tagSearch = engine.Search{Column: "name", Config: "simple"}
	}
	targets := make(map[string]string, len(eventSources))
	for _, src := range eventSources {
		targets[strings.TrimPrefix(src.table, "app_")] = src.table
	}
	title := func(zh, en string) cms.Label { return cms.Label{Zh: zh, En: en} }
	steps := []cms.Transition{
		{Name: "submitReview", From: "draft", To: "review", Zh: "提交审核", En: "Submit for review"},
		{Name: "rejectReview", From: "review", To: "draft", Zh: "驳回", En: "Reject"},
		{Name: "publish", From: "review", To: "published", Zh: "发布", En: "Publish"},
		{Name: "unpublish", From: "published", To: "draft", Zh: "撤回发布", En: "Unpublish"},
	}
	translated := slices.Clone(steps)
	for i := range translated {
		translated[i].Name += "Translation"
	}
	cfg := engine.Config{
		Authenticate:       authenticate(d),
		StripTablePrefixes: []string{"app_"}, Refresh: time.Second,
		Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			who, _ := ctx.Value(identity{}).(session)
			if who.share != "" {
				if a.Resource == who.share && !a.Custom && (a.Action == "get" || a.Action == "list") {
					return engine.Grant{Tenant: who.tenant, Match: map[string]any{"id": who.item}}, nil
				}
				return engine.Grant{}, unavailable
			}
			if a.Custom && (a.Action == "shareInfo" || a.Action == "accessShare" || a.Action == "login" || a.Action == "acceptInvite" || a.Action == "passwordRequest" || a.Action == "passwordReset") {
				return engine.Grant{Tenant: "guest"}, nil
			}
			if who.id == "" {
				return engine.Grant{}, errors.New("authentication required")
			}
			if a.Custom {
				switch a.Action {
				case "generateTwoFactorSecret", "enableTwoFactor", "disableTwoFactor", "twoFactorEnabled":
					if who.hash == "" {
						return engine.Grant{}, unavailable
					}
					return engine.Grant{Tenant: who.tenant}, nil
				case "logout", "currentAccount", "refreshSession", "changePassword":
					return engine.Grant{Tenant: who.tenant}, nil
				}
			}
			if a.Resource == "AppEvent" && !who.publish {
				return engine.Grant{}, unavailable
			}
			if a.Resource == "AppShare" {
				if !who.publish {
					return engine.Grant{}, unavailable
				}
				return engine.Grant{Tenant: who.tenant, Match: map[string]any{"owner_id": who.id}}, nil
			}
			if who.role != "admin" && (a.Resource == "AppAccount" || a.Resource == "AppFlow" || a.Resource == "AppOperation" || a.Resource == "AppRun") {
				return engine.Grant{}, errors.New("administrator required")
			}
			switch a.Action {
			case "list", "get", "count", "stats", "assetVariant", "assetArchive", "bookmarks", "saveBookmark", "deleteBookmark":
			case "publish", "rejectReview", "unpublish", "publishTranslation", "rejectReviewTranslation", "unpublishTranslation":
				if !who.publish {
					return engine.Grant{}, errors.New("publish denied")
				}
			default:
				if !who.edit || a.Resource == "AppAssetPreset" && who.role != "admin" {
					return engine.Grant{}, errors.New("read only")
				}
			}
			g := engine.Grant{Tenant: who.tenant}
			switch a.Resource {
			case "AppAsset":
				if a.Action == "update" && slices.Contains(a.Inputs, "upload_id") {
					return engine.Grant{}, errors.New("immutable upload id")
				}
				if a.Action == "create" {
					g.Match = map[string]any{"uploaded_by": who.id}
				}
			case "AppFolder":
				if a.Action == "update" && slices.Contains(a.Inputs, "parent_id") {
					return engine.Grant{}, errors.New("use moveFolder")
				}
			case "AppTranslation":
				if a.Action == "update" && (slices.Contains(a.Inputs, "article_id") || slices.Contains(a.Inputs, "locale")) {
					return engine.Grant{}, errors.New("immutable translation identity")
				}
			case "AppComment":
				if a.Action == "update" && slices.Contains(a.Inputs, "article_id") {
					return engine.Grant{}, errors.New("cannot move comments")
				}
				if a.Action == "create" || a.Action == "update" || a.Action == "delete" {
					g.Match = map[string]any{"author": who.id}
				}
			case "AppNotification":
				g.Match = map[string]any{"recipient": who.id}
			}
			if (a.Resource == "AppArticle" || a.Resource == "AppTranslation") && (a.Action == "update" || a.Action == "delete" && !who.publish) {
				g.Match = map[string]any{"status": "draft"}
			}
			return g, nil
		},
		Discovery: &engine.Discovery{Exclude: []string{"app_products.cover_kind", "app_assets.image_flag", "app_store", "app_storage", "app_uploads", "app_parts", "app_bookmarks", "app_sessions", "app_accounts.password_hash", "app_accounts.otp_secret", "app_accounts.otp_step"}, Overrides: []engine.Resource{
			{Table: "app_tags", Search: tagSearch},
			{Table: "app_low_stock", View: &engine.View{Key: "id"}, Fields: []string{"id", "name", "stock"}},
			{Table: "app_products", Computed: map[string]engine.Computed{
				"coverDescription": {Relation: "asset", Column: "description", Description: "当前可见商品封面的描述。"},
				"discounted": {Column: "price", Description: "按优惠百分比计算折后价格，四舍五入到整数。", Type: gql.Int, Args: map[string]engine.Parameter{"percent": {Type: gql.Int, Description: "优惠百分比，0 至 100。", Valid: func(v any) bool { n, ok := v.(int); return ok && n >= 0 && n <= 100 }}}, SQL: func(price string, bind func(string) string) string {
					return "ROUND(" + price + "*(100.0-" + bind("percent") + ")/100.0)"
				}},
			}, JSONKeys: map[string]map[string]engine.JSONKey{"specs": {"weight_grams": {Type: gql.Int, Aggregate: true}, "material": {Type: gql.String}}}},
			{Table: "app_articles", Writable: []string{"title", "body", "author_id", "category_id", "date"}},
			{Table: "app_translations", Writable: []string{"title", "body", "locale", "article_id"}},
			{Table: "app_translation_history", Operations: []string{"get", "list", "count"}},
			{Table: "app_versions", Writable: []string{"title", "body", "name"}, Operations: []string{"get", "list", "update", "delete", "count"}},
			{Table: "app_assets", Arrays: map[string]engine.Array{"tags": {Type: gql.String}}, Writable: []string{"name", "folder_id", "file_data", "upload_id", "filename_download", "description", "tags", "location", "focal_x", "focal_y"}, Presets: []string{"uploaded_by"}, TextInputs: map[string]engine.TextInput{"file_data": store.uploadInput(d)}, Derived: map[string]engine.Derived{"file_data": {Columns: []string{"file_version", "image_flag", "preview", "mime_type", "file_size", "width", "height"}, Compute: fileMetadata}}},
			{Table: "app_comments", Presets: []string{"author"}, Writable: []string{"body", "article_id"}},
			{Table: "app_notifications", Writable: []string{"state"}, Operations: []string{"get", "count", "list", "update", "delete"}},
			{Table: "app_accounts", Writable: []string{"name", "role", "status"}, Operations: []string{"list", "get", "count", "update"}},
			{Table: "app_events", Writable: []string{}, Operations: []string{"list", "get", "count"}, Polymorphic: map[string]engine.Polymorphic{"item": {Kind: "collection", ID: "item_id", Targets: targets}}},
			{Table: "app_activity", Operations: []string{"list", "get", "count"}},
		}},
		Many: []engine.Many{{Table: "app_product_tags", Tenant: "tenant_id", Set: "setProductTags", From: engine.End{Table: "app_products", Column: "product_id", Field: "tags"}, To: engine.End{Table: "app_tags", Column: "tag_id", Field: "products"}}},

		Actions: map[string]engine.Action{},
	}
	collections := map[string]cms.Collection{
		"app_versions":      {Zh: "内容版本", En: "Content versions", Display: "name", Fields: map[string]cms.Label{"name": title("版本名称", "Version name"), "title": title("版本标题", "Version title"), "body": {Zh: "版本正文", En: "Version body", Control: "textarea"}, "article_id": {Zh: "原文", En: "Source", Control: "versions"}, "base_title": title("初始标题", "Base title"), "base_body": {Zh: "初始正文", En: "Base body", Control: "textarea"}}},
		"app_dashboards":    {Zh: "仪表盘", En: "Dashboards", Display: "name", Fields: map[string]cms.Label{"name": title("仪表盘名称", "Dashboard name")}},
		"app_panels":        {Zh: "面板", En: "Panels", Display: "title", Fields: map[string]cms.Label{"dashboard_id": {Zh: "仪表盘", En: "Dashboard", Control: "dashboard"}, "title": title("面板标题", "Panel title"), "source": title("数据源", "Source"), "metric": title("指标", "Metric"), "dimension": title("分组", "Group by")}},
		"app_comments":      {Zh: "评论", En: "Comments", Display: "body", Fields: map[string]cms.Label{"body": {Zh: "评论内容", En: "Comment", Control: "textarea"}, "article_id": {Zh: "文章", En: "Article", Control: "thread"}, "author": {Zh: "评论人", En: "Author", Control: "owner"}, "created_at": title("时间", "Time")}},
		"app_notifications": {Zh: "通知", En: "Notifications", Display: "subject", Fields: map[string]cms.Label{"article_id": title("文章", "Article"), "subject": {Zh: "操作", En: "Action", Options: []string{"submitReview", "rejectReview", "publish", "unpublish"}}, "state": {Zh: "阅读状态", En: "Read status", Options: []string{"unread", "read"}}, "created_at": title("时间", "Time"), "recipient": title("接收人", "Recipient")}},
		"app_accounts":      {Zh: "账号管理", En: "Accounts", Display: "name", Fields: map[string]cms.Label{"name": title("姓名", "Name"), "email": {Zh: "邮箱", En: "Email", Control: "accountEmail"}, "role": {Zh: "角色", En: "Role", Options: []string{"reader", "editor", "publisher"}}, "status": {Zh: "账号状态", En: "Account status", Options: []string{"active", "suspended"}}}},
		"app_tags":          {Zh: "标签", En: "Tags", Display: "name", Fields: map[string]cms.Label{"name": title("标签名", "Name")}},
		"app_translations": {Zh: "内容翻译", En: "Translations", Display: "title", Transitions: translated, StateField: "status", EditableState: "draft", PublishedValue: "published", History: "app_translation_history", HistoryKey: "translation_id", Fields: map[string]cms.Label{
			"title": title("译文标题", "Translated title"), "body": {Zh: "译文正文", En: "Translated body", Control: "textarea"}, "article_id": {Zh: "原文", En: "Source", Control: "translations"}, "locale": {Zh: "译文语言", En: "Translation language", Control: "locale", Options: []string{"en", "ja", "fr", "de"}}, "status": {Zh: "状态", En: "Status", Options: []string{"draft", "review", "published"}},
		}},
		"app_translation_history": {Zh: "翻译历史", En: "Translation history", Display: "title", Fields: map[string]cms.Label{"title": title("译文标题", "Translated title"), "body": {Zh: "译文正文", En: "Translated body", Control: "textarea"}, "translation_id": title("译文编号", "Translation ID"), "event": title("操作", "Operation"), "created_at": title("时间", "Time"), "status": title("状态", "Status")}},
		"app_articles": {Zh: "文章", En: "Articles", Display: "title", Transitions: steps, AfterTransition: func(ctx context.Context, r engine.Runner, g engine.Grant, step cms.Transition, id any) error {
			return runFlows(ctx, r, d, g.Tenant, step.Name, id)
		}, StateField: "status", EditableState: "draft", PublishedValue: "published", History: "app_activity", HistoryKey: "article_id", Fields: map[string]cms.Label{
			"title": title("文章标题", "Title"), "body": {Zh: "正文", En: "Body", Control: "textarea"}, "category_id": title("分类", "Category"), "author_id": title("作者", "Author"), "date": {Zh: "发布日期", En: "Date", Control: "date"}, "status": {Zh: "状态", En: "Status", Options: []string{"draft", "review", "published"}},
		}},
		"app_authors":    {Zh: "作者", En: "Authors", Display: "name", Fields: map[string]cms.Label{"name": title("姓名", "Name"), "bio": {Zh: "介绍", En: "Biography", Control: "textarea"}}},
		"app_categories": {Zh: "分类", En: "Categories", Display: "name", Fields: map[string]cms.Label{"name": title("分类名称", "Category")}},
		"app_low_stock":  {Zh: "补货清单", En: "Low stock", Display: "name", Fields: map[string]cms.Label{"name": title("商品名", "Name"), "stock": title("库存", "Stock")}},
		"app_products":   {Zh: "商品", En: "Products", Display: "name", Fields: map[string]cms.Label{"coverDescription": title("封面描述", "Cover description"), "specs.weight_grams": title("重量（克）", "Weight (g)"), "specs.material": title("材质", "Material"), "name": title("商品名", "Name"), "category_id": title("分类", "Category"), "price": title("价格", "Price"), "stock": title("库存", "Stock"), "asset_id": {Zh: "商品封面", En: "Cover image", Control: "imageCover"}}},
		"app_folders":    {Zh: "文件夹", En: "Folders", Display: "name", Fields: map[string]cms.Label{"name": title("文件夹名称", "Folder name"), "parent_id": {Zh: "上级文件夹", En: "Parent folder", Control: "folderParent"}}},
		"app_asset_presets": {Zh: "变体预设", En: "Image presets", Display: "name", Fields: map[string]cms.Label{
			"name": {Zh: "预设名称", En: "Preset name", Control: "presetName"}, "width": title("输出宽度", "Output width"), "height": title("输出高度", "Output height"),
			"fit":    {Zh: "缩放方式", En: "Fit", Options: []string{"cover", "contain", "inside", "fill"}},
			"format": {Zh: "输出格式", En: "Output format", Options: []string{"png", "jpeg"}}, "quality": title("JPEG 质量", "JPEG quality"),
		}},
		"app_assets": {Zh: "媒体库", En: "Media", Display: "name", Fields: map[string]cms.Label{"name": title("名称", "Name"), "folder_id": title("文件夹", "Folder"),
			"filename_download": {Zh: "下载文件名", En: "Download filename", Control: "downloadName"}, "description": {Zh: "描述", En: "Description", Control: "textarea"}, "tags": title("标签", "Tags"), "location": title("地点", "Location"), "uploaded_by": title("上传者", "Uploaded by"), "uploaded_at": title("上传时间", "Uploaded at"),
			"focal_x": {Zh: "焦点横坐标", En: "Focal X", Control: "focalX"}, "focal_y": {Zh: "焦点纵坐标", En: "Focal Y", Control: "focalY"},
			"upload_id":    {Zh: "上传请求标识", En: "Upload request ID", Control: "uploadId"},
			"file_version": {Zh: "文件版本摘要", En: "File version", Control: "fileVersion"}, "mime_type": title("媒体类型", "Media type"), "file_size": {Zh: "文件大小（字节）", En: "File size (bytes)", Control: "fileSize"}, "width": title("宽度（像素）", "Width (px)"), "height": title("高度（像素）", "Height (px)"),
			"preview": {Zh: "缩略图", En: "Thumbnail", Control: "thumbnail"}, "file_data": {Zh: "文件", En: "File", Control: "file"}}},
		"app_events":   {Zh: "活动记录", En: "Activity", Display: "label", Fields: map[string]cms.Label{"label": title("当时名称", "Recorded name"), "event": title("操作", "Operation"), "collection": {Zh: "集合", En: "Collection", Control: "collection"}, "item_id": title("当前记录", "Current item"), "created_at": title("时间", "Time")}},
		"app_activity": {Zh: "文章历史", En: "Article history", Display: "title", Fields: map[string]cms.Label{"article_id": title("文章编号", "Article ID"), "title": title("标题", "Title"), "body": {Zh: "正文", En: "Body", Control: "textarea"}, "author_id": title("作者编号", "Author ID"), "category_id": title("分类编号", "Category ID"), "date": title("发布日期", "Date"), "status": {Zh: "原状态", En: "Source state", Options: []string{"draft", "review", "published"}}, "event": title("操作", "Operation"), "created_at": title("时间", "Time")}},
	}
	registerFlows(&cfg, collections, steps)
	registerVersions(&cfg, d)
	defaults := registerBookmarks(&cfg, d)
	registerAccounts(&cfg, d, sec)
	registerShares(&cfg, collections, d)
	cfg.Extensions = []engine.Extension{cms.Register(collections, defaults), store.chunks()}
	registerMove(&cfg, d)
	registerUploads(&cfg, d)
	store.registerMedia(&cfg, d)
	cfg.Queries["currentAccount"] = engine.Action{Resource: "AppAccount", Type: gql.NewNonNull(gql.ID), Run: func(ctx context.Context, _ engine.Runner, _ engine.Grant, _ map[string]any) (any, error) {
		return ctx.Value(identity{}).(session).id, nil
	}}
	return cfg
}

func seed(db *sql.DB, driver string) error {
	existsSQL := "SELECT count(*) FROM sqlite_master WHERE type='table' AND name='app_store'"
	if driver == "sqlite3" {
		if _, err := db.Exec("PRAGMA foreign_keys=ON"); err != nil {
			return err
		}
	} else {
		database, schema := "DATABASE()", "DATABASE()"
		if driver == "pgx" {
			database, schema = "current_database()", "current_schema()"
		}
		var name string
		if err := db.QueryRow("SELECT " + database).Scan(&name); err != nil || name != "cms_e2e" {
			return errors.New("expected isolated cms_e2e database")
		}
		existsSQL = "SELECT count(*) FROM information_schema.tables WHERE table_schema=" + schema + " AND table_name='app_store'"
	}
	var exists int
	if err := db.QueryRow(existsSQL).Scan(&exists); err != nil || exists != 0 {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	ddl := uploadDDL + flowDDL + `
CREATE TABLE app_accounts(id VARCHAR(32) PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,name VARCHAR(80) NOT NULL,email VARCHAR(254) UNIQUE,password_hash VARCHAR(80),otp_secret VARCHAR(128),otp_step BIGINT NOT NULL DEFAULT 0,role VARCHAR(20) NOT NULL CHECK(role IN ('editor','reader','publisher')),status VARCHAR(20) NOT NULL DEFAULT 'active' CHECK(status IN ('active','suspended')));
INSERT INTO app_accounts(id,tenant_id,name,role) VALUES ('editor','A','内容编辑','editor'),('reader','A','内容读者','reader'),('publisher','A','内容发布者','publisher'),('other','B','另一工作区编辑','editor');
CREATE TABLE app_sessions(digest VARCHAR(64) PRIMARY KEY,account_id VARCHAR(32) NOT NULL,kind VARCHAR(16) NOT NULL,expires BIGINT NOT NULL,delivery VARCHAR(160),retry_at BIGINT NOT NULL DEFAULT 0,FOREIGN KEY(account_id) REFERENCES app_accounts(id) ON DELETE CASCADE);
CREATE INDEX account_sessions ON app_sessions(account_id);
CREATE INDEX reset_delivery ON app_sessions(kind,retry_at,expires);
CREATE TABLE app_bookmarks(id VARCHAR(40) PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,owner_id VARCHAR(32) NOT NULL,collection VARCHAR(120) NOT NULL,name VARCHAR(100) NOT NULL,audience VARCHAR(32) NOT NULL,settings TEXT NOT NULL,revision INTEGER NOT NULL DEFAULT 1,default_scope VARCHAR(40),UNIQUE(tenant_id,default_scope,collection),UNIQUE(tenant_id,owner_id,collection,name));
CREATE INDEX bookmark_scope ON app_bookmarks(tenant_id,collection,audience);
CREATE TABLE app_categories(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,name VARCHAR(120) NOT NULL, UNIQUE(tenant_id,name), UNIQUE(id,tenant_id));
CREATE TABLE app_authors(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,name VARCHAR(120) NOT NULL,bio TEXT, UNIQUE(id,tenant_id));
CREATE TABLE app_articles(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,title TEXT NOT NULL CHECK(trim(title)<>''),
 category_id INTEGER,author_id INTEGER,status VARCHAR(20) NOT NULL DEFAULT 'draft',date TEXT,body TEXT, UNIQUE(id,tenant_id),
 FOREIGN KEY(category_id) REFERENCES app_categories(id),FOREIGN KEY(category_id,tenant_id) REFERENCES app_categories(id,tenant_id),FOREIGN KEY(author_id) REFERENCES app_authors(id),FOREIGN KEY(author_id,tenant_id) REFERENCES app_authors(id,tenant_id));
CREATE TABLE app_translations(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,article_id INTEGER NOT NULL,locale VARCHAR(12) NOT NULL CHECK(locale IN ('en','ja','fr','de')),title TEXT NOT NULL CHECK(trim(title)<>''),body TEXT,status VARCHAR(20) NOT NULL DEFAULT 'draft',UNIQUE(tenant_id,article_id,locale),FOREIGN KEY(article_id) REFERENCES app_articles(id) ON DELETE CASCADE,FOREIGN KEY(article_id,tenant_id) REFERENCES app_articles(id,tenant_id) ON DELETE CASCADE);
CREATE TABLE app_translation_history(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,translation_id INTEGER NOT NULL,title TEXT NOT NULL,body TEXT,status VARCHAR(20) NOT NULL,event TEXT NOT NULL,created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP);
CREATE INDEX translation_history ON app_translation_history(tenant_id,translation_id,id);
CREATE TABLE app_versions(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,article_id INTEGER NOT NULL,name VARCHAR(80) NOT NULL CHECK(trim(name)<>''),title TEXT NOT NULL CHECK(trim(title)<>''),body TEXT,base_title TEXT NOT NULL,base_body TEXT,UNIQUE(tenant_id,article_id,name),FOREIGN KEY(article_id) REFERENCES app_articles(id) ON DELETE CASCADE);
CREATE TABLE app_dashboards(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,name VARCHAR(100) NOT NULL CHECK(trim(name)<>''), UNIQUE(id,tenant_id), UNIQUE(tenant_id,name));
CREATE TABLE app_panels(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,dashboard_id INTEGER NOT NULL,title VARCHAR(100) NOT NULL CHECK(trim(title)<>''),source VARCHAR(120) NOT NULL,metric VARCHAR(120) NOT NULL,dimension VARCHAR(120),FOREIGN KEY(dashboard_id) REFERENCES app_dashboards(id) ON DELETE CASCADE,FOREIGN KEY(dashboard_id,tenant_id) REFERENCES app_dashboards(id,tenant_id) ON DELETE CASCADE);
CREATE INDEX panel_board ON app_panels(tenant_id,dashboard_id,id);
CREATE TABLE app_comments(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,article_id INTEGER NOT NULL,author VARCHAR(32) NOT NULL,body TEXT NOT NULL CHECK(length(trim(body)) BETWEEN 1 AND 4000),created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP, FOREIGN KEY(article_id) REFERENCES app_articles(id) ON DELETE CASCADE, FOREIGN KEY(article_id,tenant_id) REFERENCES app_articles(id,tenant_id) ON DELETE CASCADE);
CREATE INDEX comment_thread ON app_comments(tenant_id,article_id,id);
CREATE TABLE app_notifications(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,recipient VARCHAR(32) NOT NULL,article_id INTEGER NOT NULL,subject VARCHAR(40) NOT NULL,state VARCHAR(12) NOT NULL DEFAULT 'unread' CHECK(state IN ('unread','read')),created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP, FOREIGN KEY(article_id) REFERENCES app_articles(id) ON DELETE CASCADE);
CREATE INDEX inbox ON app_notifications(tenant_id,recipient,id);
CREATE TABLE app_folders(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,name VARCHAR(120) NOT NULL CHECK(trim(name)<>''),parent_id INTEGER,UNIQUE(tenant_id,name),UNIQUE(id,tenant_id),FOREIGN KEY(parent_id) REFERENCES app_folders(id),FOREIGN KEY(parent_id,tenant_id) REFERENCES app_folders(id,tenant_id));
CREATE INDEX folder_parent ON app_folders(tenant_id,parent_id,id);
CREATE TABLE app_asset_presets(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,name VARCHAR(120) NOT NULL CHECK(trim(name)<>''),width SMALLINT NOT NULL CHECK(width BETWEEN 1 AND 1024),height SMALLINT NOT NULL CHECK(height BETWEEN 1 AND 1024),fit VARCHAR(12) NOT NULL DEFAULT 'cover' CHECK(fit IN ('cover','contain','inside','fill')),format VARCHAR(8) NOT NULL DEFAULT 'png' CHECK(format IN ('png','jpeg')),quality SMALLINT NOT NULL DEFAULT 85 CHECK(quality BETWEEN 1 AND 100),UNIQUE(tenant_id,name));
CREATE TABLE app_assets(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,name VARCHAR(120) NOT NULL,folder_id INTEGER,preview TEXT,file_data TEXT NOT NULL CHECK(length(file_data)=64 OR (length(file_data)<=` + strconv.Itoa(base64.StdEncoding.EncodedLen(maxFile)+160) + ` AND file_data LIKE 'data:%;base64,%')),file_version VARCHAR(64) NOT NULL,image_flag SMALLINT NOT NULL CHECK(image_flag IN (0,1)),filename_download VARCHAR(255),description TEXT,tags JSON,location VARCHAR(255),mime_type VARCHAR(128) NOT NULL,file_size INT4 NOT NULL,width SMALLINT,height SMALLINT,focal_x SMALLINT NOT NULL DEFAULT 5000 CHECK(focal_x BETWEEN 0 AND 10000),focal_y SMALLINT NOT NULL DEFAULT 5000 CHECK(focal_y BETWEEN 0 AND 10000),uploaded_by VARCHAR(32) NOT NULL,uploaded_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,upload_id VARCHAR(36),UNIQUE(tenant_id,upload_id),UNIQUE(id,tenant_id,image_flag),FOREIGN KEY(tenant_id) REFERENCES app_storage(tenant_id),FOREIGN KEY(folder_id) REFERENCES app_folders(id),FOREIGN KEY(folder_id,tenant_id) REFERENCES app_folders(id,tenant_id));
CREATE TABLE app_products(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,name VARCHAR(120) NOT NULL,category_id INTEGER,price SMALLINT NOT NULL CHECK(price>=0), stock SMALLINT NOT NULL DEFAULT 0 CHECK(stock>=0),asset_id INTEGER,cover_kind SMALLINT NOT NULL DEFAULT 1 CHECK(cover_kind=1),specs JSON,
 FOREIGN KEY(asset_id) REFERENCES app_assets(id),FOREIGN KEY(asset_id,tenant_id,cover_kind) REFERENCES app_assets(id,tenant_id,image_flag),
 FOREIGN KEY(category_id) REFERENCES app_categories(id),FOREIGN KEY(category_id,tenant_id) REFERENCES app_categories(id,tenant_id));
CREATE TABLE app_tags(id INTEGER PRIMARY KEY, tenant_id VARCHAR(20) NOT NULL,name VARCHAR(120) NOT NULL, UNIQUE(tenant_id,name));
CREATE VIEW app_low_stock AS SELECT id,tenant_id,name,stock FROM app_products WHERE stock<20;
CREATE TABLE app_product_tags(product_id INTEGER NOT NULL,tag_id INTEGER NOT NULL,tenant_id VARCHAR(20) NOT NULL, PRIMARY KEY(product_id,tag_id), FOREIGN KEY(product_id) REFERENCES app_products(id) ON DELETE CASCADE, FOREIGN KEY(tag_id) REFERENCES app_tags(id) ON DELETE CASCADE);
INSERT INTO app_tags VALUES(1,'A','手作'),(2,'A','精选'),(3,'B','私藏');
` + shareDDL + `CREATE TABLE app_activity(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,article_id INTEGER NOT NULL,title TEXT NOT NULL,body TEXT,author_id INTEGER,category_id INTEGER,date TEXT,status VARCHAR(20) NOT NULL,event TEXT NOT NULL,created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP);
CREATE TABLE app_events(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,collection VARCHAR(64) NOT NULL,item_id INTEGER NOT NULL,event VARCHAR(10) NOT NULL,label TEXT NOT NULL,created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP);
CREATE INDEX event_page ON app_events(tenant_id,id);
CREATE INDEX event_item ON app_events(tenant_id,collection,item_id,id);
CREATE INDEX article_history ON app_activity(tenant_id,article_id,id);
INSERT INTO app_categories VALUES (1,'A','设计'),(2,'A','旅行'),(3,'A','生活'),(4,'B','摄影');
INSERT INTO app_authors VALUES (1,'A','林安','编辑'),(2,'A','周禾','摄影师'),(3,'A','陈予','撰稿人'),(4,'B','安然','编辑');
CREATE INDEX product_asset ON app_products(asset_id,tenant_id);
INSERT INTO app_products(id,tenant_id,name,category_id,price,stock) VALUES (1,'A','手工茶杯',3,68,42),(2,'A','帆布旅行袋',2,120,16),(3,'B','镜头盖',4,29,20);
INSERT INTO app_articles(id,tenant_id,title,category_id,author_id,status,date) VALUES
(1,'A','一张海报里的城市记忆',1,2,'published','2026-03-02'),
(2,'A','在京都，寻找一家旧书店',2,1,'draft','2026-03-05'),
(3,'A','我们如何整理一万张照片',3,3,'published','2026-03-12'),
(4,'A','留白与秩序：版式设计手记',1,1,'draft','2026-03-18'),
(5,'A','春日餐桌上的四种颜色',3,3,'published','2026-03-20'),
(6,'A','沿着海岸公路向北',2,2,'published','2026-03-24'),
(7,'A','从铅字到屏幕的距离',1,1,'draft','2026-04-02'),
(8,'A','雨天，穿过老城的骑楼',2,2,'published','2026-04-05'),
(9,'A','住进一间有天光的房子',3,3,'published','2026-04-08'),
(10,'A','纸张的触感与印刷的温度',1,1,'draft','2026-04-09'),
(11,'A','给日常物件做一本图鉴',1,2,'published','2026-04-11'),
(12,'A','山野之间的独立建筑',2,3,'draft','2026-04-12'),
(13,'B','第二工作区的摄影展',4,4,'draft','2026-04-12');`
	// 保留历史和执行记录的对象不能在删除后复用自动编号。
	if driver == "sqlite3" {
		for _, src := range eventSources {
			prefix := src.table + "(id INTEGER PRIMARY KEY"
			ddl = strings.Replace(ddl, prefix, prefix+" AUTOINCREMENT", 1)
		}
	}
	if driver == "mysql" {
		// MySQL's default collation can accept spellings the renderer cannot use.
		ddl = strings.NewReplacer(
			"id INTEGER PRIMARY KEY", "id INTEGER PRIMARY KEY AUTO_INCREMENT",
			"payload BLOB", "payload MEDIUMBLOB",
			"file_data TEXT", "file_data MEDIUMTEXT", "preview TEXT", "preview MEDIUMTEXT",
			"CHECK(fit IN", "CHECK(CAST(fit AS BINARY) IN",
			"CHECK(format IN", "CHECK(CAST(format AS BINARY) IN",
		).Replace(ddl)
	}
	if driver == "pgx" {
		ddl += "\nCREATE INDEX app_tags_search ON app_tags USING gin(to_tsvector('pg_catalog.simple'::regconfig,coalesce(name,'')));\n"
		ddl = strings.ReplaceAll(ddl, "payload BLOB", "payload BYTEA")
		ddl = strings.ReplaceAll(ddl, "tags JSON", "tags TEXT[]")
		ddl = strings.ReplaceAll(ddl, "id INTEGER PRIMARY KEY", "id INTEGER GENERATED BY DEFAULT AS IDENTITY (START WITH 100) PRIMARY KEY")
	}
	for stmt := range strings.SplitSeq(ddl, ";\n") {
		if strings.TrimSpace(stmt) == "" {
			continue
		}
		if _, err = tx.Exec(stmt); err != nil {
			return err
		}
	}
	revoke := "DELETE FROM app_sessions WHERE account_id=NEW.id AND NEW.status='suspended'; DELETE FROM app_shares WHERE owner_id=NEW.id AND (NEW.status='suspended' OR NEW.role<>'publisher')"
	trigger := "CREATE TRIGGER revoke_sessions AFTER UPDATE ON app_accounts FOR EACH ROW "
	switch driver {
	case "pgx":
		if _, err = tx.Exec("CREATE FUNCTION revoke_user() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN " + revoke + "; RETURN NEW; END; $$"); err != nil {
			return err
		}
		trigger += "EXECUTE FUNCTION revoke_user()"
	default:
		trigger += "BEGIN " + revoke + "; END"
	}
	if _, err = tx.Exec(trigger); err != nil {
		return err
	}
	for _, history := range eventSources {
		kind := strings.TrimPrefix(history.table, "app_")
		for _, event := range []string{"INSERT", "UPDATE", "DELETE"} {
			suffix := history.table + "_" + event
			row := "NEW"
			if event != "INSERT" {
				row = "OLD"
			}
			current := "NEW"
			if event == "DELETE" {
				current = "OLD"
			}
			insert := "INSERT INTO app_events(tenant_id,collection,item_id,event,label) VALUES(" + current + ".tenant_id,'" + kind + "'," + current + ".id,'" + event + "'," + current + "." + history.display + ")"
			// Charge only the size delta under the tenant row lock. The storage
			// CHECK rolls back both the asset mutation and upload consumption.
			if history.table == "app_assets" {
				delta := map[string]string{"INSERT": "NEW.file_size", "UPDATE": "NEW.file_size-OLD.file_size", "DELETE": "-OLD.file_size"}[event]
				insert += "; UPDATE app_storage SET used_bytes=used_bytes+(" + delta + ") WHERE tenant_id=" + current + ".tenant_id"
				if event == "UPDATE" {
					insert += " AND NEW.file_size<>OLD.file_size"
				}
			}
			if history.log != "" {
				values := row + "." + strings.ReplaceAll(history.cols, ",", ","+row+".")
				insert += "; INSERT INTO " + history.log + "(tenant_id," + history.key + "," + history.cols + ",event) VALUES(" + row + ".tenant_id," + row + ".id," + values + ",'" + event + "')"
			}
			trigger := "CREATE TRIGGER audit_" + suffix + " AFTER " + event + " ON " + history.table + " FOR EACH ROW "
			switch driver {
			case "pgx":
				_, err = tx.Exec("CREATE FUNCTION log_" + suffix + "() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN " + insert + "; RETURN " + row + "; END; $$")
				if err != nil {
					return err
				}
				trigger += "EXECUTE FUNCTION log_" + suffix + "()"
			default:
				trigger += "BEGIN " + insert + "; END"
			}
			if _, err = tx.Exec(trigger); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func authenticate(d catalog.Dialect) engine.Authenticate {
	return func(ctx context.Context, r engine.Runner) (context.Context, error) {
		who, _ := ctx.Value(identity{}).(session)
		if who.share != "" {
			return authenticateShare(ctx, r, d, who.share)
		}
		if who.hash != "" {
			user, err := lookupSession(ctx, r, d, who.hash, "session")
			if err != nil || user.id == "" {
				return nil, err
			}
			who = user
		} else if who.id == "" {
			return ctx, nil
		} else if who.id == "admin" {
			who.tenant, who.role = "A", "admin"
		} else {
			rows, err := r.QueryContext(ctx, "SELECT tenant_id,role FROM app_accounts WHERE status='active' AND id="+d.Bind(1), who.id)
			if err != nil {
				return nil, err
			}
			defer rows.Close()
			if !rows.Next() {
				return nil, rows.Err()
			}
			if err = rows.Scan(&who.tenant, &who.role); err != nil {
				return nil, err
			}
		}
		who.publish = who.role == "publisher" || who.role == "admin"
		who.edit = who.publish || who.role == "editor"
		return context.WithValue(ctx, identity{}, who), nil
	}
}
