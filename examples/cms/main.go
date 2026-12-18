// 本地示例宿主。内容应用只依赖 /graphql，不挂载配置控制台。
package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"log"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/change"
	"gitee.com/ichaly/gql2sql/dialect/mysql"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	"gitee.com/ichaly/gql2sql/dialect/sqlite/extended"
	"gitee.com/ichaly/gql2sql/examples/tree"
	"gitee.com/ichaly/gql2sql/extensions/cms"
	"gitee.com/ichaly/gql2sql/extensions/textfilter"
	"github.com/ettle/strcase"
	mysqldriver "github.com/go-sql-driver/mysql"
	gql "github.com/gql-go/graphql"
	_ "github.com/jackc/pgx/v5/stdlib"
	"golang.org/x/text/language"
)

type session struct {
	defaults                              map[string]map[string]any
	validations                           map[permission][]validation
	permissions                           map[permission]*fieldScope
	read, writes                          bool
	productScope                          map[string]any
	ownComments                           bool
	denied                                map[restriction]bool
	id, tenant, role, roleID, hash, share string
	item                                  int64
	edit, publish, factor                 bool
}
type identity struct{}

// Mutations read identity and versions before writing. Acquire the SQLite
// writer slot at BEGIN so concurrent instances never upgrade stale snapshots.
func sqliteDSN(path string) string {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	return path + sep + "_foreign_keys=on&_txlock=immediate&_stmt_cache_size=16"
}

func sampleDialect(driver string) change.Source {
	switch driver {
	case "mysql":
		return mysql.Dialect{}
	case "pgx":
		return postgres.Dialect{}
	default:
		return extended.Dialect{}
	}
}

var translationSources = map[string]engine.Resource{
	"translationRevision": {Name: "AppTranslationString", Table: "app_translation_strings", Tenant: "tenant_id", Fields: []string{"id", "translation_key", "locale", "text_value"}},
	"languageRevision":    {Name: "AppLanguage", Table: "app_languages", Tenant: "tenant_id", Fields: []string{"id", "code", "name", "direction", "position"}},
}

func translationClock(d change.Source) *change.Clock {
	clock, err := change.New(d, slices.Collect(maps.Values(translationSources))...)
	if err != nil {
		panic(err)
	}
	return clock
}

func validateLanguages(s *engine.Schema) error {
	if s.ReadOnly() {
		return nil
	}
	if err := s.ValidateInput("app_translation_settings", "请选择内容语言的公开字段。", func(_ context.Context, in engine.WriteInput) error {
		for _, key := range []string{"language_field", "language_direction_field"} {
			if value, ok := in.Value(key); ok && value != nil {
				field, _ := value.(string)
				if !slices.Contains(translationSources["languageRevision"].Fields, field) {
					return errors.New("invalid language field")
				}
			}
		}
		return nil
	}); err != nil {
		return err
	}
	return s.ValidateInput("app_languages", "语言标识使用规范的 BCP 47 形式，例如 pt-BR。", func(_ context.Context, in engine.WriteInput) error {
		if value, ok := in.Value("code"); ok {
			code, _ := value.(string)
			tag, err := language.Parse(code)
			if err != nil || len(code) > 35 || tag.String() != code {
				return errors.New("invalid language tag")
			}
		}
		return nil
	})
}

func main() {
	addr := flag.String("addr", "127.0.0.1:18670", "本机监听地址")
	path := flag.String("db", ":memory:", "SQLite 示例数据库")
	upgrade := flag.Bool("upgrade-assets", false, "离线升级 SQLite 示例库的 8 MiB 媒体表")
	flag.Parse()
	driver, dsn := "sqlite3", sqliteDSN(*path)
	switch os.Getenv("CMS_TEST_DRIVER") {
	case "pgx":
		driver, dsn = "pgx", os.Getenv("GQL2SQL_TEST_POSTGRES")
	case "mysql":
		driver, dsn = "mysql", os.Getenv("GQL2SQL_TEST_MYSQL")
	}
	if *upgrade && (driver != "sqlite3" || *path == ":memory:") {
		log.Fatal("请指定已有 SQLite 示例库 -db")
	}
	dialect := sampleDialect(driver)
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
		// The inline data URL can exceed the driver's default 64 MiB.
		cfg.MaxAllowedPacket = 0
		dsn = cfg.FormatDSN()
	}
	connector := driver
	if driver == "sqlite3" {
		connector = extended.Driver
	}
	db, err := sql.Open(connector, dsn)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if *upgrade {
		if err = upgradeAssets(db); err != nil {
			log.Fatal(err)
		}
		return
	}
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
	var provider generation
	if endpoint := os.Getenv("CMS_AI_ENDPOINT"); endpoint != "" {
		model := os.Getenv("CMS_AI_MODEL")
		if os.Getenv("CMS_ADMIN_TOKEN") == "" || model == "" {
			log.Fatal("启用生成任务需配置管理员令牌和模型")
		}
		provider = generation{endpoint: endpoint, key: os.Getenv("CMS_AI_KEY"), model: model}
		if err := provider.register(context.Background(), &cfg, db, dialect); err != nil {
			log.Fatal(err)
		}
	}
	stock, err := registerStockWatch(&cfg, db, dialect, sec.notices)
	if err != nil {
		log.Fatal(err)
	}
	market, err := configuredMarketplace(nil, store)
	if err != nil {
		log.Fatal(err)
	}
	market.installActions(&cfg, dialect)
	var index string
	switch driver {
	case "pgx":
		index = "simple"
	case "sqlite3":
		if err := db.QueryRow("SELECT coalesce((SELECT name FROM sqlite_schema WHERE type='table' AND name='app_tags_search'),'')").Scan(&index); err != nil {
			log.Fatal(err)
		}
	}
	if index != "" {
		cfg.Discovery.Overrides = append(cfg.Discovery.Overrides, engine.Resource{Table: "app_tags", Search: engine.Search{Columns: []string{"name"}, Config: index}})
	}
	if err = registerImports(&cfg, dialect, os.Getenv("CMS_IMPORT_ORIGINS")); err != nil {
		log.Fatal(err)
	}
	e, err := engine.New(context.Background(), db, dialect, cfg)
	if err != nil {
		log.Fatal(err)
	}
	provider.api = e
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
		ctx := context.WithValue(r.Context(), clientKey{}, requestClient(r))
		e.ServeHTTP(w, r.WithContext(context.WithValue(ctx, identity{}, who)))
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
		notices, err := e.WithDocuments(noticeQueries)
		if err != nil {
			log.Fatal(err)
		}
		go sec.deliver(db, dialect)
		go sec.deliverNotifications(db, dialect, notices)
	}
	go stock.run(context.Background(), e)
	server := &http.Server{Addr: *addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	log.Printf("CMS http://%s", *addr)
	log.Fatal(server.ListenAndServe())
}

// Use one registry for the SQL audit triggers and their GraphQL union.
type eventSource struct{ table, display, log, key, cols, resource string }

var eventSources = []eventSource{
	{"app_articles", "title", "app_activity", "article_id", "title,body,author_id,category_id,date,status", "AppArticle"},
	{"app_translations", "title", "app_translation_history", "translation_id", "title,body,status", "AppTranslation"},
	{resource: "AppProduct", table: "app_products", display: "name", cols: "name,category_id,price,stock,asset_id,sort_order"},
	{resource: "AppAsset", table: "app_assets", display: "name", cols: "name,folder_id,filename_download,description,location,mime_type,file_size,width,height,focal_x,focal_y,tags"},
	{resource: "AppAuthor", table: "app_authors", display: "name", cols: "name,bio"}, {resource: "AppCategory", table: "app_categories", display: "name"},
	{resource: "AppTag", table: "app_tags", display: "name"}, {resource: "AppFolder", table: "app_folders", display: "name", cols: "name,parent_id"},
}

var appearances = []string{"auto", "light", "dark"}
var themeKeys = map[string]map[string]engine.JSONKey{"theme_overrides": {
	"light_primary": {Type: gql.String}, "dark_primary": {Type: gql.String},
	"light_background": {Type: gql.String}, "dark_background": {Type: gql.String},
}}
var loginFields = []string{"name", "tagline", "public_note", "default_appearance", "project_color", "project_logo", "public_foreground", "public_background", "public_favicon"}

var publicLogin = func() map[string]bool {
	fields := make(map[string]bool, len(loginFields)+len(themeKeys["theme_overrides"]))
	for _, name := range loginFields {
		fields[strcase.ToCamel(name)] = true
	}
	for name := range themeKeys["theme_overrides"] {
		fields[strcase.ToCamel(name)] = true
	}
	return fields
}()

