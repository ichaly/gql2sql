package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/extensions/ai"
	"github.com/gabriel-vasile/mimetype"
	gql "github.com/gql-go/graphql"
)

const (
	maxFile   = ai.MaxFileBytes
	partSize  = 192 * 1024 // divisible by 3 so encoded parts concatenate without internal padding.
	uploadDDL = `
CREATE TABLE app_store(id SMALLINT PRIMARY KEY CHECK(id=1),backend VARCHAR(64),namespace VARCHAR(64));
INSERT INTO app_store(id) VALUES (1);
CREATE TABLE app_storage(tenant_id VARCHAR(20) PRIMARY KEY,used_bytes BIGINT NOT NULL DEFAULT 0,limit_bytes BIGINT NOT NULL DEFAULT 104857600,CHECK(limit_bytes BETWEEN 0 AND 9007199254740991),CHECK(used_bytes BETWEEN 0 AND limit_bytes));
INSERT INTO app_storage(tenant_id) VALUES ('A'),('B');
CREATE TABLE app_uploads(upload_key VARCHAR(64) PRIMARY KEY,owner_id VARCHAR(32) NOT NULL,total INTEGER NOT NULL,received INTEGER NOT NULL,expires BIGINT NOT NULL);
CREATE INDEX upload_expiry ON app_uploads(expires);
CREATE INDEX upload_owner ON app_uploads(owner_id);
CREATE TABLE app_parts(upload_key VARCHAR(64) NOT NULL,position_bytes INTEGER NOT NULL,payload BLOB NOT NULL,PRIMARY KEY(upload_key,position_bytes),FOREIGN KEY(upload_key) REFERENCES app_uploads(upload_key) ON DELETE CASCADE);
`
)

var invalidUpload = errors.New("invalid upload")

func uploadKey(ctx context.Context, hash string) (string, error) {
	who := ctx.Value(identity{}).(session)
	if len(hash) != 64 || hash != strings.ToLower(hash) || who.id == "" || !who.edit {
		return "", invalidUpload
	}
	if _, err := hex.DecodeString(hash); err != nil {
		return "", invalidUpload
	}
	return digest(who.tenant + "\x00" + who.id + "\x00" + hash), nil
}

func rowLock(d catalog.Dialect) string {
	if lock, ok := d.(interface{ LockRows() string }); ok {
		return lock.LockRows()
	}
	return ""
}

func beginUpload(ctx context.Context, r engine.Runner, d catalog.Dialect, key string, total, received int, replace bool) error {
	b := d.Bind
	who := ctx.Value(identity{}).(session)
	// Serialize admission on a stable parent, even when no uploads exist.
	// The demo admin has no account row. SQLite already holds its writer lock.
	if lock := rowLock(d); lock != "" {
		query, id := "SELECT id FROM app_accounts WHERE id=", who.id
		if who.id == "admin" {
			query, id = "SELECT tenant_id FROM app_storage WHERE tenant_id=", who.tenant
		}
		if _, err := r.ExecContext(ctx, query+b(1)+lock, id); err != nil {
			return err
		}
	}
	now := time.Now().Unix()
	cleanup, args := "DELETE FROM app_uploads WHERE expires<="+b(1), []any{now}
	if replace {
		// Retried imports may replace only this owner's identical content.
		cleanup += " OR upload_key=" + b(2)
		args = append(args, key)
	}
	if _, err := r.ExecContext(ctx, cleanup, args...); err != nil {
		return err
	}
	res, err := r.ExecContext(ctx, "INSERT INTO app_uploads(upload_key,owner_id,total,received,expires) SELECT "+b(1)+","+b(2)+","+b(3)+","+b(4)+","+b(5)+" FROM (SELECT COUNT(*) AS used_slots FROM app_uploads WHERE owner_id="+b(6)+") quota WHERE used_slots<8", key, who.id, total, received, now+3600, who.id)
	if err != nil {
		return err
	}
	if count, err := res.RowsAffected(); err != nil || count != 1 {
		return invalidUpload
	}
	return nil
}

