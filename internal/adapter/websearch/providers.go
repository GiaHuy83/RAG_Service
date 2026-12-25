package websearch

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"rag-service/internal/domain"
)

const maxWebBodyBytes = 256 << 10 // 256 KiB cap for Render Free memory safety

// Manager hot-swaps active WebSearchProvider from .env or /console DB config.
type Manager struct {
	mu       sync.RWMutex
	provider domain.WebSearchProvider
	client   *http.Client
}

func NewManager(client *http.Client) *Manager {
	if client == nil {
		client = SafeHTTPClient(4 * time.Second)
	}
	return &Manager{
		client:   client,
		provider: NewDDG(client),
	}
}

func (m *Manager) Configure(engine, apiKey string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	eng := strings.ToLower(strings.TrimSpace(engine))
	key := strings.TrimSpace(apiKey)
	switch {
	case (eng == "tavily" || (eng == "auto" && key != "")) && key != "":
		m.provider = NewTavily(key, m.client)
	case eng == "brave" && key != "":
		m.provider = NewBrave(key, m.client)
	case eng == "off" || eng == "native":
		m.provider = nil
	default:
		m.provider = NewDDG(m.client)
	}
}

func (m *Manager) SetProvider(p domain.WebSearchProvider) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.provider = p
}

func (m *Manager) ActiveEngine() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.provider == nil {
		return "native"
	}
	return m.provider.Name()
}

func (m *Manager) Search(ctx context.Context, query string, maxResults int) ([]domain.WebCitation, error) {
	m.mu.RLock()
	p := m.provider
	m.mu.RUnlock()
	if p == nil {
		return nil, nil
	}
	if maxResults <= 0 {
		maxResults = 3
	}
	if maxResults > 5 {
		maxResults = 5
	}
	return p.Search(ctx, query, maxResults)
}

func trimSnippet(s string, maxChars int) string {
	s = strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
	runes := []rune(s)
	if len(runes) <= maxChars {
		return s
	}
	return strings.TrimSpace(string(runes[:maxChars])) + "..."
}

// --- Tavily Search Adapter ---

type TavilyAdapter struct {
	apiKey  string
	baseURL string
	client  *http.Client
}

func NewTavily(apiKey string, client *http.Client) *TavilyAdapter {
	if client == nil {
		client = SafeHTTPClient(4 * time.Second)
	}
	return &TavilyAdapter{apiKey: apiKey, baseURL: "https://api.tavily.com", client: client}
}

func NewTavilyWithURL(apiKey, baseURL string, client *http.Client) *TavilyAdapter {
	t := NewTavily(apiKey, client)
	if baseURL != "" {
		t.baseURL = strings.TrimRight(baseURL, "/")
	}
	return t
}

func (t *TavilyAdapter) Name() string { return "tavily" }

