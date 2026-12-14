// 本地示例宿主。内容应用只依赖 /graphql，不挂载配置控制台。
package main

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/mysql"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	_ "github.com/go-sql-driver/mysql"
	gql "github.com/gql-go/graphql"
	_ "github.com/jackc/pgx/v5/stdlib"
	_ "github.com/mattn/go-sqlite3"
)

type session struct {
	tenant        string
	edit, publish bool
}
type identity struct{}

func main() {
	addr := flag.String("addr", "127.0.0.1:18670", "本机监听地址")
	path := flag.String("db", ":memory:", "SQLite 示例数据库")
	flag.Parse()
	var dialect catalog.Dialect = sqlite.Dialect{}
	driver, dsn := "sqlite3", *path
	switch os.Getenv("CMS_TEST_DRIVER") {
	case "pgx":
		driver, dsn, dialect = "pgx", os.Getenv("GQL2SQL_TEST_POSTGRES"), postgres.Dialect{}
	case "mysql":
		driver, dsn, dialect = "mysql", os.Getenv("GQL2SQL_TEST_MYSQL"), mysql.Dialect{}
	}
	if dsn == "" {
		log.Fatal("missing test database")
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
	e, err := engine.New(context.Background(), db, dialect, config(dialect))
	if err != nil {
		log.Fatal(err)
	}
	editor, reader, other := os.Getenv("CMS_EDITOR_TOKEN"), os.Getenv("CMS_READER_TOKEN"), os.Getenv("CMS_OTHER_TOKEN")
	publisher := os.Getenv("CMS_PUBLISHER_TOKEN")
	mux := http.NewServeMux()
	mux.HandleFunc("/graphql", func(w http.ResponseWriter, r *http.Request) {
		// 无令牌模式只用于回环地址上的示例。配置后必须提供宿主授权的凭证。
		who := session{"A", true, true}
		if publisher != "" || editor != "" || reader != "" || other != "" {
			token, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			match := func(want string) bool {
				return bearer && want != "" && subtle.ConstantTimeCompare([]byte(token), []byte(want)) == 1
			}
			who.publish = false
			switch {
			case match(publisher):
				who.publish = true
			case match(editor):
			case match(reader):
				who.edit = false
			case match(other):
				who.tenant = "B"
			default:
				http.Error(w, "Unauthorized", 401)
				return
			}
		}
		e.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), identity{}, who)))
	})
	mux.Handle("/", http.FileServer(http.Dir("cms/dist")))
	if !strings.HasPrefix(*addr, "127.0.0.1:") {
		log.Fatal("示例仅允许本机访问")
	}
	server := &http.Server{Addr: *addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	log.Printf("CMS http://%s", *addr)
	log.Fatal(server.ListenAndServe())
}

