package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/gql-go/graphql"
)

// Only operator-selected, public file origins belong here. Never forward
// credentials, follow redirects or use the host's HTTP proxy.
func registerImports(cfg *engine.Config, d catalog.Dialect, raw string) error {
	if raw == "" {
		return nil
	}
	origins := map[string]bool{}
	for part := range strings.SplitSeq(raw, ",") {
		origin := strings.TrimSpace(part)
		u, err := url.Parse(origin)
		if err != nil || u.Hostname() == "" || strings.Contains(u.Host, "*") || origin != u.Scheme+"://"+u.Host || u.User != nil ||
			(u.Scheme != "https" && !(u.Scheme == "http" && u.Hostname() == "127.0.0.1" && u.Port() != "")) {
			return errors.New("invalid CMS_IMPORT_ORIGINS")
		}
		origins[origin] = true
	}
	client := http.Client{
		Timeout:       10 * time.Second,
		Transport:     &http.Transport{DisableCompression: true, MaxResponseHeaderBytes: 32 << 10, IdleConnTimeout: 30 * time.Second, MaxConnsPerHost: 4},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	result := gql.NewObject(gql.ObjectConfig{Name: "ImportedFile", Fields: gql.Fields{
		"sha256":   {Type: gql.NewNonNull(gql.String), Description: "原始字节摘要，作为 assets.fileData 的输入。"},
		"size":     {Type: gql.NewNonNull(gql.Int), Description: "原件字节数。"},
		"mimeType": {Type: gql.NewNonNull(gql.String), Description: "根据文件内容识别的类型。"},
	}})
	cfg.Actions["importFile"] = engine.Action{
		Resource: "AppAssets", Type: gql.NewNonNull(result),
		Description: "从宿主允许的来源取得单个文件，暂存到当前账号。使用返回的 sha256 保存或取消上传。",
		Args:        gql.FieldConfigArgument{"url": {Type: gql.NewNonNull(gql.String), Description: "完整文件网址，不支持重定向或登录凭证。"}},
		Run: func(ctx context.Context, r engine.Runner, g engine.Grant, a map[string]any) (any, error) {
			who := ctx.Value(identity{}).(session)
			source := a["url"].(string)
			if !who.edit || who.id == "" || who.tenant != g.Tenant || len(source) > 4096 {
				return nil, invalidUpload
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
			if err != nil || req.URL.User != nil || req.URL.Fragment != "" || !origins[req.URL.Scheme+"://"+req.URL.Host] {
				return nil, invalidUpload
			}
			resp, err := client.Do(req)
			if err != nil {
				return nil, invalidUpload
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK || resp.ContentLength > maxFile || resp.Header.Get("Content-Encoding") != "" {
				return nil, invalidUpload
			}
			var data []byte
			if resp.ContentLength >= 0 {
				data = make([]byte, resp.ContentLength)
				_, err = io.ReadFull(resp.Body, data)
			} else {
				data, err = io.ReadAll(io.LimitReader(resp.Body, maxFile+1))
			}
			if err != nil || len(data) == 0 || len(data) > maxFile {
				return nil, invalidUpload
			}
			kind := fileType(data)
			if kind == "" {
				return nil, invalidUpload
			}
			hash := digest(data)
			key, err := uploadKey(ctx, hash)
			if err != nil {
				return nil, err
			}
			if err = beginUpload(ctx, r, d, key, len(data), len(data), true); err != nil {
				return nil, err
			}
			if err = saveParts(ctx, r, d, key, 0, data); err != nil {
				return nil, err
			}
			return map[string]any{"sha256": hash, "size": len(data), "mimeType": kind}, nil
		},
	}
	return nil
}