// A remote import already has every part. Store them with one insert.
func saveParts(ctx context.Context, r engine.Runner, d catalog.Dialect, key string, offset int, data []byte) error {
	b := d.Bind
	const insert = "INSERT INTO app_parts(upload_key,position_bytes,payload) VALUES"

	if len(data) <= partSize {
		_, err := r.ExecContext(ctx, insert+"("+b(1)+","+b(2)+","+b(3)+")", key, offset, data)
		return err
	}
	n := (len(data) + partSize - 1) / partSize
	tuples := make([]string, n)
	args := make([]any, 0, n*3)
	for i := range n {
		part := data[i*partSize : min((i+1)*partSize, len(data))]
		j := len(args)
		tuples[i] = "(" + b(j+1) + "," + b(j+2) + "," + b(j+3) + ")"
		args = append(args, key, offset+i*partSize, part)
	}
	_, err := r.ExecContext(ctx, insert+strings.Join(tuples, ","), args...)
	return err
}

func fileType(data []byte) string {
	kind, _, _ := strings.Cut(mimetype.Detect(data[:min(len(data), partSize)]).String(), ";")
	if fileExtensions[kind] == "" {
		return ""
	}
	return kind
}

func registerUploads(cfg *engine.Config, d catalog.Dialect) {
	b := d.Bind
	arg := func(t gql.Input) *gql.ArgumentConfig { return &gql.ArgumentConfig{Type: gql.NewNonNull(t)} }
	keyArg := gql.FieldConfigArgument{"sha256": arg(gql.String)}
	status := gql.NewObject(gql.ObjectConfig{Name: "UploadStatus", Fields: gql.Fields{
		"usedBytes":  {Type: gql.NewNonNull(gql.Float), Description: "租户已保存的原始文件总字节数，不含临时分片和缩略图。"},
		"limitBytes": {Type: gql.NewNonNull(gql.Float), Description: "租户原始文件总字节数上限。"},
		"offset":     {Type: gql.NewNonNull(gql.Int)}, "chunkSize": {Type: gql.NewNonNull(gql.Int)}, "maxSize": {Type: gql.NewNonNull(gql.Int)},
	}})
	statusSQL := "SELECT COALESCE(u.received,0),s.used_bytes,s.limit_bytes FROM app_storage s LEFT JOIN app_uploads u ON u.upload_key=" + b(1) + " AND u.expires>" + b(2) + " WHERE s.tenant_id=" + b(3)
	cfg.Queries["uploadStatus"] = engine.Action{Resource: "AppAsset", Args: keyArg, Type: status, Description: "按原始字节的小写 SHA-256 查询当前账号的续传位置和大小限制，单位为字节。", Run: func(ctx context.Context, r engine.Runner, _ engine.Grant, a map[string]any) (any, error) {
		key, err := uploadKey(ctx, a["sha256"].(string))
		if err != nil {
			return nil, err
		}
		rows, err := r.QueryContext(ctx, statusSQL, key, time.Now().Unix(), ctx.Value(identity{}).(session).tenant)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var n int
		var used, limit int64
		if !rows.Next() {
			if err = rows.Err(); err != nil {
				return nil, err
			}
			return nil, invalidUpload
		}
		if err = rows.Scan(&n, &used, &limit); err != nil {
			return nil, err
		}
		return map[string]any{"usedBytes": float64(used), "limitBytes": float64(limit), "offset": n, "chunkSize": partSize, "maxSize": maxFile}, rows.Err()
	}}
	cfg.Actions["cancelUpload"] = engine.Action{Resource: "AppAsset", Args: keyArg, Type: gql.Boolean, Description: "删除当前账号的临时分片。", Run: func(ctx context.Context, r engine.Runner, _ engine.Grant, a map[string]any) (any, error) {
		key, err := uploadKey(ctx, a["sha256"].(string))
		if err != nil {
			return nil, err
		}
		_, err = r.ExecContext(ctx, "DELETE FROM app_uploads WHERE upload_key="+b(1), key)
		return true, err
	}}
	cfg.Actions["uploadChunk"] = engine.Action{Resource: "AppAsset", Type: gql.Int, Description: "offset 为 0 时创建上传。按 uploadStatus 指定字节数发送标准 Base64 分片，末片可不足，返回下次偏移。完成后把 sha256 写入 fileData。", Args: gql.FieldConfigArgument{"sha256": arg(gql.String), "size": arg(gql.Int), "offset": arg(gql.Int), "data": arg(gql.String)}, Run: func(ctx context.Context, r engine.Runner, _ engine.Grant, a map[string]any) (any, error) {
		key, err := uploadKey(ctx, a["sha256"].(string))
		if err != nil {
			return nil, err
		}
		total, offset, part := a["size"].(int), a["offset"].(int), a["data"].(string)
		if total < 1 || total > maxFile || offset < 0 || offset >= total || offset%partSize != 0 {
			return nil, invalidUpload
		}
		n := min(partSize, total-offset)
		if len(part) != base64.StdEncoding.EncodedLen(n) || strings.ContainsAny(part, "\r\n") {
			return nil, invalidUpload
		}
		raw, err := base64.StdEncoding.Strict().DecodeString(part)
		if err != nil || len(raw) != n {
			return nil, invalidUpload
		}
		if offset == 0 {
			if err = beginUpload(ctx, r, d, key, total, n, false); err != nil {
				return nil, err
			}
		} else {
			res, err := r.ExecContext(ctx, "UPDATE app_uploads SET received="+b(1)+" WHERE upload_key="+b(2)+" AND received="+b(3)+" AND total="+b(4)+" AND expires>"+b(5), offset+n, key, offset, total, time.Now().Unix())
			if err != nil {
				return nil, err
			}
			if count, err := res.RowsAffected(); err != nil || count != 1 {
				return nil, invalidUpload
			}
		}
		err = saveParts(ctx, r, d, key, offset, raw)
		return offset + n, err
	}}
}