func config(d catalog.Dialect) engine.Config {
	title := func(zh, en string) engine.CMSLabel { return engine.CMSLabel{Zh: zh, En: en} }
	return engine.Config{
		StripTablePrefixes: []string{"app_"}, Refresh: time.Second,
		Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			who, _ := ctx.Value(identity{}).(session)
			switch a.Action {
			case "list", "get", "count", "stats":
			case "publish":
				if !who.publish {
					return engine.Grant{}, errors.New("publish denied")
				}
			default:
				if !who.edit {
					return engine.Grant{}, errors.New("read only")
				}
			}
			return engine.Grant{Tenant: who.tenant}, nil
		},
		Discovery: &engine.Discovery{Overrides: []engine.Resource{
			{Table: "app_articles", Writable: []string{"title", "title_en", "body", "author_id", "category_id", "date"}},
			{Table: "app_activity", Operations: []string{"list", "get", "count"}},
		}},
		Many: []engine.Many{{Table: "app_product_tags", Tenant: "tenant_id", Set: "setProductTags", From: engine.End{Table: "app_products", Column: "product_id", Field: "tags"}, To: engine.End{Table: "app_tags", Column: "tag_id", Field: "products"}}},
		CMS: map[string]engine.CMSCollection{
			"app_tags": {Zh: "标签", En: "Tags", Display: "name", Fields: map[string]engine.CMSLabel{"name": title("标签名", "Name")}},
			"app_articles": {Zh: "文章", En: "Articles", Display: "title", Publish: "publish", PublishField: "status", PublishedValue: "published", History: "app_activity", HistoryKey: "article_id", Fields: map[string]engine.CMSLabel{
				"title": title("文章标题", "Title"), "title_en": title("英文标题", "English title"), "body": {Zh: "正文", En: "Body", Control: "textarea"}, "category_id": title("分类", "Category"), "author_id": title("作者", "Author"), "date": {Zh: "发布日期", En: "Date", Control: "date"}, "status": {Zh: "状态", En: "Status", Options: []string{"draft", "published"}},
			}},
			"app_authors":    {Zh: "作者", En: "Authors", Display: "name", Fields: map[string]engine.CMSLabel{"name": title("姓名", "Name"), "bio": {Zh: "介绍", En: "Biography", Control: "textarea"}}},
			"app_categories": {Zh: "分类", En: "Categories", Display: "name", Fields: map[string]engine.CMSLabel{"name": title("分类名称", "Category")}},
			"app_products":   {Zh: "商品", En: "Products", Display: "name", Fields: map[string]engine.CMSLabel{"name": title("商品名", "Name"), "category_id": title("分类", "Category"), "price": title("价格", "Price"), "stock": title("库存", "Stock")}},
			"app_assets":     {Zh: "媒体库", En: "Media", Display: "name", Fields: map[string]engine.CMSLabel{"name": title("名称", "Name"), "image": {Zh: "图片", En: "Image", Control: "image"}}},
			"app_activity":   {Zh: "活动记录", En: "Activity", Display: "title", Fields: map[string]engine.CMSLabel{"article_id": title("文章编号", "Article ID"), "title": title("标题", "Title"), "body": {Zh: "正文", En: "Body", Control: "textarea"}, "title_en": title("英文标题", "English title"), "author_id": title("作者编号", "Author ID"), "category_id": title("分类编号", "Category ID"), "date": title("发布日期", "Date"), "event": title("操作", "Operation"), "created_at": title("时间", "Time")}},
		},
		Actions: map[string]engine.Action{"publish": {Resource: "AppArticle", Type: gql.Boolean, Args: gql.FieldConfigArgument{"id": {Type: gql.NewNonNull(gql.ID)}}, Run: func(ctx context.Context, r engine.Runner, g engine.Grant, args map[string]any) (any, error) {
			result, err := r.ExecContext(ctx, "UPDATE app_articles SET status='published' WHERE id="+d.Bind(1)+" AND tenant_id="+d.Bind(2)+" AND status='draft'", args["id"], g.Tenant)
			if err != nil {
				return nil, err
			}
			n, err := result.RowsAffected()
			if err != nil || n != 1 {
				return nil, errors.New("not a visible draft")
			}
			return true, nil
		}}},
	}
}