const siteDDL = `CREATE TABLE app_site_settings(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL UNIQUE,name VARCHAR(120) NOT NULL CHECK(trim(name)<>''),tagline VARCHAR(255),
 login_visibility VARCHAR(10) NOT NULL DEFAULT 'private' CHECK(login_visibility IN ('private','public')),default_appearance VARCHAR(8) NOT NULL DEFAULT 'auto' CHECK(default_appearance IN ('auto','light','dark')),
 theme_overrides JSON,public_note TEXT,project_color VARCHAR(7),logo_id INTEGER,
 foreground_id INTEGER,background_id INTEGER,favicon_id INTEGER,image_kind SMALLINT NOT NULL DEFAULT 1 CHECK(image_kind=1),
 FOREIGN KEY(logo_id) REFERENCES app_assets(id),FOREIGN KEY(logo_id,tenant_id,image_kind) REFERENCES app_assets(id,tenant_id,image_flag),
 FOREIGN KEY(foreground_id) REFERENCES app_assets(id),FOREIGN KEY(foreground_id,tenant_id,image_kind) REFERENCES app_assets(id,tenant_id,image_flag),
 FOREIGN KEY(background_id) REFERENCES app_assets(id),FOREIGN KEY(background_id,tenant_id,image_kind) REFERENCES app_assets(id,tenant_id,image_flag),
 FOREIGN KEY(favicon_id) REFERENCES app_assets(id),FOREIGN KEY(favicon_id,tenant_id,image_kind) REFERENCES app_assets(id,tenant_id,image_flag));
CREATE VIEW app_login_projects AS SELECT s.id,s.tenant_id,s.name,s.tagline,s.public_note,s.default_appearance,s.theme_overrides,s.project_color,
 l.preview AS project_logo,f.preview AS public_foreground,b.preview AS public_background,i.preview AS public_favicon
 FROM app_site_settings s
 LEFT JOIN app_assets l ON l.id=s.logo_id AND l.tenant_id=s.tenant_id AND l.image_flag=1
 LEFT JOIN app_assets f ON f.id=s.foreground_id AND f.tenant_id=s.tenant_id AND f.image_flag=1
 LEFT JOIN app_assets b ON b.id=s.background_id AND b.tenant_id=s.tenant_id AND b.image_flag=1
 LEFT JOIN app_assets i ON i.id=s.favicon_id AND i.tenant_id=s.tenant_id AND i.image_flag=1
 WHERE s.login_visibility='public';
INSERT INTO app_site_settings(id,tenant_id,name) VALUES(1,'A','设计手记'),(2,'B','摄影手记');
`

