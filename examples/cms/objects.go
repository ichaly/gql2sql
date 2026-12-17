package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"io"
	"log"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"golang.org/x/sync/errgroup"
)

type objects struct {
	client                  *minio.Client
	bucket, lock, namespace string
}

func newObjects(d catalog.Dialect) (*objects, error) {
	endpoint, bucket, key, secret := os.Getenv("CMS_S3_ENDPOINT"), os.Getenv("CMS_S3_BUCKET"), os.Getenv("CMS_S3_ACCESS_KEY"), os.Getenv("CMS_S3_SECRET_KEY")
	if endpoint == "" && bucket == "" && key == "" && secret == "" {
		return nil, nil
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.Path != "" || (u.Scheme != "https" && !(u.Scheme == "http" && u.Hostname() == "127.0.0.1")) || key == "" || secret == "" || bucket == "" {
		return nil, errors.New("invalid CMS S3 configuration")
	}
	client, err := minio.New(u.Host, &minio.Options{Creds: credentials.NewStaticV4(key, secret, ""), Secure: u.Scheme == "https", BucketLookup: minio.BucketLookupPath, Region: os.Getenv("CMS_S3_REGION")})
	if err != nil {
		return nil, errors.New("invalid CMS S3 client")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if exists, err := client.BucketExists(ctx, bucket); err != nil || !exists {
		return nil, errors.New("CMS S3 bucket unavailable")
	}
	return &objects{client: client, bucket: bucket, lock: "UPDATE app_storage SET used_bytes=used_bytes WHERE tenant_id=" + d.Bind(1)}, nil
}

func (my *objects) bind(db *sql.DB, d catalog.Dialect) error {
	backend := "inline"
	if my != nil {
		backend = digest(my.client.EndpointURL().String() + "/" + my.bucket)
	}
	if _, err := db.Exec("UPDATE app_store SET backend="+d.Bind(1)+",namespace="+d.Bind(2)+" WHERE backend IS NULL", backend, rand.Text()); err != nil {
		return err
	}
	var ns string
	if err := db.QueryRow("SELECT namespace FROM app_store WHERE backend="+d.Bind(1), backend).Scan(&ns); err != nil || ns == "" {
		return errors.New("CMS storage backend mismatch")
	}
	if my != nil {
		my.namespace = "gql2sql/" + ns + "/"
	}
	return nil
}

func (my *objects) prefix(tenant string) string { return my.namespace + digest(tenant) + "/" }

const packageDir = "extensions/"

func (my *objects) publishPackage(ctx context.Context, tenant, hash string, raw []byte) error {
	prefix := my.prefix(tenant) + packageDir + hash + "/"
	return walkPackage(raw, func(name string, size int64, body io.Reader) error {
		_, err := my.client.PutObject(ctx, my.bucket, prefix+name, body, size, minio.PutObjectOptions{ContentType: "application/octet-stream", DisableMultipart: true})
		return err
	})
}

// Object keys are immutable content addresses. No bucket or path goes to the client.
func (my *objects) put(ctx context.Context, r engine.Runner, value string) error {
	tenant := ctx.Value(identity{}).(session).tenant
	header, data, _ := strings.Cut(value, ";base64,")
	size := base64.RawStdEncoding.DecodedLen(len(strings.TrimRight(data, "=")))
	// Serialize publishing a reference with GC, including the first PUT of a key.
	if _, err := r.ExecContext(ctx, my.lock, tenant); err != nil {
		return err
	}
	_, err := my.client.PutObject(ctx, my.bucket, my.prefix(tenant)+digest(value), base64.NewDecoder(base64.StdEncoding, strings.NewReader(data)), int64(size), minio.PutObjectOptions{ContentType: strings.TrimPrefix(header, "data:"), DisableMultipart: true})
	return err
}

func (my *objects) read(ctx context.Context, key string) (string, error) {
	if my == nil {
		return key, nil
	}
	return my.encoded(ctx, key, 0, 0)
}

func (my *objects) encoded(ctx context.Context, key string, offset, count int) (string, error) {
	if !validKey(key) {
		return "", unavailable
	}
	var opts minio.GetObjectOptions
	if count > 0 && (offset > 0 || count > 1) {
		if err := opts.SetRange(int64(offset), int64(offset+count-1)); err != nil {
			return "", err
		}
	}
	object, info, _, err := (minio.Core{Client: my.client}).GetObject(ctx, my.bucket, my.prefix(ctx.Value(identity{}).(session).tenant)+key, opts)
	if err != nil {
		return "", unavailable
	}
	defer object.Close()
	if info.Size < 1 || info.Size > maxFile || count > 0 && info.Size != int64(count) || fileExtensions[info.ContentType] == "" {
		return "", unavailable
	}
	var out strings.Builder
	out.Grow(32 + len(info.ContentType) + base64.StdEncoding.EncodedLen(int(info.Size)))
	if count == 0 {
		out.WriteString("data:" + info.ContentType + ";base64,")
	}
	enc := base64.NewEncoder(base64.StdEncoding, &out)
	n, err := io.Copy(enc, io.LimitReader(object, info.Size+1))
	if err != nil || n != info.Size || enc.Close() != nil || count == 0 && digest(out.String()) != key {
		return "", unavailable
	}
	return out.String(), nil
}

func (my *objects) load(ctx context.Context, _ engine.Runner, keys []string) (map[string]any, error) {
	result := make(map[string]any, len(keys))
	if len(keys) == 1 {
		value, err := my.read(ctx, keys[0])
		result[keys[0]] = value
		return result, err
	}
	group, ctx := errgroup.WithContext(ctx)
	group.SetLimit(4)
	var lock sync.Mutex
	for _, key := range keys {
		group.Go(func() error {
			value, err := my.read(ctx, key)
			if err != nil {
				return err
			}
			lock.Lock()
			result[key] = value
			lock.Unlock()
			return nil
		})
	}
	return result, group.Wait()
}

func excludeReferenced[T any](ctx context.Context, tx *sql.Tx, query, tenant string, keys map[string]T) error {
	rows, err := tx.QueryContext(ctx, query, tenant)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return err
		}
		delete(keys, key)
	}
	return rows.Err()
}

