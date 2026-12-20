package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"slices"
	"strings"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"github.com/google/uuid"
	gql "github.com/gql-go/graphql"
)

type packageEntry struct{ Name, Type string }
type packageManifest struct {
	Name, Version string
	Extension     struct {
		Type    string
		Path    json.RawMessage
		Sandbox struct {
			Enabled         bool
			RequestedScopes map[string]json.RawMessage
		}
		Partial *bool
		Entries []packageEntry
	} `json:"directus:extension"`
}

func (my *marketplace) installActions(cfg *engine.Config, d catalog.Dialect) {
	cfg.Extensions = append(cfg.Extensions, my.Register, func(schema *engine.Schema) error {
		return schema.Query("registryExtensionLimit", gql.Field{Type: gql.NewNonNull(gql.Int), Description: "当前宿主扩展数上限，-1 表示无限制。"}, func(p gql.ResolveParams, _ engine.Runner) (any, error) {
			if !registryAdmin(p.Context) {
				return nil, unavailable
			}
			return my.limit, nil
		})
	})
	id := &gql.ArgumentConfig{Type: gql.NewNonNull(gql.ID)}
	for _, op := range []string{"install", "reinstall", "uninstall"} {
		args := gql.FieldConfigArgument{"id": id}
		if op == "install" {
			args = gql.FieldConfigArgument{"extension": id, "version": id}
		}
		cfg.Actions[op+"RegistryExtension"] = engine.Action{Resource: "AppExtensions", Type: gql.NewNonNull(gql.Boolean), Args: args, Description: "管理当前租户的市场扩展包和配置。无权限沙箱流程操作会加载并注册。", Run: func(ctx context.Context, r engine.Runner, g engine.Grant, a map[string]any) (any, error) {
			return true, my.changePackage(ctx, r, d, g.Tenant, op, a)
		}}
	}
}

func (my *marketplace) changePackage(ctx context.Context, r engine.Runner, d catalog.Dialect, tenant, op string, a map[string]any) error {
	b := d.Bind
	extension, _ := a["extension"].(string)
	version, _ := a["version"].(string)
	id, _ := a["id"].(string)
	var hash string
	read := func(lock string) error {
		rows, err := r.QueryContext(ctx, "SELECT p.extension_id,p.version_id,p.archive_hash FROM app_extension_packages p JOIN app_extensions e ON e.id=p.installation AND e.tenant_id=p.tenant_id WHERE p.tenant_id="+b(1)+" AND p.installation="+b(2)+" AND e.source='registry' AND e.bundle IS NULL"+lock, tenant, id)
		if err != nil {
			return err
		}
		defer rows.Close()
		if !rows.Next() {
			return unavailable
		}
		return rows.Scan(&extension, &version, &hash)
	}
	if op == "uninstall" {
		if err := read(rowLock(d)); err != nil {
			return err
		}
		_, err := r.ExecContext(ctx, "DELETE FROM app_extensions WHERE tenant_id="+b(1)+" AND (id="+b(2)+" OR bundle="+b(3)+")", tenant, id, id)
		return err
	}
	if op == "reinstall" {
		if err := read(""); err != nil {
			return err
		}
	}
	manifest, raw, err := my.download(ctx, extension, version)
	if err != nil {
		return err
	}
	actual := digest(raw)
	if op == "reinstall" && hash != actual {
		return unavailable
	}
	module, err := operationFromPackage(ctx, manifest, raw, actual)
	if err != nil {
		return err
	}
	var operationKey any
	if module != nil {
		operationKey = module.id
	}
	// Lock the tenant before the installation, after remote I/O. SQLite already
	// holds the writer lock. The collector takes the same tenant lock.
	lock := rowLock(d)
	if lock != "" && (my.store != nil || my.limit >= 0 && op == "install") {
		rows, err := r.QueryContext(ctx, "SELECT tenant_id FROM app_storage WHERE tenant_id="+b(1)+lock, tenant)
		if err != nil {
			return err
		}
		ok := rows.Next()
		rows.Close()
		if !ok {
			return unavailable
		}
	}
	if op == "reinstall" && lock != "" {
		oldExt, oldVersion := extension, version
		if err := read(lock); err != nil {
			return err
		}
		if oldExt != extension || oldVersion != version || hash != actual {
			return unavailable
		}
	}
	if my.limit >= 0 {
		if err := checkExtensionLimit(ctx, r, d, tenant, my.limit-len(manifest.Extension.Entries), op == "install"); err != nil {
			return err
		}
	}
	if op == "reinstall" {
		_, err = r.ExecContext(ctx, "UPDATE app_extension_packages SET payload="+b(1)+" WHERE tenant_id="+b(2)+" AND installation="+b(3), raw, tenant, id)
	} else {
		err = insertPackage(ctx, r, d, tenant, extension, version, actual, raw, manifest, operationKey)
	}
	if err != nil || my.store == nil {
		return err
	}
	return my.store.publishPackage(ctx, tenant, actual, raw)
}

