package gql2sql_test

import (
	"context"
	"errors"
	"testing"

	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	gsqlite "gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestGormTransaction(t *testing.T) {
	pool := sqliteDB(t)
	db, err := gorm.Open(gsqlite.Dialector{Conn: pool}, &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	type Product struct {
		ID     int
		Tenant string
		Name   string
	}
	if err := db.AutoMigrate(&Product{}); err != nil {
		t.Fatal(err)
	}
	e := setup(t, pool, sqlite.Dialect{}, configured())
	ctx := context.WithValue(t.Context(), identity{}, "A")
	abort := errors.New("rollback")
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&Product{Tenant: "A", Name: "from GORM"}).Error; err != nil {
			return err
		}
		r := success(t, e.ExecuteOn(ctx, tx.Statement.ConnPool, "{totals:products{count_rows}}", "", nil))
		if r["totals"].([]any)[0].(map[string]any)["count_rows"] != "1" {
			t.Fatal(r)
		}
		success(t, e.ExecuteOn(ctx, tx.Statement.ConnPool, `mutation {products(insert:{name:"from GraphQL"}){__typename}}`, "", nil))
		return abort
	})
	if !errors.Is(err, abort) {
		t.Fatal(err)
	}
	if success(t, e.Execute(ctx, "{totals:products{count_rows}}", "", nil))["totals"].([]any)[0].(map[string]any)["count_rows"] != "0" {
		t.Fatal("transaction escaped")
	}
}
