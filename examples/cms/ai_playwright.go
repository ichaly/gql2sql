//go:build cms_playwright

package main

import (
	"net/http"
	"net/url"
	"os"

	"gitee.com/ichaly/gql2sql/extensions/ai"
)

// Only the isolated browser fixture uses provider-native file references.
// Restrict all HTTPS requests in that peer to its loopback model server.
type localModel string

func (my localModel) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host != "api.openai.com" || r.Header.Get("Authorization") != "Bearer fixture" {
		return nil, unavailable
	}
	req := r.Clone(r.Context())
	req.URL.Scheme, req.URL.Host, req.Host = "http", string(my), string(my)
	req.Header.Del("Authorization")
	return http.DefaultTransport.RoundTrip(req)
}
func init() {
	if os.Getenv("CMS_AI_MODEL") != "fixture-pdf" {
		return
	}
	endpoint, err := url.Parse(os.Getenv("CMS_AI_ENDPOINT"))
	if err != nil || endpoint.Scheme != "http" || endpoint.Hostname() != "127.0.0.1" || endpoint.Port() == "" || endpoint.User != nil {
		panic("invalid fixture address")
	}
	http.DefaultTransport.(*http.Transport).RegisterProtocol("https", localModel(endpoint.Host))
	os.Setenv("CMS_AI_ENDPOINT", ai.OpenAIChat)
	os.Setenv("CMS_AI_KEY", "fixture")
}