func insertPackage(ctx context.Context, r engine.Runner, d catalog.Dialect, tenant, extension, version, actual string, raw []byte, manifest *packageManifest, operationKey any) error {
	id := uuid.NewString()
	partial := 0
	if manifest.Extension.Type == "bundle" && (manifest.Extension.Partial == nil || *manifest.Extension.Partial) {
		partial = 1
	}
	values := []any{id, tenant, manifest.Name, manifest.Extension.Type, nil, "registry", manifest.Version, 1, partial, operationKey}
	for _, entry := range manifest.Extension.Entries {
		values = append(values, uuid.NewString(), tenant, entry.Name, entry.Type, id, "registry", manifest.Version, 1, 0, nil)
	}
	for part := range slices.Chunk(values, 10*100) {
		if _, err := r.ExecContext(ctx, "INSERT INTO app_extensions(id,tenant_id,name,kind,bundle,source,release_tag,enabled,partial_flag,operation_key) VALUES "+catalog.BindRows(d, len(part)/10, 10, 0), part...); err != nil {
			return err
		}
	}
	_, err := r.ExecContext(ctx, "INSERT INTO app_extension_packages(installation,tenant_id,extension_id,version_id,archive_hash,payload) VALUES "+catalog.BindRows(d, 1, 6, 0), id, tenant, extension, version, actual, raw)
	return err
}

// Directus counts installed root folders plus the selected version’s bundled
// entries. Equality already hits the limit, including on reinstall.
func checkExtensionLimit(ctx context.Context, r engine.Runner, d catalog.Dialect, tenant string, remaining int, install bool) error {
	if remaining <= 0 {
		return unavailable
	}
	lock := ""
	if install {
		lock = rowLock(d)
	}
	rows, err := r.QueryContext(ctx, "SELECT id FROM app_extensions WHERE tenant_id="+d.Bind(1)+" AND kind IS NOT NULL AND bundle IS NULL ORDER BY id LIMIT 1 OFFSET "+d.Bind(2)+lock, tenant, remaining-1)
	if err != nil {
		return err
	}
	defer rows.Close()
	if rows.Next() {
		return unavailable
	}
	return rows.Err()
}

const maxArchive = 15 << 20

func (my *marketplace) download(ctx context.Context, extension, version string) (*packageManifest, []byte, error) {
	if uuid.Validate(extension) != nil || uuid.Validate(version) != nil {
		return nil, nil, unavailable
	}
	data, err := my.describe(ctx, map[string]any{"id": extension})
	if err != nil {
		return nil, nil, err
	}
	detail, ok := data.(map[string]any)
	if !ok || detail["id"] != extension {
		return nil, nil, unavailable
	}
	var selected map[string]any
	for _, v := range detail["versions"].([]any) {
		row := v.(map[string]any)
		if row["id"] == version {
			selected = row
			break
		}
	}
	if selected == nil {
		return nil, nil, unavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, my.BaseURL+"/download/"+version+my.downloadQuery, nil)
	if err != nil {
		return nil, nil, err
	}
	resp, err := my.client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, nil, unavailable
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxArchive+1))
	if err != nil || len(raw) > maxArchive {
		return nil, nil, unavailable
	}
	m, err := readManifest(raw)
	if err != nil || m.Name != detail["name"] || m.Version != selected["version"] || m.Extension.Type != selected["type"] {
		return nil, nil, unavailable
	}
	bundled := selected["bundled"].([]any)
	if len(bundled) != len(m.Extension.Entries) || len(bundled) > 0 && m.Extension.Type != "bundle" {
		return nil, nil, unavailable
	}
	entries := map[string]string{}
	for _, v := range bundled {
		item := v.(map[string]any)
		entries[item["name"].(string)] = item["type"].(string)
	}
	for _, entry := range m.Extension.Entries {
		if entry.Name == "" || entry.Type == "" || entries[entry.Name] != entry.Type {
			return nil, nil, unavailable
		}
		delete(entries, entry.Name)
	}
	return m, raw, nil
}

// Validate the complete archive before any storage writes. A second streaming
// pass is only needed when publishing files to external storage.
func readManifest(raw []byte) (*packageManifest, error) {
	var m *packageManifest
	seen := map[string]bool{}
	err := walkPackage(raw, func(name string, size int64, body io.Reader) error {
		if seen[name] {
			return unavailable
		}
		seen[name] = true
		if name != "package.json" {
			return nil
		}
		if size > 1<<20 {
			return unavailable
		}
		data, err := io.ReadAll(body)
		if err != nil || json.Unmarshal(data, &m) != nil {
			return unavailable
		}
		return nil
	})
	if err != nil || m == nil || m.Name == "" || m.Version == "" || m.Extension.Type == "" {
		return nil, unavailable
	}
	return m, nil
}

func walkPackage(raw []byte, visit func(string, int64, io.Reader) error) error {
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return err
	}
	defer gz.Close()
	in := &io.LimitedReader{R: gz, N: (64 << 20) + 1}
	reader := tar.NewReader(in)
	for {
		h, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if h.Typeflag == tar.TypeDir {
			continue
		}
		name, ok := strings.CutPrefix(h.Name, "package/")
		if !ok || h.Typeflag != tar.TypeReg || name == "." || !fs.ValidPath(name) || strings.Contains(name, `\`) {
			return unavailable
		}
		if err := visit(name, h.Size, reader); err != nil {
			return err
		}
	}
	if _, err := io.Copy(io.Discard, in); err != nil || in.N == 0 {
		return unavailable
	}
	return nil
}