// Only sweep this tenant's namespace. Listing happens outside the lock. The
// transaction rechecks references after concurrent writers finish.
func (my *objects) sweep(ctx context.Context, db *sql.DB, d catalog.Dialect, tenant string) error {
	p := my.prefix(tenant)
	candidates := map[string]bool{}
	var packages map[string][]string
	for obj := range my.client.ListObjectsIter(ctx, my.bucket, minio.ListObjectsOptions{Prefix: p, Recursive: true}) {
		if obj.Err != nil {
			return obj.Err
		}
		key, ok := strings.CutPrefix(obj.Key, p)
		if !ok {
			continue
		}
		if validKey(key) {
			candidates[key] = true
			continue
		}
		if suffix, ok := strings.CutPrefix(key, packageDir); ok {
			hash, file, ok := strings.Cut(suffix, "/")
			if ok && file != "" && validKey(hash) {
				if packages == nil {
					packages = map[string][]string{}
				}
				packages[hash] = append(packages[hash], key)
			}
		}
	}
	if len(candidates) == 0 && len(packages) == 0 {
		return ctx.Err()
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, my.lock, tenant); err != nil {
		return err
	}
	if len(packages) > 0 {
		if err := excludeReferenced(ctx, tx, "SELECT archive_hash FROM app_extension_packages WHERE tenant_id="+d.Bind(1), tenant, packages); err != nil {
			return err
		}
	}
	if len(candidates) > 0 {
		if err := excludeReferenced(ctx, tx, "SELECT file_data FROM app_assets WHERE tenant_id="+d.Bind(1), tenant, candidates); err != nil {
			return err
		}
	}
	for _, files := range packages {
		for _, key := range files {
			candidates[key] = true
		}
	}
	for key := range candidates {
		if err = my.client.RemoveObject(ctx, my.bucket, p+key, minio.RemoveObjectOptions{}); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (my *objects) collect(ctx context.Context, db *sql.DB, d catalog.Dialect) error {
	rows, err := db.QueryContext(ctx, "SELECT tenant_id FROM app_storage")
	if err != nil {
		return err
	}
	var tenants []string
	defer rows.Close()
	for rows.Next() {
		var tenant string
		if err = rows.Scan(&tenant); err != nil {
			return err
		}
		tenants = append(tenants, tenant)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, tenant := range tenants {
		if err = my.sweep(ctx, db, d, tenant); err != nil {
			return err
		}
	}
	return nil
}

func (my *objects) cleanup(parent context.Context, db *sql.DB, d catalog.Dialect) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		ctx, cancel := context.WithTimeout(parent, 30*time.Second)
		err := my.collect(ctx, db, d)
		cancel()
		if err != nil {
			log.Print("CMS 对象回收失败，下轮重试")
		}
		select {
		case <-parent.Done():
			return
		case <-ticker.C:
		}
	}
}