func seed(db *sql.DB, driver string) error {
	if driver == "sqlite3" {
		_, err := db.Exec("PRAGMA foreign_keys=ON")
		if err != nil {
			return err
		}
		var exists int
		if err = db.QueryRow("SELECT count(*) FROM sqlite_master WHERE name='app_articles'").Scan(&exists); err != nil || exists != 0 {
			return err
		}
	} else {
		var name string
		q := "SELECT DATABASE()"
		if driver == "pgx" {
			q = "SELECT current_database()"
		}
		if err := db.QueryRow(q).Scan(&name); err != nil || name != "cms_e2e" {
			return errors.New("expected empty cms_e2e test database")
		}
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	ddl := `
CREATE TABLE app_categories(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,name VARCHAR(120) NOT NULL, UNIQUE(tenant_id,name), UNIQUE(id,tenant_id));
CREATE TABLE app_authors(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,name VARCHAR(120) NOT NULL,bio TEXT, UNIQUE(id,tenant_id));
CREATE TABLE app_articles(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,title TEXT NOT NULL CHECK(trim(title)<>''),title_en TEXT,
 category_id INTEGER,author_id INTEGER,status VARCHAR(20) NOT NULL DEFAULT 'draft',date TEXT,body TEXT,
 FOREIGN KEY(category_id) REFERENCES app_categories(id),FOREIGN KEY(category_id,tenant_id) REFERENCES app_categories(id,tenant_id),FOREIGN KEY(author_id) REFERENCES app_authors(id),FOREIGN KEY(author_id,tenant_id) REFERENCES app_authors(id,tenant_id));
CREATE TABLE app_products(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,name VARCHAR(120) NOT NULL,category_id INTEGER,price SMALLINT NOT NULL CHECK(price>=0), stock SMALLINT NOT NULL DEFAULT 0 CHECK(stock>=0),
 FOREIGN KEY(category_id) REFERENCES app_categories(id),FOREIGN KEY(category_id,tenant_id) REFERENCES app_categories(id,tenant_id));
CREATE TABLE app_tags(id INTEGER PRIMARY KEY, tenant_id VARCHAR(20) NOT NULL,name VARCHAR(120) NOT NULL, UNIQUE(tenant_id,name));
CREATE TABLE app_product_tags(product_id INTEGER NOT NULL,tag_id INTEGER NOT NULL,tenant_id VARCHAR(20) NOT NULL, PRIMARY KEY(product_id,tag_id), FOREIGN KEY(product_id) REFERENCES app_products(id) ON DELETE CASCADE, FOREIGN KEY(tag_id) REFERENCES app_tags(id) ON DELETE CASCADE);
INSERT INTO app_tags VALUES(1,'A','手作'),(2,'A','精选'),(3,'B','私藏');
CREATE TABLE app_assets(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,name VARCHAR(120) NOT NULL,image TEXT NOT NULL CHECK(length(image)<=666691 AND (image LIKE 'data:image/png;base64,iVBORw0KGgo%' OR image LIKE 'data:image/jpeg;base64,/9j/%' OR image LIKE 'data:image/webp;base64,UklGR%')));
CREATE TABLE app_activity(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,article_id INTEGER NOT NULL,title TEXT NOT NULL,title_en TEXT,body TEXT,author_id INTEGER,category_id INTEGER,date TEXT,event TEXT NOT NULL,created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP);
CREATE INDEX article_history ON app_activity(tenant_id,article_id,id);
INSERT INTO app_categories VALUES (1,'A','设计'),(2,'A','旅行'),(3,'A','生活'),(4,'B','摄影');
INSERT INTO app_authors VALUES (1,'A','林安','编辑'),(2,'A','周禾','摄影师'),(3,'A','陈予','撰稿人'),(4,'B','安然','编辑');
INSERT INTO app_products VALUES (1,'A','手工茶杯',3,68,42),(2,'A','帆布旅行袋',2,120,16),(3,'B','镜头盖',4,29,20);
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
	if driver == "mysql" {
		ddl = strings.NewReplacer("id INTEGER PRIMARY KEY", "id INTEGER PRIMARY KEY AUTO_INCREMENT", "image TEXT", "image MEDIUMTEXT").Replace(ddl)
	}
	if driver == "pgx" {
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
	for _, event := range []string{"INSERT", "UPDATE", "DELETE"} {
		row := "NEW"
		if event != "INSERT" {
			row = "OLD"
		}
		columns := "title,title_en,body,author_id,category_id,date"
		values := row + "." + strings.ReplaceAll(columns, ",", ","+row+".")
		insert := "INSERT INTO app_activity(tenant_id,article_id," + columns + ",event) VALUES(" + row + ".tenant_id," + row + ".id," + values + ",'" + event + "')"
		trigger := "CREATE TRIGGER audit_" + event + " AFTER " + event + " ON app_articles FOR EACH ROW "
		switch driver {
		case "pgx":
			_, err = tx.Exec("CREATE FUNCTION log_" + event + "() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN " + insert + "; RETURN " + row + "; END; $$")
			if err != nil {
				return err
			}
			trigger += "EXECUTE FUNCTION log_" + event + "()"
		case "mysql":
			trigger += insert
		default:
			trigger += "BEGIN " + insert + "; END"
		}
		if _, err = tx.Exec(trigger); err != nil {
			return err
		}
	}
	return tx.Commit()
}
