package service

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync"
	"time"

	"rag-service/internal/domain"
)

type nsIndexItem struct {
	entries   []domain.DocumentIndexEntry
	expiresAt time.Time
}

// NamespaceIndexCache keeps lightweight DocumentIndexEntry metadata in RAM (<1ms TOC)
// and tracks monotonic per-namespace versions to keep QueryResponseLRU strictly fresh.
type NamespaceIndexCache struct {
	mu       sync.RWMutex
	items    map[string]nsIndexItem
	versions map[string]uint64
	ttl      time.Duration
	maxNS    int
}

func NewNamespaceIndexCache(ttl time.Duration, maxNS int) *NamespaceIndexCache {
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	if maxNS <= 0 {
		maxNS = 64
	}
	return &NamespaceIndexCache{
		items:    make(map[string]nsIndexItem),
		versions: make(map[string]uint64),
		ttl:      ttl,
		maxNS:    maxNS,
	}
}

func (c *NamespaceIndexCache) Version(ns string) uint64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.versions[ns]
}

func (c *NamespaceIndexCache) Get(ns string) ([]domain.DocumentIndexEntry, uint64, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	ver := c.versions[ns]
	it, ok := c.items[ns]
	if !ok || time.Now().After(it.expiresAt) {
		return nil, ver, false
	}
	out := make([]domain.DocumentIndexEntry, len(it.entries))
	copy(out, it.entries)
	return out, ver, true
}

func (c *NamespaceIndexCache) Set(ns string, entries []domain.DocumentIndexEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.items) >= c.maxNS {
		now := time.Now()
		for k, v := range c.items {
			if now.After(v.expiresAt) {
				delete(c.items, k)
			}
		}
		if len(c.items) >= c.maxNS {
			for k := range c.items {
				delete(c.items, k)
				break
			}
		}
	}
	cp := make([]domain.DocumentIndexEntry, len(entries))
	copy(cp, entries)
	c.items[ns] = nsIndexItem{entries: cp, expiresAt: time.Now().Add(c.ttl)}
}

func (c *NamespaceIndexCache) Invalidate(ns string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ns == "" {
		c.items = make(map[string]nsIndexItem)
		for k := range c.versions {
			c.versions[k]++
		}
		return
	}
	delete(c.items, ns)
	c.versions[ns]++
}

type embedCacheEntry struct {
	vec       []float32
	expiresAt time.Time
}

// EmbeddingLRU caches normalized query embeddings to save external API round-trips.
type EmbeddingLRU struct {
	mu      sync.Mutex
	items   map[string]embedCacheEntry
	order   []string
	maxSize int
	ttl     time.Duration
}

func NewEmbeddingLRU(maxSize int, ttl time.Duration) *EmbeddingLRU {
	if maxSize <= 0 {
		maxSize = 256
	}
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}
	return &EmbeddingLRU{
		items:   make(map[string]embedCacheEntry),
		maxSize: maxSize,
		ttl:     ttl,
	}
}

func embedCacheKey(provider, query string) string {
	norm := strings.ToLower(strings.TrimSpace(query))
	sum := sha256.Sum256([]byte(provider + "|" + norm))
	return hex.EncodeToString(sum[:16])
}

func (e *EmbeddingLRU) Get(provider, query string) ([]float32, bool) {
	key := embedCacheKey(provider, query)
	e.mu.Lock()
	defer e.mu.Unlock()
	it, ok := e.items[key]
	if !ok || time.Now().After(it.expiresAt) {
		delete(e.items, key)
		return nil, false
	}
	cp := make([]float32, len(it.vec))
	copy(cp, it.vec)
	return cp, true
}

func (e *EmbeddingLRU) Set(provider, query string, vec []float32) {
	if len(vec) == 0 {
		return
	}
	key := embedCacheKey(provider, query)
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, exists := e.items[key]; !exists && len(e.order) >= e.maxSize {
		oldest := e.order[0]
		e.order = e.order[1:]
		delete(e.items, oldest)
	}
	cp := make([]float32, len(vec))
	copy(cp, vec)
	e.items[key] = embedCacheEntry{vec: cp, expiresAt: time.Now().Add(e.ttl)}
	e.order = append(e.order, key)
}

type queryCacheEntry struct {
	resp      domain.QueryResponse
	expiresAt time.Time
}

// QueryResponseLRU caches full RAG answers partitioned by (namespace, version, roleScopeHash, queryHash).
type QueryResponseLRU struct {
	mu      sync.Mutex
	items   map[string]queryCacheEntry
	order   []string
	maxSize int
	ttl     time.Duration
}

func NewQueryResponseLRU(maxSize int, ttl time.Duration) *QueryResponseLRU {
	if maxSize <= 0 {
		maxSize = 128
	}
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}
	return &QueryResponseLRU{
		items:   make(map[string]queryCacheEntry),
		maxSize: maxSize,
		ttl:     ttl,
	}
}

func (q *QueryResponseLRU) Get(key string) (*domain.QueryResponse, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	it, ok := q.items[key]
	if !ok || time.Now().After(it.expiresAt) {
		delete(q.items, key)
		return nil, false
	}
	cp := it.resp
	cp.CacheHit = true
	cp.LatencyMs = 1
	return &cp, true
}

func (q *QueryResponseLRU) Set(key string, resp *domain.QueryResponse) {
	if resp == nil {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if _, exists := q.items[key]; !exists && len(q.order) >= q.maxSize {
		oldest := q.order[0]
		q.order = q.order[1:]
		delete(q.items, oldest)
	}
	cp := *resp
	cp.CacheHit = false
	q.items[key] = queryCacheEntry{resp: cp, expiresAt: time.Now().Add(q.ttl)}
	q.order = append(q.order, key)
}