func config(d change.Source, sec security, store *objects) engine.Config {
	articleFields := []string{"title", "body", "author_id", "category_id", "date"}
	translationFields := []string{"title", "body"}
	targets := make(map[string]string, len(eventSources))
	var otherSources engine.OneOf
	for _, src := range eventSources {
		name := strings.TrimPrefix(src.table, "app_")
		targets[name] = src.table
		if name != "products" {
			otherSources = append(otherSources, name)
		}
	}
	title := func(zh, en string) cms.Label { return cms.Label{Zh: zh, En: en} }
	steps := []cms.Transition{
		{Name: "submitReview", From: "draft", To: "review", Zh: "提交审核", En: "Submit for review"},
		{Name: "rejectReview", From: "review", To: "draft", Zh: "驳回", En: "Reject"},
		{Name: "publish", From: "review", To: "published", Zh: "发布", En: "Publish"},
		{Name: "unpublish", From: "published", To: "draft", Zh: "撤回发布", En: "Unpublish"},
	}
	profileColumns := []string{"last_name", "first_name", "title", "location", "description", "avatar_id", "theme_overrides"}
	profile := map[string]bool{}
	for _, column := range profileColumns {
		if keys := themeKeys[column]; keys != nil {
			for key := range keys {
				profile[strcase.ToCamel(key)] = true
			}
		} else {
			profile[strcase.ToCamel(column)] = true
		}
	}
	profileRead := map[string]bool{"id": true, "name": true, "email": true}
	var flowFields map[string][]string
	updates := map[string]bool{"promoteVersion": true, "setProductTags": true, "setDashboardReaders": true, "setDashboardRoles": true}
	translated := slices.Clone(steps)
	for i := range translated {
		translated[i].Name += "Translation"
		updates[steps[i].Name], updates[translated[i].Name] = true, true
	}
	cfg := engine.Config{
		Authenticate:       authenticate(d),
		MutationScope:      activityScope(d),
		StripTablePrefixes: []string{"app_"}, Refresh: time.Second,
		Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			who, _ := ctx.Value(identity{}).(session)
			if who.share != "" {
				if a.Resource == who.share && !a.Custom && (a.Action == "get" || a.Action == "list") {
					return engine.Grant{Tenant: who.tenant, Match: map[string]any{"id": who.item}}, nil
				}
				return engine.Grant{}, unavailable
			}
			if who.id == "" && a.Resource == "AppSiteSetting" {
				return engine.Grant{}, unavailable
			}
			if a.Resource == "AppLoginProject" {
				if who.id != "" || a.Action != "list" || a.Custom || a.Related || len(a.Filters) != 0 || len(a.Measures) != 0 || !a.CoversFields(a.Fields, publicLogin) {
					return engine.Grant{}, unavailable
				}
				return engine.Grant{Tenant: "A"}, nil
			}
			if a.Resource == "AppRegistrationSetting" {
				if who.role == "admin" {
					return engine.Grant{Tenant: who.tenant}, nil
				}
				if a.Action == "get" && !slices.ContainsFunc(a.Reads, func(f string) bool { return f != "enabled" && f != "verify_email" }) {
					return engine.Grant{Tenant: "A"}, nil
				}
				return engine.Grant{}, unavailable
			}
			if a.Custom {
				switch a.Action {
				case "shareInfo", "accessShare", "login", "acceptInvite", "passwordRequest", "passwordReset", "registerUser", "registerUserVerify":
					return engine.Grant{Tenant: "guest"}, nil
				}
			}
			if who.id == "" && (a.Custom || len(who.permissions) == 0) {
				return engine.Grant{}, errors.New("authentication required")
			}
			if a.Custom {
				if fields, ok := flowFields[a.Action]; ok {
					a.Fields = fields
					if who.denies(a, updates) {
						return engine.Grant{}, unavailable
					}
					if !who.read {
						if _, ok := who.permits(a, "read", a.Fields, nil); !ok {
							return engine.Grant{}, unavailable
						}
					}
					return engine.Grant{Tenant: who.tenant}, nil
				}
				switch a.Action {
				case "generateTwoFactorSecret", "enableTwoFactor", "disableTwoFactor", "twoFactorEnabled", "accountPreferences", "setEmailNotifications", "setAccountLanguage", "setAccountAppearance", "setLastPage":
					if who.hash == "" {
						return engine.Grant{}, unavailable
					}
					return engine.Grant{Tenant: who.tenant}, nil
				case "logout", "currentAccount", "refreshSession", "changePassword":
					return engine.Grant{Tenant: who.tenant}, nil
				}
			}
			if source, ok := translationSources[a.Action]; ok {
				// A revision requires the same whole-tenant read as the label snapshot.
				a.Action = "list"
				a.Fields = source.Fields
			}
			if !who.read && len(who.permissions) == 0 || who.denies(a, updates) {
				return engine.Grant{}, engine.ErrFieldDenied
			}
			if a.Resource == "AppEvent" && (!who.publish || who.role != "admin" && slices.ContainsFunc(a.Fields, clientField)) {
				return engine.Grant{}, unavailable
			}
			if a.Resource == "AppStockWatch" || a.Resource == "AppStockEvent" {
				if who.id == "" || who.id == "admin" || !who.read {
					return engine.Grant{}, unavailable
				}
				return engine.Grant{Tenant: who.id}, nil
			}
			if a.Resource == "AppShare" {
				if !who.publish {
					return engine.Grant{}, unavailable
				}
				return engine.Grant{Tenant: who.tenant, Match: map[string]any{"owner_id": who.id}}, nil
			}
			if a.Resource == "AppAccount" && !a.Custom && who.hash != "" && who.role != "admin" {
				switch a.Action {
				case "get", "list", "count", "update":
					// avatar is the allowed relation, not a mapped column. Check its key and every other dependency.
					fields := a.Fields
					if slices.Contains(fields, "avatar") {
						fields = slices.DeleteFunc(slices.Clone(fields), func(f string) bool { return f == "avatar" })
					}
					if !a.CoversFields(fields, profileRead, profile) || !a.CoversFields(a.Inputs, profile) {
						return engine.Grant{}, unavailable
					}
					return engine.Grant{Tenant: who.tenant, Match: map[string]any{"id": who.id}}, nil
				}
			}
			if (a.Resource == "AppRoleChoice" || a.Resource == "AppDashboardReader" || a.Action == "setDashboardReaders" || a.Action == "setDashboardRoles") && !who.edit {
				return engine.Grant{}, unavailable
			}
			if who.role != "admin" {
				switch a.Resource {
				case "AppRole", "AppRestriction", "AppAccount", "AppExtension", "AppFlow", "AppOperation", "AppRun", "AppPolicy", "AppPermission", "AppValidation", "AppFieldDefault", "AppAccountPolicy", "AppRolePolicy", "AppAccessRule":
					return engine.Grant{}, errors.New("administrator required")
				}
			}
			var rows rowSet
			var ok bool
			switch a.Action {
			case "list", "get", "count", "stats", "assetVariant", "assetArchive", "bookmarks", "saveBookmarks", "deleteBookmarks":
				if !who.read {
					if rows, ok = who.permits(a, "read", a.Fields, nil); !ok {
						return engine.Grant{}, engine.ErrFieldDenied
					}
				}
			case "publish", "rejectReview", "unpublish", "publishTranslation", "rejectReviewTranslation", "unpublishTranslation":
				if !who.publish {
					return engine.Grant{}, errors.New("publish denied")
				}
			default:
				if !who.edit {
					if rows, ok = who.permitsWrite(a); !ok {
						return engine.Grant{}, errors.New("read only")
					}
				}
				if (a.Resource == "AppAssetPreset" || a.Resource == "AppTranslationString" || a.Resource == "AppLanguage" || a.Resource == "AppTranslationSetting" || a.Resource == "AppSiteSetting") && who.role != "admin" {
					return engine.Grant{}, errors.New("read only")
				}
			}
			g := engine.Grant{Tenant: who.tenant}
			switch a.Resource {
			case "AppEvent":
				if who.productScope != nil {
					g.MatchAny = []map[string]any{
						{"collection": otherSources},
						{"collection": "products", "category_at_event": who.productScope["category_id"]},
					}
				}
			case "AppProduct", "AppLowStock":
				g.Match = who.productScope
			case "AppDashboardMember", "AppDashboardRole":
				if !who.edit {
					column, id := "account_id", who.id
					if a.Resource == "AppDashboardRole" {
						column, id = "role_id", who.roleID
					}
					if !a.Related || a.Action != "list" || id == "" {
						return engine.Grant{}, unavailable
					}
					g.Match = map[string]any{column: id}
				}
			case "AppDashboard":
				if !who.edit {
					team := map[string]any{"audience": "team"}
					if who.id == "" {
						g.Match = team
					} else {
						g.MatchAny = []map[string]any{team, {"audience": "selected", "id": engine.MemberOf{Field: "readers", ID: who.id}}}
						if who.roleID != "" && who.roleID != "0" {
							g.MatchAny = append(g.MatchAny, map[string]any{"audience": "selected", "id": engine.MemberOf{Field: "recipientRoles", ID: who.roleID}})
						}
					}
				}
			case "AppPanel":
				g.Inherit = !who.edit
			case "AppAsset":
				if a.Action == "update" && slices.Contains(a.Inputs, "upload_id") {
					return engine.Grant{}, errors.New("immutable upload id")
				}
				if a.Action == "create" {
					g.Match = map[string]any{"uploaded_by": who.id}
				}
			case "AppRole":
				if a.Action == "update" && (slices.Contains(a.Inputs, "parent_id") || slices.Contains(a.Inputs, "name")) {
					return engine.Grant{}, unavailable
				}
				if a.Action == "delete" || a.Action == "update" {
					g.Match = map[string]any{"builtin": 0}
				}
			case "AppFolder":
				if a.Action == "update" && slices.Contains(a.Inputs, "parent_id") {
					return engine.Grant{}, errors.New("use moveFolders")
				}
			case "AppTranslation":
				g.Inherit = true
				if a.Action == "update" && (slices.Contains(a.Inputs, "article_id") || slices.Contains(a.Inputs, "locale")) {
					return engine.Grant{}, errors.New("immutable translation identity")
				}
			case "AppComment":
				g.Inherit = true
				if a.Action == "update" && slices.Contains(a.Inputs, "article_id") {
					return engine.Grant{}, errors.New("cannot move comments")
				}
				if who.ownComments || a.Action == "create" || a.Action == "update" || a.Action == "delete" {
					g.Match = map[string]any{"author": who.id}
				}
			case "AppNotification":
				g.Match = map[string]any{"recipient": who.id}
			}
			if rows != nil {
				if a.Resource != "AppProduct" && a.Resource != "AppArticle" && a.Resource != "AppLowStock" {
					return engine.Grant{}, unavailable
				}
				if !rows.apply(a.Action, &g) {
					return engine.Grant{}, unavailable
				}
			}
			if (a.Resource == "AppArticle" || a.Resource == "AppTranslation") && (a.Action == "update" || a.Action == "delete" && !who.publish) {
				if g.Match == nil {
					g.Match = map[string]any{}
				}
				g.Match["status"] = "draft"
			}
			return g, nil
		},
		Discovery: &engine.Discovery{Exclude: []string{"app_public_policies", "app_permissions.category_key", "app_permissions.author_key", "app_actor", "app_item_ids", "app_events.change_data", "app_events.category_at_event", "app_products.cover_kind", "app_assets.image_flag", "app_store", "app_storage", "app_uploads", "app_parts", "app_bookmarks", "app_sessions", "app_accounts.avatar_kind", "app_site_settings.image_kind", "app_notification_mail", "app_notification_receipts", "app_accounts.email_notifications", "app_accounts.ui_language", "app_accounts.ui_appearance", "app_accounts.last_page", "app_accounts.password_hash", "app_accounts.otp_secret", "app_accounts.otp_step"}, Overrides: []engine.Resource{
			{Name: "AppStockEvent", Table: "app_stock_events", Tenant: "owner_ref", Fields: []string{"id", "revision", "delivery_status", "created_at", "seen"}, Operations: []string{"get", "list"}},
			{Name: "AppStockWatch", Table: "app_stock_watches", Tenant: "owner_ref", Fields: []string{"id", "action_hash", "approved_hash", "rejected_hash", "flow_hash", "approved_flow_hash", "rejected_flow_hash", "flow_preview", "state", "failure_count", "retry_at"}, Operations: []string{"get", "list"}},
			{Table: "app_dashboard_readers", View: &engine.View{Key: "id"}, Fields: []string{"id", "name"}},
			{Table: "app_role_choices", View: &engine.View{Key: "id"}, Fields: []string{"id", "name"}},
			{Table: "app_low_stock", View: &engine.View{Key: "id"}, Fields: []string{"id", "name", "stock"}},
			{Table: "app_products", SortField: "sort_order", Search: engine.Search{CrossField: true, Columns: []string{"id", "name", "category_id", "price", "stock", "asset_id", "specs.weight_grams", "specs.material"}}, Conditional: []string{"discounted", "coverDescription"}, Computed: map[string]engine.Computed{
				"coverDescription": {Relation: "asset", Column: "description", Description: "当前可见商品封面的描述。"},
				"stockRank":        {Column: "sumStock", Description: "按分组库存总量降序排名，并列时跳号。", Window: &engine.Window{Function: "rank", Descending: true}},
				"discounted": {Column: "price", Description: "按优惠百分比计算折后价格，四舍五入到整数。", Type: gql.Int, Args: map[string]engine.Parameter{"percent": {Type: gql.Int, Description: "优惠百分比，0 至 100。", Valid: func(v any) bool { n, ok := v.(int); return ok && n >= 0 && n <= 100 }}}, SQL: func(price string, bind func(string) string) string {
					return "ROUND(" + price + "*(100.0-" + bind("percent") + ")/100.0)"
				}},
			}, JSONKeys: map[string]map[string]engine.JSONKey{"specs": {"weight_grams": {Type: gql.Int, Aggregate: true}, "material": {Type: gql.String}, "recyclable": {Type: gql.Boolean}}}},
			{Table: "app_articles", Writable: articleFields, Search: engine.Search{CrossField: true, Columns: []string{"id", "title", "body", "status", "date", "author_id", "category_id"}}},
			{Table: "app_languages", SortField: "position"},
			{Table: "app_login_projects", Name: "AppLoginProject", View: &engine.View{Key: "id"}, Fields: append([]string{"id", "theme_overrides"}, loginFields...), JSONKeys: themeKeys, Operations: []string{"list"}},
			{Table: "app_site_settings", Name: "AppSiteSetting", JSONKeys: themeKeys, Writable: []string{"theme_overrides", "name", "tagline", "login_visibility", "public_note", "default_appearance", "project_color", "logo_id", "foreground_id", "background_id", "favicon_id"}, Operations: []string{"get", "list", "create", "update"}},
			{Table: "app_translation_settings", Writable: []string{"locale", "language_priority", "initial_layout", "language_field", "language_direction_field"}, Operations: []string{"get", "list", "count", "update"}},
			{Table: "app_translations", Writable: append(translationFields, "locale", "article_id")},
			{Table: "app_translation_history", Operations: []string{"get", "list", "count"}},
			{Table: "app_versions", Writable: []string{"title", "body", "name"}, Operations: []string{"get", "list", "update", "delete", "count"}},
			{Table: "app_assets", Arrays: map[string]engine.Array{"tags": {Type: gql.String}}, Writable: []string{"name", "folder_id", "file_data", "upload_id", "filename_download", "description", "tags", "location", "focal_x", "focal_y"}, Presets: []string{"uploaded_by"}, TextInputs: map[string]engine.TextInput{"file_data": store.uploadInput(d)}, Derived: map[string]engine.Derived{"file_data": {Columns: []string{"file_version", "image_flag", "preview", "mime_type", "file_size", "width", "height"}, Compute: fileMetadata}}},
			{Table: "app_comments", Presets: []string{"author"}, Writable: []string{"body", "article_id"}},
			{Table: "app_notifications", Writable: []string{"state", "status"}, Operations: []string{"get", "count", "list", "update", "delete"}},
			{Table: "app_folders", Acyclic: []string{"parent_id"}},
			{Table: "app_roles", Acyclic: []string{"parent_id"}, Writable: []string{"name", "description", "icon", "parent_id"}},
			{Table: "app_accounts", JSONKeys: themeKeys, Writable: slices.Concat([]string{"name", "role", "status"}, profileColumns), Operations: []string{"list", "get", "count", "update"}},
			{Table: "app_events", Loaders: map[string]engine.Loader{"changes": eventChanges(), "operationVisible": operationVisible(d)}, Writable: []string{}, Operations: []string{"list", "get", "count"}, Polymorphic: map[string]engine.Polymorphic{"item": {Kind: "collection", ID: "item_id", Targets: targets}}},
			{Table: "app_activity", Operations: []string{"list", "get", "count"}},
		}},
		Many: []engine.Many{
			{Table: "app_dashboard_members", Tenant: "tenant_id", Set: "setDashboardReaders", From: engine.End{Table: "app_dashboards", Column: "dashboard_id", Field: "readers"}, To: engine.End{Table: "app_dashboard_readers", Column: "account_id", Field: "sharedDashboards"}},
			{Table: "app_dashboard_roles", Tenant: "tenant_id", Set: "setDashboardRoles", From: engine.End{Table: "app_dashboards", Column: "dashboard_id", Field: "recipientRoles"}, To: engine.End{Table: "app_role_choices", Column: "role_id", Field: "sharedDashboards"}},
			{Table: "app_product_tags", Tenant: "tenant_id", Set: "setProductTags", AfterSet: tagActivity(d), From: engine.End{Table: "app_products", Column: "product_id", Field: "tags"}, To: engine.End{Table: "app_tags", Column: "tag_id", Field: "products"}},
		},

		Actions: map[string]engine.Action{},
	}
	collections := map[string]cms.Collection{
		"app_restrictions": restrictionCollection(),
		"app_roles": {Zh: "角色管理", En: "Roles", Display: "name", Fields: map[string]cms.Label{
			"name": {Zh: "角色名称", En: "Role name", Control: "roleName"}, "description": {Zh: "说明", En: "Description", Control: "textarea"}, "icon": title("图标", "Icon"), "parent_id": {Zh: "上级角色", En: "Parent role", Control: "roleParent"}, "builtin": title("内置角色", "Built-in"),
		}},
		"app_versions":          {Zh: "内容版本", En: "Content versions", Display: "name", Fields: map[string]cms.Label{"name": title("版本名称", "Version name"), "title": title("版本标题", "Version title"), "body": {Zh: "版本正文", En: "Version body", Control: "textarea"}, "article_id": {Zh: "原文", En: "Source", Control: "versions"}, "base_title": title("初始标题", "Base title"), "base_body": {Zh: "初始正文", En: "Base body", Control: "textarea"}}},
		"app_role_choices":      {Zh: "指定角色", En: "Selected roles", Display: "name", Fields: map[string]cms.Label{"name": {Zh: "角色名称", En: "Role name", Control: "dashboardRole"}}},
		"app_dashboard_readers": {Zh: "指定读者", En: "Selected readers", Display: "name", Fields: map[string]cms.Label{"name": {Zh: "显示名称", En: "Display name", Control: "dashboardReader"}}},
		"app_dashboards":        {Zh: "仪表盘", En: "Dashboards", Display: "name", Fields: map[string]cms.Label{"name": title("仪表盘名称", "Dashboard name"), "audience": {Zh: "共享范围", En: "Share with", Control: "dashboardAudience", Options: []string{"team", "editors", "selected"}}}},
		"app_panels":            {Zh: "面板", En: "Panels", Display: "title", Fields: map[string]cms.Label{"dashboard_id": {Zh: "仪表盘", En: "Dashboard", Control: "dashboard"}, "title": title("面板标题", "Panel title"), "source": title("数据源", "Source"), "metric": title("指标", "Metric"), "dimension": title("分组", "Group by"), "criteria": title("筛选", "Filter"), "position_x": title("横坐标", "Position X"), "position_y": title("纵坐标", "Position Y"), "width": title("宽度", "Width"), "height": title("高度", "Height")}},
		"app_comments":          {Zh: "评论", En: "Comments", Display: "body", Fields: map[string]cms.Label{"body": {Zh: "评论内容", En: "Comment", Control: "textarea"}, "article_id": {Zh: "文章", En: "Article", Control: "thread"}, "author": {Zh: "评论人", En: "Author", Control: "owner"}, "created_at": title("时间", "Time")}},
		"app_notifications":     {Zh: "通知", En: "Notifications", Actions: []string{"sendNotification"}, Display: "subject", Fields: map[string]cms.Label{"article_id": title("文章", "Article"), "review_run": {Zh: "审批任务", En: "Approval run", Control: "reviewAnchor"}, "comment_id": {Zh: "来源评论", En: "Source comment", Control: "commentAnchor"}, "subject": {Zh: "主题", En: "Subject", Control: "notificationSubject"}, "sender": title("发送人", "Sender"), "message": {Zh: "正文", En: "Message", Control: "textarea"}, "status": {Zh: "通知位置", En: "Location", Control: "inboxStatus", Options: []string{"inbox", "archived"}}, "state": {Zh: "阅读状态", En: "Read status", Options: []string{"unread", "read"}}, "created_at": title("时间", "Time"), "recipient": title("接收人", "Recipient")}},
		"app_accounts":          {Zh: "账号管理", En: "Accounts", Display: "name", Fields: map[string]cms.Label{"name": title("显示名称", "Display name"), "last_name": title("姓", "Last name"), "first_name": title("名", "First name"), "email": {Zh: "邮箱", En: "Email", Control: "accountEmail"}, "avatar_id": {Zh: "头像", En: "Avatar", Control: "imageCover"}, "title": title("职务", "Job title"), "location": title("所在地", "Location"), "description": {Zh: "个人简介", En: "Biography", Control: "textarea"}, "role": {Zh: "角色", En: "Role", Control: "roleChoice"}, "status": {Zh: "账号状态", En: "Account status", Options: []string{"draft", "invited", "unverified", "active", "suspended", "archived"}}}},
		"app_tags":              {Zh: "标签", En: "Tags", Display: "name", Fields: map[string]cms.Label{"name": title("标签名", "Name")}},
		"app_site_settings": {Zh: "站点设置", En: "Site settings", Display: "name", Singleton: true, Fields: map[string]cms.Label{"name": title("站点名称", "Site name"), "tagline": title("站点简介", "Tagline"),
			"theme_overrides.light_primary":    title("浅色主题主色", "Light primary"),
			"theme_overrides.dark_primary":     title("深色主题主色", "Dark primary"),
			"theme_overrides.light_background": title("浅色页面背景", "Light page background"),
			"theme_overrides.dark_background":  title("深色页面背景", "Dark page background"),
			"default_appearance":               {Zh: "登录页外观", En: "Login appearance", Control: "appearance", Options: appearances},
			"login_visibility":                 {Zh: "登录页展示", En: "Login page visibility", Control: "loginVisibility", Options: []string{"private", "public"}},
			"public_note":                      {Zh: "登录提示", En: "Login note", Control: "textarea"},
			"logo_id":                          {Zh: "站点标志", En: "Site logo", Control: "imageCover"},
			"foreground_id":                    {Zh: "登录前景图", En: "Login foreground", Control: "imageCover"},
			"background_id":                    {Zh: "登录背景图", En: "Login background", Control: "imageCover"},
			"favicon_id":                       {Zh: "浏览器图标", En: "Favicon", Control: "imageCover"},
			"project_color":                    title("标志颜色（#RRGGBB）", "Logo color (#RRGGBB)")}},
		"app_translation_settings": {Zh: "翻译设置", En: "Translation settings", Display: "field_name", Fields: map[string]cms.Label{
			"field_name":               title("翻译字段", "Translation field"),
			"locale":                   {Zh: "默认语言", En: "Default language", Control: "defaultLanguage"},
			"language_field":           {Zh: "语言名称字段", En: "Language label field", Control: "languageField", Options: translationSources["languageRevision"].Fields},
			"language_direction_field": {Zh: "书写方向字段", En: "Language direction field", Control: "languageField", Options: translationSources["languageRevision"].Fields},
			"language_priority":        {Zh: "语言优先级", En: "Language priority", Control: "languagePriority", Options: []string{"field", "user"}},
			"initial_layout":           {Zh: "初始布局", En: "Initial layout", Control: "translationLayout", Options: []string{"single", "split"}},
		}},
		"app_languages": {Zh: "内容语言", En: "Content languages", Display: "code", Fields: map[string]cms.Label{
			"position":  title("排序值", "Sort order"),
			"code":      title("语言标识", "Language tag"),
			"name":      title("语言名称", "Language name"),
			"direction": {Zh: "书写方向", En: "Text direction", Control: "textDirection", Options: []string{"auto", "ltr", "rtl"}},
		}},
		"app_translation_strings": {Zh: "系统翻译", En: "Translation strings", Display: "translation_key", Fields: map[string]cms.Label{
			"translation_key": {Zh: "翻译键", En: "Translation key", Control: "translationKey"}, "locale": {Zh: "语言代码", En: "Language code", Control: "translationLocale"}, "text_value": title("译文", "Translated text"),
		}},
		"app_translations": {Zh: "内容翻译", En: "Translations", Display: "title", Transitions: translated, StateField: "status", EditableState: "draft", PublishedValue: "published", History: "app_translation_history", HistoryFields: translationFields, HistoryKey: "translation_id", Fields: map[string]cms.Label{
			"title": title("译文标题", "Translated title"), "body": {Zh: "译文正文", En: "Translated body", Control: "textarea"}, "article_id": {Zh: "原文", En: "Source", Control: "translations"}, "locale": {Zh: "译文语言", En: "Translation language", Control: "locale"}, "status": {Zh: "状态", En: "Status", Options: []string{"draft", "review", "published"}},
		}},
		"app_translation_history": {Zh: "翻译历史", En: "Translation history", Display: "title", Fields: map[string]cms.Label{"title": title("译文标题", "Translated title"), "body": {Zh: "译文正文", En: "Translated body", Control: "textarea"}, "translation_id": title("译文编号", "Translation ID"), "event": title("操作", "Operation"), "created_at": title("时间", "Time"), "status": title("状态", "Status")}},
		"app_articles": {Zh: "文章", En: "Articles", Display: "title", Transitions: steps, AfterTransition: func(ctx context.Context, r engine.Runner, g engine.Grant, step cms.Transition, id any) error {
			return runFlows(ctx, r, d, g.Tenant, step, id, sec.notices)
		}, StateField: "status", EditableState: "draft", PublishedValue: "published", History: "app_activity", HistoryFields: articleFields, HistoryKey: "article_id", Fields: map[string]cms.Label{
			"title": title("文章标题", "Title"), "body": {Zh: "正文", En: "Body", Control: "textarea"}, "category_id": title("分类", "Category"), "author_id": title("作者", "Author"), "date": {Zh: "发布日期", En: "Date", Control: "date"}, "status": {Zh: "状态", En: "Status", Options: []string{"draft", "review", "published"}},
		}},
		"app_recommendations": {Zh: "推荐关系", En: "Recommendations", Display: "note", Fields: map[string]cms.Label{
			"sender_id": title("推荐人", "Referrer"), "recipient_id": title("被推荐人", "Recipient"), "note": title("推荐理由", "Reason"),
		}},
		"app_authors":    {Zh: "作者", En: "Authors", Display: "name", Fields: map[string]cms.Label{"name": title("姓名", "Name"), "bio": {Zh: "介绍", En: "Biography", Control: "textarea"}}},
		"app_categories": {Zh: "分类", En: "Categories", Display: "name", Fields: map[string]cms.Label{"name": title("分类名称", "Category")}},
		"app_low_stock":  {Zh: "补货清单", En: "Low stock", Display: "name", Fields: map[string]cms.Label{"name": title("商品名", "Name"), "stock": title("库存", "Stock")}},
		"app_products":   {Zh: "商品", En: "Products", Display: "name", Fields: map[string]cms.Label{"sort_order": title("排序值", "Sort order"), "coverDescription": title("封面描述", "Cover description"), "specs.weight_grams": title("重量（克）", "Weight (g)"), "specs.material": title("材质", "Material"), "specs.recyclable": title("可回收", "Recyclable"), "name": title("商品名", "Name"), "category_id": title("分类", "Category"), "price": title("价格", "Price"), "stock": title("库存", "Stock"), "asset_id": {Zh: "商品封面", En: "Cover image", Control: "imageCover"}}},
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
		"app_events":   {Zh: "活动记录", En: "Activity", Display: "label", Fields: map[string]cms.Label{"label": title("当时名称", "Recorded name"), "actor": title("操作者", "Actor"), "ip": title("来源地址", "IP address"), "user_agent": title("客户端", "User agent"), "operation_id": title("操作编号", "Operation ID"), "origin": title("请求来源", "Origin"), "event": title("操作", "Operation"), "collection": {Zh: "集合", En: "Collection", Control: "collection"}, "item_id": title("当前记录", "Current item"), "created_at": title("时间", "Time")}},
		"app_activity": {Zh: "文章历史", En: "Article history", Display: "title", Fields: map[string]cms.Label{"article_id": title("文章编号", "Article ID"), "title": title("标题", "Title"), "body": {Zh: "正文", En: "Body", Control: "textarea"}, "author_id": title("作者编号", "Author ID"), "category_id": title("分类编号", "Category ID"), "date": title("发布日期", "Date"), "status": {Zh: "原状态", En: "Source state", Options: []string{"draft", "review", "published"}}, "event": title("操作", "Operation"), "created_at": title("时间", "Time")}},
	}
	for key := range themeKeys["theme_overrides"] {
		path := "theme_overrides." + key
		collections["app_accounts"].Fields[path] = collections["app_site_settings"].Fields[path]
	}
	registerPolicies(&cfg, collections, d)
	registerExtensions(&cfg, collections, d)
	registerVersions(&cfg, d)
	defaults := registerBookmarks(&cfg, d)
	flowFields = registerFlows(&cfg, collections, steps, d, sec.notices)
	registerAccounts(&cfg, d, sec)
	cfg.Actions["sendNotification"] = sendNotification(d, sec.notices)
	registerShares(&cfg, collections, d)
	cfg.Extensions = append(cfg.Extensions, validateRoles, validateLanguages, validateSite, validateContent, commentMentions(d, sec.notices), panelLayout(d), cms.Register(collections, defaults), store.chunks(), serviceHealth(store, sec.publicURL))
	registerFolders(&cfg, d)
	cfg.Actions["moveRoles"] = tree.Move(d, "AppRole", engine.Tree{Table: "app_roles", Key: "id", Parent: "parent_id", Tenant: "tenant_id"})
	registerUploads(&cfg, d)
	store.registerMedia(&cfg, d)
	clock := translationClock(d)
	for action, source := range translationSources {
		cfg.Queries[action] = engine.Action{Resource: source.Name, Description: "当前租户翻译配置的变更版本。", Type: gql.NewNonNull(gql.ID), Run: func(ctx context.Context, r engine.Runner, g engine.Grant, _ map[string]any) (any, error) {
			return clock.Revision(ctx, r, source.Name, g.Tenant)
		}}
	}
	cfg.Queries["currentAccount"] = engine.Action{Resource: "AppAccount", Type: gql.NewNonNull(gql.ID), Run: func(ctx context.Context, _ engine.Runner, _ engine.Grant, _ map[string]any) (any, error) {
		return ctx.Value(identity{}).(session).id, nil
	}}
	return cfg
}

