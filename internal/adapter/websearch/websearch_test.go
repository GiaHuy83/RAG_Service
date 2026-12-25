package websearch_test

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"rag-service/internal/adapter/websearch"
)

func TestValidateDialIP_SSRFGuard(t *testing.T) {
	blocked := []string{
		"127.0.0.1",
		"10.0.0.5",
		"172.16.0.1",
		"192.168.1.10",
		"169.254.169.254",
		"100.64.0.1",
		"::1",
		"fc00::1",
		"fe80::1",
	}
	for _, raw := range blocked {
		ip := net.ParseIP(raw)
		if err := websearch.ValidateDialIP(ip); err == nil {
			t.Fatalf("expected SSRF guard to block %s", raw)
		}
	}

	allowed := []string{"8.8.8.8", "1.1.1.1", "142.250.190.46"}
	for _, raw := range allowed {
		ip := net.ParseIP(raw)
		if err := websearch.ValidateDialIP(ip); err != nil {
			t.Fatalf("expected SSRF guard to allow %s, got %v", raw, err)
		}
	}
}

func TestTavilyAndDDGAdapters(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/search" {
			_, _ = w.Write([]byte(`{"results":[{"title":"Go 1.24 Release","url":"https://go.dev/blog","content":"Go 1.24 brings Swiss Tables."}]}`))
			return
		}
		_, _ = w.Write([]byte(`<html><body><a class="result__a" href="https://example.org/news">News Item</a><a class="result__snippet">Snippet body</a></body></html>`))
	}))
	defer srv.Close()

	tav := websearch.NewTavilyWithURL("tvly-test", srv.URL, srv.Client())
	res, err := tav.Search(context.Background(), "Go 1.24", 3)
	if err != nil || len(res) != 1 || res[0].Engine != "tavily" {
		t.Fatalf("unexpected Tavily result: %+v err=%v", res, err)
	}

	ddg := websearch.NewDDGWithURL(srv.URL+"/html", srv.Client())
	dRes, err := ddg.Search(context.Background(), "news", 3)
	if err != nil || len(dRes) != 1 || dRes[0].URL != "https://example.org/news" {
		t.Fatalf("unexpected DDG result: %+v err=%v", dRes, err)
	}
}
