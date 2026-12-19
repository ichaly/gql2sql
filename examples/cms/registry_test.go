package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
)

func TestRegistryExtensions(t *testing.T) {
	db, d := storageDB(t)
	var calls, versions atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/mirror/version" {
			versions.Add(1)
			fmt.Fprint(w, `{"version":"2024-01-29"}`)
			return
		}
		calls.Add(1)
		if r.URL.Path != "/mirror/extensions" || r.URL.RawQuery != "by=team&limit=2&offset=4&sandbox=true&search=a%26b&sort=recent&type=panel" || r.Header.Get("Authorization") != "" {
			t.Error("unexpected registry request", r.URL)
			http.Error(w, "bad request", 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"meta":{"filter_count":5},"data":[{"id":"x","name":"sample","description":null,"total_downloads":42,"type":"panel","verified":false,"sandbox":true,"publisher":{"username":"team","verified":true,"github_name":null}}]}`)
	}))
	defer server.Close()
	t.Setenv("CMS_MARKETPLACE_REGISTRY", server.URL+"/mirror/")
	t.Setenv("CMS_MARKETPLACE_TRUST", "sandbox")
	t.Setenv("CMS_EXTENSIONS_LIMIT", "")
	t.Setenv("CMS_EXTENSIONS_LOCATION", "")
	remote, err := configuredMarketplace(server.Client().Transport, nil)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config(db, d, security{}, nil)
	cfg.Extensions = append(cfg.Extensions, remote.Register)
	api, err := engine.New(t.Context(), db, d, cfg)
	if err != nil {
		t.Fatal(err)
	}
	const doc = `query($limit:Int!){registryExtensions(limit:$limit,offset:4,by:"team",search:"a&b",sort:"recent",type:"panel"){meta{filterCount} data{id name description totalDownloads verified publisher{username verified githubName}}}}`
	ctx := context.WithValue(t.Context(), identity{}, session{id: "admin"})
	if res := api.Execute(ctx, `{registryExtensions(limit:2,sandbox:false){meta{filterCount}}}`, "", nil); len(res.Errors) != 1 || calls.Load() != 0 || versions.Load() != 0 {
		t.Fatal(res)
	}
	for _, c := range []struct {
		id    string
		limit int
	}{{"editor", 2}, {"admin", 0}, {"admin", 2}} {
		ctx := context.WithValue(t.Context(), identity{}, session{id: c.id})
		res := api.Execute(ctx, doc, "", map[string]any{"limit": c.limit})
		if c.id != "admin" || c.limit == 0 {
			if len(res.Errors) != 1 || calls.Load() != 0 || versions.Load() != 0 {
				t.Fatal(res, calls.Load())
			}
			continue
		}
		got, err := json.Marshal(res.Data)
		if err != nil || len(res.Errors) != 0 || calls.Load() != 1 || versions.Load() != 1 || string(got) != `{"registryExtensions":{"data":[{"description":null,"id":"x","name":"sample","publisher":{"githubName":null,"username":"team","verified":true},"totalDownloads":42,"verified":false}],"meta":{"filterCount":5}}}` {
			t.Fatal(res.Errors, err, string(got), calls.Load())
		}
	}
	cfg = config(db, d, security{}, nil)
	t.Setenv("CMS_MARKETPLACE_TRUST", "all")
	remote, err = configuredMarketplace(server.Client().Transport, nil)
	if err != nil || remote.downloadQuery != "" {
		t.Fatal("unexpected download restriction", err)
	}
	cfg.Extensions = append(cfg.Extensions, remote.Register)
	api, err = engine.New(t.Context(), db, d, cfg)
	if err != nil {
		t.Fatal(err)
	}
	res := api.Execute(ctx, strings.Replace(doc, "type:", "sandbox:true,type:", 1), "", map[string]any{"limit": 2})
	if len(res.Errors) != 0 || calls.Load() != 2 || versions.Load() != 2 {
		t.Fatal(res)
	}
}

func TestRegistryVersionAndDetails(t *testing.T) {
	db, d := storageDB(t)
	const id = "1ed33490-e710-477b-9125-e2e0cdc6d881"
	var checks, reads atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "" || r.URL.RawQuery != "" {
			t.Error("unexpected credentials or parameters")
		}
		switch r.URL.Path {
		case "/version":
			if checks.Add(1) == 1 {
				fmt.Fprint(w, `{"version":"incompatible"}`)
				return
			}
			fmt.Fprint(w, `{"version":"2024-01-29"}`)
		case "/extensions/" + id:
			reads.Add(1)
			fmt.Fprint(w, `{"data":{"id":"a","type":"bundle","name":"demo","verified":true,"total_downloads":6,"downloads":[{"date":"2026-01-01","count":4}],"versions":[{"id":"v1","version":"1.0.0","verified":true,"type":"bundle","host_version":"11","publish_date":"2026-01-01","unpacked_size":128,"file_count":2,"publisher":{"id":"p","username":"team","verified":true},"bundled":[{"type":"panel","name":"graph"}],"maintainers":null}]}}`)
		case "/accounts/" + id:
			reads.Add(1)
			fmt.Fprint(w, `{"data":{"id":"p","username":"team","verified":true,"github_name":null}}`)
		default:
			t.Error("unexpected registry path", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	cfg := config(db, d, security{}, nil)
	cfg.Extensions = append(cfg.Extensions, registry(server.URL, server.Client().Transport, false).Register)
	api, err := engine.New(t.Context(), db, d, cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.WithValue(t.Context(), identity{}, session{id: "admin"})
	for _, doc := range []string{`{registryExtension(id:"` + id + `"){name}}`, `{registryAccount(id:"` + id + `"){username}}`} {
		if r := api.Execute(context.WithValue(t.Context(), identity{}, session{id: "editor"}), doc, "", nil); len(r.Errors) != 1 || checks.Load() != 0 || reads.Load() != 0 {
			t.Fatal(r)
		}
	}
	if r := api.Execute(ctx, `{registryExtension(id:"`+id+`"){name}}`, "", nil); len(r.Errors) != 1 || checks.Load() != 1 || reads.Load() != 0 {
		t.Fatal(r)
	}
	const doc = `query($id:String!){registryExtension(id:$id){downloads{date count} versions{version hostVersion bundled{name type} publisher{id} maintainers{accountsId{id}}}} registryAccount(id:$id){id username verified githubName}}`
	r := api.Execute(ctx, doc, "", map[string]any{"id": id})
	got, err := json.Marshal(r.Data)
	if err != nil || len(r.Errors) != 0 || checks.Load() != 2 || reads.Load() != 2 || string(got) != `{"registryAccount":{"githubName":null,"id":"p","username":"team","verified":true},"registryExtension":{"downloads":[{"count":4,"date":"2026-01-01"}],"versions":[{"bundled":[{"name":"graph","type":"panel"}],"hostVersion":"11","maintainers":null,"publisher":{"id":"p"},"version":"1.0.0"}]}}` {
		t.Fatal(r.Errors, err, string(got), checks.Load(), reads.Load())
	}
}

func TestRegistryConfig(t *testing.T) {
	t.Setenv("CMS_MARKETPLACE_REGISTRY", "")
	t.Setenv("CMS_MARKETPLACE_TRUST", "")
	t.Setenv("CMS_EXTENSIONS_LIMIT", "")
	t.Setenv("CMS_EXTENSIONS_LOCATION", "")
	m, err := configuredMarketplace(nil, nil)
	if err != nil || m.BaseURL != "https://registry.directus.io" || m.limit != -1 || m.downloadQuery != "?sandbox=true" {
		t.Fatal("marketplace defaults", err)
	}
	for _, item := range []struct{ key, value string }{{"CMS_EXTENSIONS_LOCATION", "s3"}, {"CMS_EXTENSIONS_LOCATION", "unknown"}, {"CMS_EXTENSIONS_LIMIT", "-1"}, {"CMS_EXTENSIONS_LIMIT", "2147483648"}, {"CMS_MARKETPLACE_TRUST", "any"}} {
		t.Run(item.value, func(t *testing.T) {
			t.Setenv(item.key, item.value)
			if _, err := configuredMarketplace(nil, nil); err == nil {
				t.Fatal(item)
			}
		})
	}
}
