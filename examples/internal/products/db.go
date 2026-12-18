// Package products seeds the command line and console demos.
package products

import (
	"database/sql"
	_ "github.com/mattn/go-sqlite3"
)

func Open() (*sql.DB, error) {
	db, err := sql.Open("sqlite3", "file:catalog?mode=memory&cache=shared&_busy_timeout=5000")
	if err != nil {
		return nil, err
	}
	_, err = db.Exec(`
CREATE TABLE categories(id INTEGER PRIMARY KEY, name TEXT NOT NULL);
CREATE TABLE products(id INTEGER PRIMARY KEY, tenant_id TEXT NOT NULL, name TEXT NOT NULL, price SMALLINT NOT NULL,
                      category_id INTEGER REFERENCES categories(id), cost_note TEXT, cost_price SMALLINT, stock INTEGER NOT NULL DEFAULT 0);
CREATE TABLE tags(id INTEGER PRIMARY KEY, name TEXT NOT NULL);
CREATE TABLE product_tags(product_id INTEGER NOT NULL REFERENCES products(id), tag_id INTEGER NOT NULL REFERENCES tags(id),
                          PRIMARY KEY(product_id, tag_id));
INSERT INTO categories VALUES (1, '文具');
INSERT INTO products(id, tenant_id, name, price, category_id, cost_price) VALUES (1, 'A', '铅笔', 3, 1, 3), (2, 'B', '钢笔', 15, 1, 8);
INSERT INTO tags VALUES (1, '新品');
INSERT INTO product_tags VALUES (1, 1);`)
	if err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}