func uuidDefault(driver string) string {
	identity := "uuid()"
	switch driver {
	case "pgx":
		identity = "gen_random_uuid()::text"
	case "sqlite3":
		identity = "lower(hex(randomblob(4))||'-'||hex(randomblob(2))||'-4'||substr(hex(randomblob(2)),2)||'-'||substr('89ab',1+(random() & 3),1)||substr(hex(randomblob(2)),2)||'-'||hex(randomblob(6)))"
	}
	return identity
}

func seed(db *sql.DB, driver string) error {
	existsSQL := "SELECT name FROM sqlite_master WHERE type='table' AND name IN ('app_store','app_registrations') ORDER BY name LIMIT 1"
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
		existsSQL = "SELECT table_name FROM information_schema.tables WHERE table_schema=" + schema + " AND table_name IN ('app_store','app_registrations') ORDER BY table_name LIMIT 1"
	}
	var exists string
	if err := db.QueryRow(existsSQL).Scan(&exists); err != sql.ErrNoRows {
		if exists == "app_registrations" {
			return errors.New("请先迁移旧注册表和账号状态约束")
		}
		if err == nil {
			var id int
			if err := db.QueryRow("SELECT count(category_key)+count(author_key) FROM app_permissions WHERE 1=0").Scan(&id); err != nil {
				return fmt.Errorf("请按分类和作者授权规则迁移策略权限表 app_permissions: %w", err)
			}
			if err := db.QueryRow("SELECT count(a.id)+count(r.id)+count(a.sort)+count(r.sort) FROM app_account_policies a,app_role_policies r WHERE 1=0").Scan(&id); err != nil {
				return fmt.Errorf("请先迁移账号和角色策略关联表的独立主键和排序列: %w", err)
			}
			if err := db.QueryRow("SELECT count(v.owner_kind)+count(r.sort) FROM app_access_rules v, app_public_policies r WHERE 1=0").Scan(&id); err != nil {
				return fmt.Errorf("请先迁移公开访问表、排序列及访问规则视图 app_access_rules: %w", err)
			}
			if err := db.QueryRow("SELECT count(category_id) FROM app_field_defaults WHERE 1=0").Scan(&id); err != nil {
				return fmt.Errorf("请检查新增默认值表 app_field_defaults: %w", err)
			}
			if err := db.QueryRow("SELECT count(sort_order) FROM app_products WHERE 1=0").Scan(&id); err != nil {
				return fmt.Errorf("请先迁移商品排序列 app_products.sort_order: %w", err)
			}
			if err := db.QueryRow("SELECT count(direction)+count(name)+count(position) FROM app_languages WHERE 1=0").Scan(&id); err != nil {
				return fmt.Errorf("请先迁移内容语言 app_languages.direction、app_languages.name 和 app_languages.position: %w", err)
			}
			if err := db.QueryRow("SELECT count(s.name)+count(s.tagline)+count(s.login_visibility)+count(s.default_appearance)+count(p.default_appearance)+count(p.theme_overrides)+count(s.theme_overrides)+count(s.public_note)+count(s.project_color)+count(s.logo_id)+count(p.project_logo)+count(p.public_foreground)+count(p.public_background)+count(p.public_favicon) FROM app_site_settings s,app_login_projects p WHERE 1=0").Scan(&id); err != nil {
				return fmt.Errorf("请先迁移站点设置 app_site_settings: %w", err)
			}
			if err := db.QueryRow("SELECT count(locale)+count(language_field)+count(language_direction_field) FROM app_translation_settings WHERE 1=0").Scan(&id); err != nil {
				return fmt.Errorf("请先迁移翻译设置 app_translation_settings: %w", err)
			}
			if err := db.QueryRow("SELECT count(m.dashboard_id)+count(r.name)+count(g.role_id) FROM app_dashboard_members m JOIN app_dashboard_readers r ON r.id=m.account_id JOIN app_dashboard_roles g ON g.dashboard_id=m.dashboard_id WHERE 1=0").Scan(&id); err != nil {
				return fmt.Errorf("请先迁移仪表盘共享范围、成员表、角色关联表和读者视图: %w", err)
			}
			clock := translationClock(sampleDialect(driver))
			for _, source := range translationSources {
				if _, err := clock.Revision(context.Background(), db, source.Name, "A"); err != nil {
					return fmt.Errorf("请先迁移 %s 并安装变更时钟: %w", source.Table, err)
				}
			}
			if err := db.QueryRow("SELECT id FROM app_registration_settings WHERE id=1 AND tenant_id='A' AND email_filter IS NOT NULL AND (default_role IS NULL OR default_role IN (SELECT name FROM app_roles WHERE tenant_id='A')) AND verify_email IN (0,1)").Scan(&id); err != nil {
				return fmt.Errorf("请检查注册设置表及初始记录: %w", err)
			}
			if err := db.QueryRow("SELECT count(a.theme_overrides)+count(a.ui_appearance)+count(a.email_notifications)+count(m.retry_at)+count(m.message_id)+count(r.payload_hash)+count(r.batch_id) FROM app_notification_mail m JOIN app_accounts a ON a.id=m.account_id JOIN app_notification_receipts r ON r.target_id=m.account_id WHERE 1=0").Scan(&id); err != nil {
				return fmt.Errorf("请先迁移账号外观和邮件偏好、通知投递表、回执表及其触发器: %w", err)
			}
			if err := db.QueryRow("SELECT count(status)+count(sender)+count(message)+count(comment_id)+count(review_run) FROM app_notifications WHERE 1=0").Scan(&id); err != nil {
				return fmt.Errorf("请先迁移通知表 app_notifications 的归档状态、发件人、主题、正文、文章、评论和审批关联: %w", err)
			}
			if err := db.QueryRow("SELECT count(f.tags)+count(f.description)+count(f.location)+count(f.selection_mode)+count(f.targets)+count(f.confirmation)+count(f.entry_step)+count(o.resolve_step)+count(o.reject_step)+count(o.options)+count(o.output_key)+count(r.collection)+count(r.item_id)+count(r.item_ids)+count(r.trace) FROM app_flows f, app_operations o, app_runs r WHERE 1=0").Scan(&id); err != nil {
				return fmt.Errorf("请先迁移流程标签、说明、入口、分支和执行路径: %w", err)
			}
			if err := db.QueryRow("SELECT count(extension_id)+count(version_id)+count(archive_hash)+count(payload) FROM app_extension_packages WHERE 1=0").Scan(&id); err != nil {
				return fmt.Errorf("请先迁移扩展包表 app_extension_packages: %w", err)
			}
			if err := db.QueryRow("SELECT count(id)+count(tenant_id)+count(name)+count(kind)+count(bundle)+count(source)+count(release_tag)+count(enabled)+count(partial_flag)+count(operation_key) FROM app_extensions WHERE 1=0").Scan(&id); err != nil {
				return fmt.Errorf("请先迁移扩展配置表 app_extensions: %w", err)
			}
			if err := db.QueryRow("SELECT count(w.last_data_at)+count(w.absence_at)+count(w.absence_count)+count(e.is_absence)+count(w.failure_count)+count(w.retry_at)+count(w.flow_preview)+count(e.delivery_status) FROM app_stock_watches w,app_stock_events e WHERE 1=0").Scan(&id); err != nil {
				return fmt.Errorf("请先迁移补货提醒和投递表: %w", err)
			}
			if driver == "sqlite3" {
				var ddl string
				if err := db.QueryRow(assetDDL).Scan(&ddl); err != nil {
					return err
				}
				if strings.Contains(ddl, assetCheck(8<<20)) {
					return errors.New("请先备份并使用 -db 指定原库运行 -upgrade-assets")
				}
			}
		}
		return err
	}
	pattern := os.Getenv("CMS_REGISTER_EMAIL_FILTER")
	if pattern == "" {
		pattern = "{}"
	}
	if _, err := textfilter.Compile(pattern); err != nil {
		return err
	}
	role, configured := os.LookupEnv("CMS_REGISTER_ROLE")
	if !configured {
		role = "reader"
	}
	if role != "" && !slices.Contains(roles, role) {
		return errors.New("invalid registration role")
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	ddl := aiDDL + uploadDDL + roleDDL + extensionDDL + flowDDL + `
CREATE TABLE app_folders(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,name VARCHAR(255) NOT NULL CHECK(trim(name)<>''),parent_id INTEGER,UNIQUE(id,tenant_id),FOREIGN KEY(parent_id) REFERENCES app_folders(id),FOREIGN KEY(parent_id,tenant_id) REFERENCES app_folders(id,tenant_id));
CREATE INDEX folder_parent ON app_folders(tenant_id,parent_id,id);
CREATE TABLE app_asset_presets(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,name VARCHAR(120) NOT NULL CHECK(trim(name)<>''),width SMALLINT NOT NULL CHECK(width BETWEEN 1 AND 1024),height SMALLINT NOT NULL CHECK(height BETWEEN 1 AND 1024),fit VARCHAR(12) NOT NULL DEFAULT 'cover' CHECK(fit IN ('cover','contain','inside','fill')),format VARCHAR(8) NOT NULL DEFAULT 'png' CHECK(format IN ('png','jpeg')),quality SMALLINT NOT NULL DEFAULT 85 CHECK(quality BETWEEN 1 AND 100),UNIQUE(tenant_id,name));
CREATE TABLE app_assets(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,name VARCHAR(120) NOT NULL,folder_id INTEGER,preview TEXT,file_data TEXT NOT NULL ` + assetCheck(maxFile) + `,file_version VARCHAR(64) NOT NULL,image_flag SMALLINT NOT NULL CHECK(image_flag IN (0,1)),filename_download VARCHAR(255),description TEXT,tags JSON,location VARCHAR(255),mime_type VARCHAR(128) NOT NULL,file_size INT4 NOT NULL,width SMALLINT,height SMALLINT,focal_x SMALLINT NOT NULL DEFAULT 5000 CHECK(focal_x BETWEEN 0 AND 10000),focal_y SMALLINT NOT NULL DEFAULT 5000 CHECK(focal_y BETWEEN 0 AND 10000),uploaded_by VARCHAR(32) NOT NULL,uploaded_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,upload_id VARCHAR(36),UNIQUE(tenant_id,upload_id),UNIQUE(id,tenant_id,image_flag),FOREIGN KEY(tenant_id) REFERENCES app_storage(tenant_id),FOREIGN KEY(folder_id) REFERENCES app_folders(id),FOREIGN KEY(folder_id,tenant_id) REFERENCES app_folders(id,tenant_id));
CREATE INDEX asset_folder ON app_assets(tenant_id,folder_id,id);
CREATE INDEX asset_uploader ON app_assets(tenant_id,uploaded_by,id);
CREATE INDEX asset_recent ON app_assets(tenant_id,uploaded_at,id);
CREATE TABLE app_registration_settings(id INT PRIMARY KEY CHECK(id=1),tenant_id VARCHAR(20) NOT NULL,enabled SMALLINT NOT NULL CHECK(enabled IN (0,1)),email_filter TEXT NOT NULL,default_role VARCHAR(20),verify_email SMALLINT NOT NULL CHECK(verify_email IN (0,1)),FOREIGN KEY(tenant_id,default_role) REFERENCES app_roles(tenant_id,name));
CREATE TABLE app_accounts(id VARCHAR(32) PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,name VARCHAR(80) NOT NULL,email VARCHAR(254) UNIQUE,last_name VARCHAR(80),first_name VARCHAR(80),title TEXT,location TEXT,description TEXT,avatar_id INTEGER,avatar_kind SMALLINT NOT NULL DEFAULT 1 CHECK(avatar_kind=1),email_notifications BOOLEAN NOT NULL DEFAULT FALSE,last_page VARCHAR(512) NOT NULL DEFAULT '',theme_overrides JSON,ui_appearance VARCHAR(7) NOT NULL DEFAULT 'inherit' CHECK(ui_appearance IN ('inherit','auto','light','dark')),ui_language VARCHAR(5) NOT NULL DEFAULT 'zh-CN' CHECK(ui_language IN ('zh-CN','en-US')),password_hash VARCHAR(80),otp_secret VARCHAR(128),otp_step BIGINT NOT NULL DEFAULT 0,role VARCHAR(20),status VARCHAR(20) NOT NULL DEFAULT 'active',CHECK(status IN ('draft','suspended','archived') OR (status='active' AND (email IS NULL OR password_hash IS NOT NULL)) OR (status='unverified' AND email IS NOT NULL AND password_hash IS NOT NULL) OR (status='invited' AND email IS NOT NULL AND password_hash IS NULL)),UNIQUE(id,tenant_id),FOREIGN KEY(tenant_id,role) REFERENCES app_roles(tenant_id,name),FOREIGN KEY(avatar_id) REFERENCES app_assets(id),FOREIGN KEY(avatar_id,tenant_id,avatar_kind) REFERENCES app_assets(id,tenant_id,image_flag));
` + stockWatchDDL + `CREATE INDEX account_avatar ON app_accounts(avatar_id,tenant_id);
INSERT INTO app_accounts(id,tenant_id,name,role) VALUES ('editor','A','内容编辑','editor'),('reader','A','内容读者','reader'),('publisher','A','内容发布者','publisher'),('other','B','另一工作区编辑','editor');
CREATE TABLE app_sessions(digest VARCHAR(64) PRIMARY KEY,account_id VARCHAR(32) NOT NULL,kind VARCHAR(16) NOT NULL,expires BIGINT NOT NULL,delivery TEXT,retry_at BIGINT NOT NULL DEFAULT 0,FOREIGN KEY(account_id) REFERENCES app_accounts(id) ON DELETE CASCADE);
CREATE INDEX account_sessions ON app_sessions(account_id);
CREATE INDEX reset_delivery ON app_sessions(kind,retry_at,expires);
CREATE TABLE app_bookmarks(id VARCHAR(40) PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,owner_id VARCHAR(32) NOT NULL,collection VARCHAR(120) NOT NULL,name VARCHAR(100) NOT NULL,audience VARCHAR(20) NOT NULL,role VARCHAR(20) GENERATED ALWAYS AS (CASE WHEN audience IN ('private','team') THEN NULL ELSE audience END) STORED,settings TEXT NOT NULL,revision INTEGER NOT NULL DEFAULT 1,default_scope VARCHAR(40),FOREIGN KEY(tenant_id,role) REFERENCES app_roles(tenant_id,name),UNIQUE(tenant_id,default_scope,collection),UNIQUE(tenant_id,owner_id,collection,name));
CREATE INDEX bookmark_scope ON app_bookmarks(tenant_id,collection,audience);
CREATE TABLE app_categories(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,name VARCHAR(120) NOT NULL, UNIQUE(tenant_id,name), UNIQUE(id,tenant_id));
CREATE TABLE app_authors(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,name VARCHAR(120) NOT NULL,bio TEXT, UNIQUE(id,tenant_id));
CREATE TABLE app_recommendations(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,sender_id INTEGER NOT NULL,recipient_id INTEGER NOT NULL,note VARCHAR(255) NOT NULL CHECK(trim(note)<>''),CHECK(sender_id<>recipient_id),
 UNIQUE(tenant_id,sender_id,recipient_id),
 FOREIGN KEY(sender_id) REFERENCES app_authors(id),FOREIGN KEY(sender_id,tenant_id) REFERENCES app_authors(id,tenant_id),
 FOREIGN KEY(recipient_id) REFERENCES app_authors(id),FOREIGN KEY(recipient_id,tenant_id) REFERENCES app_authors(id,tenant_id));
CREATE INDEX recommendations_received ON app_recommendations(tenant_id,recipient_id,id);
` + policyDDL(driver) + validationDDL(driver) + defaultDDL(driver) + restrictionDDL(driver) + `CREATE TABLE app_articles(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,title TEXT NOT NULL CHECK(trim(title)<>''),
 category_id INTEGER,author_id INTEGER,status VARCHAR(20) NOT NULL DEFAULT 'draft',date TEXT,body TEXT, UNIQUE(id,tenant_id),
 FOREIGN KEY(category_id) REFERENCES app_categories(id),FOREIGN KEY(category_id,tenant_id) REFERENCES app_categories(id,tenant_id),FOREIGN KEY(author_id) REFERENCES app_authors(id),FOREIGN KEY(author_id,tenant_id) REFERENCES app_authors(id,tenant_id));
CREATE TABLE app_translation_strings(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,
 translation_key VARCHAR(191) NOT NULL CHECK(trim(translation_key)<>''),locale VARCHAR(35) NOT NULL CHECK(trim(locale)<>''),
 text_value TEXT NOT NULL CHECK(trim(text_value)<>''), UNIQUE(tenant_id,translation_key,locale));
CREATE TABLE app_languages(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,code VARCHAR(35) NOT NULL CHECK(trim(code)<>''),name VARCHAR(120),position INT4,direction VARCHAR(4) NOT NULL DEFAULT 'auto' CHECK(direction IN ('auto','ltr','rtl')),UNIQUE(tenant_id,code));
INSERT INTO app_languages(id,tenant_id,code) VALUES(1,'A','en'),(2,'A','ja'),(3,'A','fr'),(4,'A','de'),(5,'B','en'),(6,'B','ja'),(7,'B','fr'),(8,'B','de');
` + siteDDL + `
CREATE TABLE app_translation_settings(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,field_name VARCHAR(120) NOT NULL,locale VARCHAR(35),
 language_field VARCHAR(32) DEFAULT 'code',language_direction_field VARCHAR(32) DEFAULT 'direction',
 language_priority VARCHAR(5) NOT NULL DEFAULT 'field' CHECK(language_priority IN ('field','user')),
 initial_layout VARCHAR(6) NOT NULL DEFAULT 'single' CHECK(initial_layout IN ('single','split')),
 UNIQUE(tenant_id,field_name),FOREIGN KEY(tenant_id,locale) REFERENCES app_languages(tenant_id,code));
INSERT INTO app_translation_settings(id,tenant_id,field_name,language_priority,initial_layout) VALUES(1,'A','translations.articleId','user','split'),(2,'B','translations.articleId','field','single');
CREATE TABLE app_translations(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,article_id INTEGER NOT NULL,locale VARCHAR(35) NOT NULL,title TEXT NOT NULL CHECK(trim(title)<>''),body TEXT,status VARCHAR(20) NOT NULL DEFAULT 'draft',UNIQUE(tenant_id,article_id,locale),FOREIGN KEY(tenant_id,locale) REFERENCES app_languages(tenant_id,code),FOREIGN KEY(article_id) REFERENCES app_articles(id) ON DELETE CASCADE,FOREIGN KEY(article_id,tenant_id) REFERENCES app_articles(id,tenant_id) ON DELETE CASCADE);
CREATE TABLE app_translation_history(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,translation_id INTEGER NOT NULL,title TEXT NOT NULL,body TEXT,status VARCHAR(20) NOT NULL,event TEXT NOT NULL,created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP);
CREATE INDEX translation_history ON app_translation_history(tenant_id,translation_id,id);
CREATE TABLE app_versions(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,article_id INTEGER NOT NULL,name VARCHAR(80) NOT NULL CHECK(trim(name)<>''),title TEXT NOT NULL CHECK(trim(title)<>''),body TEXT,base_title TEXT NOT NULL,base_body TEXT,UNIQUE(tenant_id,article_id,name),FOREIGN KEY(article_id) REFERENCES app_articles(id) ON DELETE CASCADE);
CREATE TABLE app_dashboards(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,audience VARCHAR(12) NOT NULL DEFAULT 'team' CHECK(audience IN ('team','editors','selected')),name VARCHAR(100) NOT NULL CHECK(trim(name)<>''), UNIQUE(id,tenant_id), UNIQUE(tenant_id,name));
CREATE TABLE app_dashboard_members(tenant_id VARCHAR(20) NOT NULL,dashboard_id INTEGER NOT NULL,account_id VARCHAR(32) NOT NULL, PRIMARY KEY(tenant_id,dashboard_id,account_id), FOREIGN KEY(dashboard_id,tenant_id) REFERENCES app_dashboards(id,tenant_id) ON DELETE CASCADE, FOREIGN KEY(account_id,tenant_id) REFERENCES app_accounts(id,tenant_id) ON DELETE CASCADE);
CREATE INDEX dashboard_members_by_account ON app_dashboard_members(tenant_id,account_id,dashboard_id);
CREATE TABLE app_dashboard_roles(tenant_id VARCHAR(20) NOT NULL,dashboard_id INTEGER NOT NULL,role_id INTEGER NOT NULL, PRIMARY KEY(tenant_id,dashboard_id,role_id), FOREIGN KEY(dashboard_id,tenant_id) REFERENCES app_dashboards(id,tenant_id) ON DELETE CASCADE, FOREIGN KEY(role_id,tenant_id) REFERENCES app_roles(id,tenant_id) ON DELETE CASCADE);
CREATE INDEX dashboard_roles_by_role ON app_dashboard_roles(tenant_id,role_id,dashboard_id);
CREATE TABLE app_panels(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,dashboard_id INTEGER NOT NULL,title VARCHAR(100) NOT NULL CHECK(trim(title)<>''),source VARCHAR(120) NOT NULL,metric VARCHAR(120) NOT NULL,dimension VARCHAR(120),criteria JSON,position_x SMALLINT,position_y SMALLINT,width SMALLINT,height SMALLINT,
CHECK((position_x IS NULL AND position_y IS NULL AND width IS NULL AND height IS NULL) OR (position_x IS NOT NULL AND position_y IS NOT NULL AND width IS NOT NULL AND height IS NOT NULL AND position_x>=0 AND position_y BETWEEN 0 AND 30000 AND width BETWEEN 3 AND 12 AND position_x+width<=12 AND height BETWEEN 3 AND 30)),
FOREIGN KEY(dashboard_id) REFERENCES app_dashboards(id) ON DELETE CASCADE,FOREIGN KEY(dashboard_id,tenant_id) REFERENCES app_dashboards(id,tenant_id) ON DELETE CASCADE);
CREATE INDEX panel_board ON app_panels(tenant_id,dashboard_id,id);
CREATE TABLE app_comments(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,article_id INTEGER NOT NULL,author VARCHAR(32) NOT NULL,body TEXT NOT NULL CHECK(length(trim(body)) BETWEEN 1 AND 4000),created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP, FOREIGN KEY(article_id) REFERENCES app_articles(id) ON DELETE CASCADE, FOREIGN KEY(article_id,tenant_id) REFERENCES app_articles(id,tenant_id) ON DELETE CASCADE);
CREATE INDEX comment_thread ON app_comments(tenant_id,article_id,id);
CREATE TABLE app_notifications(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,recipient VARCHAR(32) NOT NULL,article_id INTEGER,comment_id INTEGER,review_run VARCHAR(40),sender VARCHAR(32),subject VARCHAR(120) NOT NULL,message TEXT,status VARCHAR(12) NOT NULL DEFAULT 'inbox' CHECK(status IN ('inbox','archived')),state VARCHAR(12) NOT NULL DEFAULT 'unread' CHECK(state IN ('unread','read')),created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP, FOREIGN KEY(article_id) REFERENCES app_articles(id) ON DELETE CASCADE,FOREIGN KEY(comment_id) REFERENCES app_comments(id) ON DELETE SET NULL);
CREATE INDEX notification_review ON app_notifications(review_run);
CREATE INDEX notification_comment ON app_notifications(comment_id);
CREATE INDEX inbox ON app_notifications(tenant_id,recipient,status,id);
CREATE TABLE app_notification_mail(notification_id INT PRIMARY KEY,message_id VARCHAR(36) NOT NULL DEFAULT (` + uuidDefault(driver) + `),account_id VARCHAR(32) NOT NULL,retry_at BIGINT NOT NULL DEFAULT 0,FOREIGN KEY(notification_id) REFERENCES app_notifications(id) ON DELETE CASCADE,FOREIGN KEY(account_id) REFERENCES app_accounts(id) ON DELETE CASCADE);
CREATE TABLE app_notification_receipts(event_id VARCHAR(64) NOT NULL,target_id VARCHAR(32) NOT NULL,payload_hash VARCHAR(64) NOT NULL,batch_id VARCHAR(32) NOT NULL,PRIMARY KEY(event_id,target_id));
CREATE INDEX notification_due ON app_notification_mail(retry_at,notification_id);
CREATE INDEX notification_account ON app_notification_mail(account_id);
CREATE TABLE app_products(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,name VARCHAR(120) NOT NULL,category_id INTEGER,price SMALLINT NOT NULL CHECK(price>=0), stock SMALLINT NOT NULL DEFAULT 0 CHECK(stock>=0),sort_order INT4,asset_id INTEGER,cover_kind SMALLINT NOT NULL DEFAULT 1 CHECK(cover_kind=1),specs JSON,
 FOREIGN KEY(asset_id) REFERENCES app_assets(id),FOREIGN KEY(asset_id,tenant_id,cover_kind) REFERENCES app_assets(id,tenant_id,image_flag),
 FOREIGN KEY(category_id) REFERENCES app_categories(id),FOREIGN KEY(category_id,tenant_id) REFERENCES app_categories(id,tenant_id));
CREATE TABLE app_tags(id INTEGER PRIMARY KEY, tenant_id VARCHAR(20) NOT NULL,name VARCHAR(120) NOT NULL, UNIQUE(tenant_id,name));
CREATE VIEW app_dashboard_readers AS SELECT id,tenant_id,name FROM app_accounts;
CREATE VIEW app_role_choices AS SELECT id,tenant_id,name FROM app_roles;
CREATE VIEW app_low_stock AS SELECT id,tenant_id,name,stock,category_id FROM app_products WHERE stock<20;
CREATE TABLE app_product_tags(product_id INTEGER NOT NULL,tag_id INTEGER NOT NULL,tenant_id VARCHAR(20) NOT NULL, PRIMARY KEY(product_id,tag_id), FOREIGN KEY(product_id) REFERENCES app_products(id) ON DELETE CASCADE, FOREIGN KEY(tag_id) REFERENCES app_tags(id) ON DELETE CASCADE);
CREATE INDEX product_tags_by_tag ON app_product_tags(tag_id,tenant_id,product_id);
INSERT INTO app_tags VALUES(1,'A','手作'),(2,'A','精选'),(3,'B','私藏');
` + shareDDL + `CREATE TABLE app_activity(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,article_id INTEGER NOT NULL,title TEXT NOT NULL,body TEXT,author_id INTEGER,category_id INTEGER,date TEXT,status VARCHAR(20) NOT NULL,event TEXT NOT NULL,created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP);
CREATE TABLE app_item_ids(collection VARCHAR(64) NOT NULL,item_id INTEGER NOT NULL,PRIMARY KEY(collection,item_id));
CREATE TABLE app_actor(slot BIGINT PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,actor VARCHAR(32) NOT NULL,ip VARCHAR(64),user_agent VARCHAR(512),origin VARCHAR(512),operation_id VARCHAR(36) NOT NULL);
CREATE TABLE app_events(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,collection VARCHAR(64) NOT NULL,item_id INTEGER NOT NULL,event VARCHAR(10) NOT NULL,label TEXT NOT NULL,change_data TEXT,actor VARCHAR(32),ip VARCHAR(64),user_agent VARCHAR(512),origin VARCHAR(512),operation_id VARCHAR(36),category_at_event INTEGER,created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP);
CREATE INDEX event_operation ON app_events(tenant_id,operation_id,collection,item_id,id);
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
		for _, table := range []string{"app_comments", "app_notifications"} {
			prefix := table + "(id INTEGER PRIMARY KEY"
			ddl = strings.Replace(ddl, prefix, prefix+" AUTOINCREMENT", 1)
		}
		for _, src := range eventSources {
			prefix := src.table + "(id INTEGER PRIMARY KEY"
			ddl = strings.Replace(ddl, prefix, prefix+" AUTOINCREMENT", 1)
		}
	}
	if driver == "mysql" {
		// MySQL's default collation can accept spellings the renderer cannot use.
		ddl = strings.NewReplacer(
			"language_priority VARCHAR(5)", "language_priority VARCHAR(5) CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin",
			"initial_layout VARCHAR(6)", "initial_layout VARCHAR(6) CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin",
			"direction VARCHAR(4)", "direction VARCHAR(4) CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin",
			"code VARCHAR(35)", "code VARCHAR(35) CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin",
			"locale VARCHAR(35)", "locale VARCHAR(35) CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin",
			"audience VARCHAR(20)", "audience VARCHAR(20) CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin",
			"default_scope VARCHAR(40)", "default_scope VARCHAR(40) CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin",
			"output_key VARCHAR(64)", "output_key VARCHAR(64) CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin",
			"operation_key VARCHAR(100)", "operation_key VARCHAR(100) CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin",
			"kind VARCHAR(100)", "kind VARCHAR(100) CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin",
			"role VARCHAR(20)", "role VARCHAR(20) CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin",
			"name VARCHAR(20) NOT NULL,description TEXT,icon", "name VARCHAR(20) CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin NOT NULL,description TEXT,icon",
			"id INTEGER PRIMARY KEY", "id INTEGER PRIMARY KEY AUTO_INCREMENT",
			"email_filter TEXT", "email_filter TEXT CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin",
			"payload BLOB", "payload MEDIUMBLOB", "change_data TEXT", "change_data LONGTEXT",
			"file_data TEXT", "file_data LONGTEXT", "preview TEXT", "preview MEDIUMTEXT",
			"CHECK(fit IN", "CHECK(CAST(fit AS BINARY) IN",
			"CHECK(format IN", "CHECK(CAST(format AS BINARY) IN",
		).Replace(ddl)
	}
	if driver == "pgx" {
		ddl += "\nCREATE INDEX app_tags_search ON app_tags USING gin(to_tsvector('pg_catalog.simple'::regconfig,coalesce(name,'')));\n"
		ddl = strings.ReplaceAll(ddl, "payload BLOB", "payload BYTEA")
		ddl = strings.ReplaceAll(ddl, "targets JSON", "targets TEXT[]")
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
	clock := translationClock(sampleDialect(driver))
	for _, source := range translationSources {
		migration, err := clock.Migration(source.Name)
		if err != nil {
			return err
		}
		for _, stmt := range migration {
			if _, err = tx.Exec(stmt); err != nil {
				return err
			}
		}
	}
	params := "?,NULLIF(?,'')"
	if driver == "pgx" {
		params = "$1,NULLIF($2,'')"
	}
	if _, err = tx.Exec("INSERT INTO app_registration_settings VALUES(1,'A',1,"+params+",1)", pattern, role); err != nil {
		return err
	}
	if driver == "sqlite3" {
		var fts bool
		if err := tx.QueryRow("SELECT sqlite_compileoption_used('ENABLE_FTS5')").Scan(&fts); err != nil {
			return err
		}
		if fts {
			if _, err := tx.Exec(`CREATE VIRTUAL TABLE app_tags_search USING fts5(name,content='app_tags',content_rowid='id');
INSERT INTO app_tags_search(app_tags_search) VALUES('rebuild');`); err != nil {
				return err
			}
			const add = "INSERT INTO app_tags_search(rowid,name) VALUES(NEW.id,NEW.name)"
			const remove = "INSERT INTO app_tags_search(app_tags_search,rowid,name) VALUES('delete',OLD.id,OLD.name)"
			for event, body := range map[string]string{"INSERT": add, "DELETE": remove, "UPDATE": remove + "; " + add} {
				if err := installTrigger(tx, driver, "tags_search_"+event, "app_tags", "AFTER", event, "", body); err != nil {
					return err
				}
			}
		}
	}
	revoke := "DELETE FROM app_sessions WHERE account_id=NEW.id AND (NEW.status<>'active' OR kind IN ('invite','register')); DELETE FROM app_shares WHERE owner_id=NEW.id AND (NEW.status<>'active' OR COALESCE(NEW.role,'')<>'publisher')"
	if err := installTrigger(tx, driver, "settle_review", "__gql2sql_ai_runs", "AFTER", "UPDATE", "OLD.state IN ('asking','held') AND NEW.state<>OLD.state", "UPDATE app_notifications SET state='read' WHERE review_run=OLD.id AND state='unread'"); err != nil {
		return err
	}
	if err := installTrigger(tx, driver, "queue_notification", "app_notifications", "AFTER", "INSERT", "", queueNotification); err != nil {
		return err
	}
	if err := installTrigger(tx, driver, "cancel_notification", "app_accounts", "AFTER", "UPDATE", cancelNotification, "DELETE FROM app_notification_mail WHERE account_id=NEW.id"); err != nil {
		return err
	}
	if err := installTrigger(tx, driver, "revoke_sessions", "app_accounts", "AFTER", "UPDATE", "COALESCE(NEW.role,'')<>COALESCE(OLD.role,'') OR NEW.status<>OLD.status", revoke); err != nil {
		return err
	}
	for _, event := range []string{"INSERT", "UPDATE", "DELETE"} {
		external := "NOT EXISTS (SELECT 1 FROM app_actor WHERE slot=" + actorSlot(driver) + ")"
		if err := installTrigger(tx, driver, "audit_product_tags_"+event, "app_product_tags", "AFTER", event, external, externalTagChange(driver, event)); err != nil {
			return err
		}
	}
	for _, history := range eventSources {
		kind := strings.TrimPrefix(history.table, "app_")
		// Activity links outlive their targets. Reserve seeded and new IDs
		// transactionally, including explicit imports and cascading deletes.
		reserve := "INSERT INTO app_item_ids(collection,item_id) "
		if _, err = tx.Exec(reserve + "SELECT '" + kind + "',id FROM " + history.table); err != nil {
			return err
		}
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
			category := "NULL"
			if history.table == "app_products" {
				category = current + ".category_id"
			}
			insert := eventInsert + current + ".tenant_id,'" + kind + "'," + current + ".id,'" + event + "'," + current + "." + history.display + "," + category + eventClient + history.snapshot(driver, event, kind) + " FROM (SELECT 1 AS n) AS base LEFT JOIN app_actor a ON a.slot=" + actorSlot(driver) + " AND a.tenant_id=" + current + ".tenant_id"
			if event == "INSERT" {
				insert = reserve + "VALUES('" + kind + "',NEW.id); " + insert
			}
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
			timing := "AFTER"
			if event == "DELETE" && (kind == "products" || kind == "tags") {
				timing = "BEFORE"
			}
			if err := installTrigger(tx, driver, "audit_"+suffix, history.table, timing, event, "", insert); err != nil {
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
			user, err := lookupSession(ctx, r, d, who.hash)
			if err != nil || user.id == "" {
				return nil, err
			}
			who = user
		} else if who.id == "" {
			visitor, err := policySession(ctx, r, `SELECT NULL AS id,'A' AS tenant_id,NULL AS role,0 AS factor`)
			if err != nil {
				return nil, err
			}
			who = visitor
		} else if who.id == "admin" {
			who.tenant, who.role, who.publish = "A", "admin", true
		} else {
			user, err := account(ctx, r, "", "a.id="+d.Bind(1), who.id)
			if err != nil || user.id == "" {
				return nil, err
			}
			who = user
		}
		return who.context(ctx), nil
	}
}
func (my session) context(ctx context.Context) context.Context {
	my.edit = my.publish || my.edit
	my.read = my.edit || my.read
	return context.WithValue(ctx, identity{}, my)
}