func (my *objects) uploadInput(d catalog.Dialect) engine.TextInput {
	input := engine.TextInput{Description: "填写已上传文件的 SHA-256 小写十六进制值，参见 uploadStatus 和 uploadChunk。可用类型为 " + strings.Join(slices.Sorted(maps.Keys(fileExtensions)), ", ") + "。", Resolve: func(ctx context.Context, r engine.Runner, hash string) (string, error) {
		key, err := uploadKey(ctx, hash)
		if err != nil {
			return "", err
		}
		b := d.Bind
		rows, err := r.QueryContext(ctx, "SELECT u.total,p.payload FROM app_parts p JOIN app_uploads u ON p.upload_key=u.upload_key WHERE u.upload_key="+b(1)+" AND u.received=u.total AND u.expires>"+b(2)+" ORDER BY p.position_bytes"+rowLock(d), key, time.Now().Unix())
		if err != nil {
			return "", err
		}
		defer rows.Close()
		var encoded strings.Builder
		encoder := base64.NewEncoder(base64.StdEncoding, &encoded)
		sum := sha256.New()
		var part sql.RawBytes
		var size int64
		var received int
		for rows.Next() {
			if err = rows.Scan(&size, &part); err != nil {
				return "", err
			}
			total := int(size)
			if total < 1 || total > maxFile || received >= total {
				return "", invalidUpload
			}
			if len(part) != min(partSize, total-received) {
				return "", invalidUpload
			}
			if received == 0 {
				kind := fileType(part)
				if kind == "" {
					return "", invalidUpload
				}
				prefix := "data:" + kind + ";base64,"
				encoded.Grow(len(prefix) + base64.StdEncoding.EncodedLen(total))
				encoded.WriteString(prefix)
			}
			sum.Write(part)
			if _, err = encoder.Write(part); err != nil {
				return "", err
			}
			received += len(part)
		}
		if err = rows.Err(); err != nil {
			return "", err
		}
		if encoder.Close() != nil || received == 0 || int64(received) != size || hex.EncodeToString(sum.Sum(nil)) != hash {
			return "", invalidUpload
		}
		res, err := r.ExecContext(ctx, "DELETE FROM app_uploads WHERE upload_key="+b(1), key)
		if err != nil {
			return "", err
		}
		if count, err := res.RowsAffected(); err != nil || count != 1 {
			return "", invalidUpload
		}
		if my != nil {
			if err = my.put(ctx, r, encoded.String()); err != nil {
				return "", err
			}
		}
		return encoded.String(), nil
	}}
	if my != nil {
		input.Key = digest
		input.Load = my.load
	}
	return input
}