func (t *TavilyAdapter) Search(ctx context.Context, query string, maxResults int) ([]domain.WebCitation, error) {
	raw, _ := json.Marshal(map[string]any{
		"api_key":      t.apiKey,
		"query":        query,
		"search_depth": "basic",
		"max_results":  maxResults,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.baseURL+"/search", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := t.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxWebBodyBytes))
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("tavily HTTP %d", resp.StatusCode)
	}
	var parsed struct {
		Results []struct {
			Title   string `json:"title"`
			URL     string `json:"url"`
			Content string `json:"content"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, err
	}
	out := make([]domain.WebCitation, 0, len(parsed.Results))
	for _, r := range parsed.Results {
		out = append(out, domain.WebCitation{
			Title:   trimSnippet(r.Title, 140),
			URL:     r.URL,
			Snippet: trimSnippet(r.Content, 700),
			Engine:  "tavily",
		})
	}
	return out, nil
}

// --- Brave Search Adapter ---

type BraveAdapter struct {
	apiKey  string
	baseURL string
	client  *http.Client
}

func NewBrave(apiKey string, client *http.Client) *BraveAdapter {
	if client == nil {
		client = SafeHTTPClient(4 * time.Second)
	}
	return &BraveAdapter{apiKey: apiKey, baseURL: "https://api.search.brave.com", client: client}
}

func (b *BraveAdapter) Name() string { return "brave" }

func (b *BraveAdapter) Search(ctx context.Context, query string, maxResults int) ([]domain.WebCitation, error) {
	u := fmt.Sprintf("%s/res/v1/web/search?q=%s&count=%d", b.baseURL, url.QueryEscape(query), maxResults)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Subscription-Token", b.apiKey)
	req.Header.Set("Accept", "application/json")
	resp, err := b.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxWebBodyBytes))
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("brave HTTP %d", resp.StatusCode)
	}
	var parsed struct {
		Web struct {
			Results []struct {
				Title       string `json:"title"`
				URL         string `json:"url"`
				Description string `json:"description"`
			} `json:"results"`
		} `json:"web"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, err
	}
	out := make([]domain.WebCitation, 0, len(parsed.Web.Results))
	for _, r := range parsed.Web.Results {
		out = append(out, domain.WebCitation{
			Title:   trimSnippet(r.Title, 140),
			URL:     r.URL,
			Snippet: trimSnippet(r.Description, 700),
			Engine:  "brave",
		})
	}
	return out, nil
}

// --- DuckDuckGo Lite Fallback Adapter (Zero API Key) ---

type DDGAdapter struct {
	baseURL string
	client  *http.Client
}

func NewDDG(client *http.Client) *DDGAdapter {
	if client == nil {
		client = SafeHTTPClient(4 * time.Second)
	}
	return &DDGAdapter{baseURL: "https://html.duckduckgo.com/html/", client: client}
}

func NewDDGWithURL(baseURL string, client *http.Client) *DDGAdapter {
	d := NewDDG(client)
	if baseURL != "" {
		d.baseURL = baseURL
	}
	return d
}

func (d *DDGAdapter) Name() string { return "ddg" }

var (
	ddgLinkRe    = regexp.MustCompile(`(?is)<a[^>]*class="[^"]*result__a[^"]*"[^>]*href="([^"]+)"[^>]*>(.*?)</a>`)
	ddgSnippetRe = regexp.MustCompile(`(?is)<a[^>]*class="[^"]*result__snippet[^"]*"[^>]*>(.*?)</a>|<td[^>]*class="[^"]*result-snippet[^"]*"[^>]*>(.*?)</td>`)
	htmlTagRe    = regexp.MustCompile(`<[^>]+>`)
)

func stripTags(s string) string {
	return strings.TrimSpace(html.UnescapeString(htmlTagRe.ReplaceAllString(s, " ")))
}

func (d *DDGAdapter) Search(ctx context.Context, query string, maxResults int) ([]domain.WebCitation, error) {
	u := d.baseURL + "?q=" + url.QueryEscape(query)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "CorePlatform-RAG/2.0")
	resp, err := d.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxWebBodyBytes))
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("ddg HTTP %d", resp.StatusCode)
	}
	htmlStr := string(body)
	links := ddgLinkRe.FindAllStringSubmatch(htmlStr, maxResults)
	snippets := ddgSnippetRe.FindAllStringSubmatch(htmlStr, maxResults)

	out := make([]domain.WebCitation, 0, len(links))
	for i, m := range links {
		rawURL := html.UnescapeString(m[1])
		if strings.Contains(rawURL, "uddg=") {
			if parsed, err := url.Parse(rawURL); err == nil {
				if target := parsed.Query().Get("uddg"); target != "" {
					rawURL = target
				}
			}
		}
		snip := ""
		if i < len(snippets) {
			snip = stripTags(snippets[i][1] + " " + snippets[i][2])
		}
		out = append(out, domain.WebCitation{
			Title:   trimSnippet(stripTags(m[2]), 140),
			URL:     rawURL,
			Snippet: trimSnippet(snip, 650),
			Engine:  "ddg",
		})
	}
	return out, nil
}
