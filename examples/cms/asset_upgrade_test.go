package main

import (
	"database/sql"
	"strings"
	"testing"
)

func TestUpgradeAssets(t *testing.T) {
	db, err := sql.Open("sqlite3", sqliteDSN(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TABLE app_assets(id INTEGER PRIMARY KEY,file_data TEXT NOT NULL CHECK(length(file_data)=64 OR (length(file_data)<=11184972 AND file_data LIKE 'data:%;base64,%')));
 CREATE INDEX asset_data ON app_assets(file_data);
 CREATE TABLE links(asset_id INTEGER REFERENCES app_assets(id));
 CREATE VIEW linked AS SELECT file_data FROM links JOIN app_assets ON id=asset_id;
 CREATE TABLE quota(n INTEGER);
 INSERT INTO quota VALUES (0);
 CREATE TRIGGER count_insert AFTER INSERT ON app_assets BEGIN UPDATE quota SET n=n+1; END;
 INSERT INTO app_assets VALUES (1,'data:text/plain;base64,YQ==');
 INSERT INTO links VALUES (1);`)
	exec("PRAGMA foreign_keys=OFF; INSERT INTO links VALUES(9); PRAGMA foreign_keys=ON")
	if err := upgradeAssets(db); err == nil || !strings.Contains(err.Error(), "外键校验失败") {
		t.Fatal(err)
	}
	var ddl string
	if err := db.QueryRow(assetDDL).Scan(&ddl); err != nil || !strings.Contains(ddl, assetCheck(8<<20)) {
		t.Fatal("rollback", ddl, err)
	}
	exec("DELETE FROM links WHERE asset_id=9")
	for range 2 {
		if err := upgradeAssets(db); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO app_assets VALUES(2,hex(zeroblob(32)))")
	var valid bool
	if err := db.QueryRow(`SELECT (SELECT n FROM quota)=2 AND (SELECT file_data FROM linked)='data:text/plain;base64,YQ==' AND (SELECT count(*) FROM app_assets INDEXED BY asset_data)=2 AND instr(sql,?)>0 FROM sqlite_schema WHERE name='app_assets'`, assetCheck(maxFile)).Scan(&valid); err != nil || !valid {
		t.Fatal(valid, err)
	}
	if _, err := db.Exec("DELETE FROM app_assets WHERE id=1"); err == nil {
		t.Fatal("missing foreign key")
	}
	if _, err := db.Exec("INSERT INTO app_assets VALUES(3,'invalid')"); err == nil {
		t.Fatal("missing file constraint")
	}
}
