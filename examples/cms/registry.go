package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"gitee.com/ichaly/gql2sql/extensions/openapi"
)

//go:embed registry.yaml
var registryDocument []byte

type marketplace struct {
	openapi.Source
	client        *http.Client
	describe      openapi.Lookup
	downloadQuery string
	limit         int
	store         *objects
}

func registryAdmin(ctx context.Context) bool {
	who, _ := ctx.Value(identity{}).(session)
	return who.role == "admin" && who.id != "" && who.share == ""
}

func configuredMarketplace(transport http.RoundTripper, store *objects) (*marketplace, error) {
	trust := os.Getenv("CMS_MARKETPLACE_TRUST")
	if trust != "" && trust != "sandbox" && trust != "all" {
		return nil, errors.New("CMS_MARKETPLACE_TRUST 必须为 sandbox 或 all")
	}
	base := os.Getenv("CMS_MARKETPLACE_REGISTRY")
	if base == "" {
		base = "https://registry.directus.io"
	}
	market := registry(strings.TrimRight(base, "/"), transport, trust == "all")
	if location := os.Getenv("CMS_EXTENSIONS_LOCATION"); location != "" {
		if location != "s3" || store == nil {
			return nil, errors.New("CMS_EXTENSIONS_LOCATION 仅支持已配置的 s3")
		}
		market.store = store
	}
	if value := os.Getenv("CMS_EXTENSIONS_LIMIT"); value != "" {
		n, err := strconv.ParseInt(value, 10, 32)
		if err != nil || n < 0 {
			return nil, errors.New("CMS_EXTENSIONS_LIMIT 必须为非负整数")
		}
		market.limit = int(n)
	}
	return market, nil
}

func registry(base string, transport http.RoundTripper, allowAll bool) *marketplace {
	client := http.Client{Timeout: 10 * time.Second, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	// Share a successful compatibility check only within this registry instance.
	var mu sync.Mutex
	var expires time.Time
	m := &marketplace{client: &client, limit: -1}
	list := openapi.Query{Name: "registryExtensions"}
	if !allowAll {
		list.Fixed = map[string]any{"sandbox": true}
		m.downloadQuery = "?sandbox=true"
	}
	var once sync.Once
	m.Source = openapi.Source{
		Document: registryDocument, BaseURL: base, Transport: transport,
		Queries: map[string]openapi.Query{
			"listRegistryExtensions":    list,
			"describeRegistryExtension": {Name: "registryExtension", Envelope: "data", Bind: func(read openapi.Lookup) { once.Do(func() { m.describe = read }) }},
			"getRegistryAccount":        {Name: "registryAccount", Envelope: "data"},
		},
		Authorize: func(ctx context.Context, _ string, _ map[string]any) (openapi.Authorization, error) {
			if !registryAdmin(ctx) {
				return openapi.Authorization{}, unavailable
			}
			mu.Lock()
			defer mu.Unlock()
			if time.Now().Before(expires) {
				return openapi.Authorization{}, nil
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/version", nil)
			if err != nil {
				return openapi.Authorization{}, err
			}
			resp, err := client.Do(req)
			if err != nil {
				return openapi.Authorization{}, err
			}
			defer resp.Body.Close()
			var info struct{ Version string }
			body, err := io.ReadAll(io.LimitReader(resp.Body, 4097))
			if err != nil || resp.StatusCode != http.StatusOK || len(body) > 4096 || json.Unmarshal(body, &info) != nil || info.Version != "2024-01-29" {
				return openapi.Authorization{}, unavailable
			}
			expires = time.Now().Add(6 * time.Hour)
			return openapi.Authorization{}, nil
		},
	}
	return m
}
