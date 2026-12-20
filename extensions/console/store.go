package console

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"gitee.com/ichaly/gql2sql/catalog"
	"github.com/gofrs/flock"
)

const configTable = catalog.InternalPrefix + "config"
const configIndex = configTable + "_kind"

type configDialect interface {
	ConfigText() string
	ConfigIndex(context.Context, *sql.DB) ([]string, error)
}
type versionStore struct {
	file   string
	db     *sql.DB
	d      catalog.Dialect
	module string
}
type Version struct {
	Revision string  `json:"revision"`
	Kind     string  `json:"kind"`
	Document string  `json:"document"`
	Source   *string `json:"sourceRevision"`
	Actor    string  `json:"actor"`
	Created  string  `json:"createdAt"`
}

func (my versionStore) migrate(ctx context.Context) error {
	if my.file != "" {
		return nil // Loading the published version validates the entire file.
	}
	d, ok := my.d.(configDialect)
	if !ok {
		return errors.New("unsupported configuration database")
	}
	cols, err := catalog.TableColumns(ctx, my.db, my.d, configTable)
	if err != nil {
		return err
	}
	if len(cols) == 0 {
		_, createErr := my.db.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS "+configTable+" (module VARCHAR(63) NOT NULL, revision BIGINT NOT NULL, kind VARCHAR(8) NOT NULL, format_version SMALLINT NOT NULL, document "+d.ConfigText()+" NOT NULL, source_revision BIGINT, actor VARCHAR(255) NOT NULL, created_at BIGINT NOT NULL, PRIMARY KEY(module, revision))")
		cols, err = catalog.TableColumns(ctx, my.db, my.d, configTable)
		if err != nil || len(cols) == 0 {
			return errors.Join(createErr, err, errors.New("configuration table unavailable"))
		}
	}
	kinds := map[string][]string{"module": {"varchar", "varchar(63)"}, "revision": {"int8", "bigint"}, "kind": {"varchar", "varchar(8)"}, "format_version": {"int2", "smallint"}, "document": {"text", "mediumtext"}, "source_revision": {"int8", "bigint"}, "actor": {"varchar", "varchar(255)"}, "created_at": {"int8", "bigint"}}
	for _, c := range cols {
		if !slices.Contains(kinds[c.Name], c.Type) || c.Primary != (c.Name == "module" || c.Name == "revision") || c.Required != (c.Name != "source_revision") || c.Generated {
			return fmt.Errorf("incompatible internal table %s", configTable)
		}
		delete(kinds, c.Name)
	}
	if len(kinds) != 0 {
		return errors.New("incomplete configuration table")
	}
	want := []string{"module", "kind", "revision"}
	idx, err := d.ConfigIndex(ctx, my.db)
	if err != nil {
		return err
	}
	if len(idx) == 0 {
		_, createErr := my.db.ExecContext(ctx, "CREATE INDEX "+configIndex+" ON "+configTable+" (module,kind,revision)")
		idx, err = d.ConfigIndex(ctx, my.db)
		if err != nil || len(idx) == 0 {
			return errors.Join(createErr, err, errors.New("configuration index unavailable"))
		}
	}
	if !slices.Equal(idx, want) {
		return errors.New("incompatible configuration index")
	}
	// Also check the latest draft's format, without loading the document.
	_, err = my.rows(ctx, "", 0, 1, false)
	return err
}
func (my versionStore) rows(ctx context.Context, kind string, before int64, limit int, withDocument bool) ([]Version, error) {
	if my.file != "" {
		versions, err := my.fileVersions()
		if err != nil {
			return nil, err
		}
		out := []Version{}
		for i := len(versions) - 1; i >= 0 && len(out) < limit; i-- {
			v := versions[i]
			if (before == 0 || int64(i+1) < before) && (kind == "" || v.Kind == kind) {
				if !withDocument {
					v.Document = ""
				}
				out = append(out, v)
			}
		}
		return out, nil
	}
	args := []any{my.module}
	where := "module=" + my.d.Bind(1)
	if kind != "" {
		args = append(args, kind)
		where += " AND kind=" + my.d.Bind(len(args))
	}
	if before > 0 {
		args = append(args, before)
		where += " AND revision<" + my.d.Bind(len(args))
	}
	args = append(args, limit)
	column := "''"
	if withDocument {
		column = "document"
	}
	rows, err := my.db.QueryContext(ctx, "SELECT revision,kind,format_version,"+column+",source_revision,actor,created_at FROM "+configTable+" WHERE "+where+" ORDER BY revision DESC LIMIT "+my.d.Bind(len(args)), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Version{}
	for rows.Next() {
		var v Version
		var format int
		var micros int64
		if err = rows.Scan(&v.Revision, &v.Kind, &format, &v.Document, &v.Source, &v.Actor, &micros); err != nil {
			return nil, err
		}
		if format != 1 {
			return nil, errors.New("unsupported configuration format")
		}
		v.Created = time.UnixMicro(micros).UTC().Format(time.RFC3339Nano)
		out = append(out, v)
	}
	return out, rows.Err()
}
func (my versionStore) revision(ctx context.Context, n int64, withDocument bool) ([]Version, error) {
	vs, err := my.rows(ctx, "", n+1, 1, withDocument)
	if err == nil && len(vs) > 0 && vs[0].Revision != strconv.FormatInt(n, 10) {
		return nil, nil
	}
	return vs, err
}

func (my versionStore) latest(ctx context.Context, kind string) (Version, error) {
	vs, err := my.rows(ctx, kind, 0, 1, true)
	if err != nil || len(vs) == 0 {
		return Version{Revision: "0", Document: "{}"}, err
	}
	return vs[0], nil
}

type changed struct{ latest string }

func (my changed) Error() string { return "configuration changed" }
func (my changed) Extensions() map[string]interface{} {
	return map[string]any{"code": "CONFIG_CONFLICT", "latestRevision": my.latest}
}
func (my versionStore) add(ctx context.Context, expected int64, kind, actor string, source any, doc json.RawMessage) (Version, error) {
	now := time.Now().UTC()
	v := Version{Revision: strconv.FormatInt(expected+1, 10), Kind: kind, Actor: actor, Created: now.Format(time.RFC3339Nano), Document: string(doc)}
	if source != nil {
		s := fmt.Sprint(source)
		v.Source = &s
	}
	if my.file != "" {
		// persist replaces the history inode. Lock a stable sibling across
		// the read, revision check and rename, including other workspaces.
		lock := flock.New(my.file + ".lock")
		if _, err := lock.TryLockContext(ctx, 5*time.Millisecond); err != nil {
			return Version{}, err
		}
		defer lock.Close()
		vs, err := my.fileVersions()
		if err != nil {
			return Version{}, err
		}
		if int64(len(vs)) != expected {
			return Version{}, changed{strconv.Itoa(len(vs))}
		}
		data, err := json.Marshal(fileHistory{1, my.module, append(vs, v)})
		if err == nil {
			err = persist(my.file, data)
		}
		return v, err
	}
	args := []any{my.module, expected + 1, kind, 1, v.Document, source, actor, now.UnixMicro()}
	// History is append-only and contiguous. Require the predecessor by
	// primary key, then let the new primary key arbitrate concurrent appends.
	// Reading MAX here locks the insertion gap under InnoDB repeatable read.
	const insert = "INSERT INTO " + configTable + " (module,revision,kind,format_version,document,source_revision,actor,created_at) "
	values := catalog.BindRows(my.d, 1, len(args), 0)
	query := insert + "VALUES " + values
	if expected > 0 {
		query = insert + "SELECT " + values[1:len(values)-1] + " FROM " + configTable + " WHERE module=" + my.d.Bind(9) + " AND revision=" + my.d.Bind(10)
		args = append(args, my.module, expected)
	}
	res, err := my.db.ExecContext(ctx, query, args...)
	if err == nil {
		var n int64
		n, err = res.RowsAffected()
		if err == nil && n == 1 {
			return v, nil
		}
	}
	if latest, e := my.latest(ctx, ""); e == nil && latest.Revision != fmt.Sprint(expected) {
		return Version{}, changed{latest.Revision}
	}
	if err == nil {
		err = errors.New("configuration version could not be appended")
	}
	return Version{}, err
}

type fileHistory struct {
	Format   int       `json:"format"`
	Module   string    `json:"module"`
	Versions []Version `json:"versions"`
}

func (my versionStore) fileVersions() ([]Version, error) {
	b, err := os.ReadFile(my.file)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var h fileHistory
	if err = json.Unmarshal(b, &h); err != nil {
		return nil, err
	}
	if h.Format != 1 || h.Module != my.module {
		return nil, errors.New("incompatible configuration history file")
	}
	for i, v := range h.Versions {
		if v.Revision != strconv.Itoa(i+1) || (v.Kind != "draft" && v.Kind != "publish") {
			return nil, errors.New("invalid configuration history")
		}
	}
	return h.Versions, nil
}

func persist(path string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".config-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(data); err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), path)
}
