package main

import (
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

func assetCheck(size int) string {
	return fmt.Sprintf("CHECK(length(file_data)=64 OR (length(file_data)<=%d AND file_data LIKE 'data:%%;base64,%%'))", base64.StdEncoding.EncodedLen(size)+160)
}

const assetDDL = "SELECT sql FROM sqlite_schema WHERE type='table' AND name='app_assets'"

// Offline, single-connection SQLite rebuild. Copy before restoring triggers so
// neither quota accounting nor audit events are replayed.
func upgradeAssets(db *sql.DB) error {
	if _, err := db.Exec("PRAGMA foreign_keys=OFF; PRAGMA legacy_alter_table=ON"); err != nil {
		return err
	}
	defer db.Exec("PRAGMA legacy_alter_table=OFF; PRAGMA foreign_keys=ON")
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var ddl string
	if err = tx.QueryRow(assetDDL).Scan(&ddl); err != nil {
		return err
	}
	if strings.Contains(ddl, assetCheck(maxFile)) {
		return nil
	}
	old := assetCheck(8 << 20)
	if !strings.HasPrefix(ddl, "CREATE TABLE app_assets(") || strings.Count(ddl, old) != 1 {
		return errors.New("仅支持原 8 MiB 示例媒体表")
	}
	var restore string
	if err = tx.QueryRow("SELECT coalesce(group_concat(sql,'; '),'') FROM (SELECT sql FROM sqlite_schema WHERE tbl_name='app_assets' AND type IN ('index','trigger') AND sql IS NOT NULL ORDER BY rowid)").Scan(&restore); err != nil {
		return err
	}
	ddl = strings.Replace(strings.Replace(ddl, old, assetCheck(maxFile), 1), "CREATE TABLE app_assets(", "CREATE TABLE app_assets_next(", 1)
	if _, err = tx.Exec(ddl + "; INSERT INTO app_assets_next SELECT * FROM app_assets; DROP TABLE app_assets; ALTER TABLE app_assets_next RENAME TO app_assets; " + restore); err != nil {
		return err
	}
	var broken int
	if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_foreign_key_check)").Scan(&broken); err != nil {
		return err
	}
	if broken != 0 {
		return errors.New("外键校验失败，已取消媒体表升级")
	}
	return tx.Commit()
}
