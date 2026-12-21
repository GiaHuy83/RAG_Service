package memory

import (
	"context"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"rag-service/internal/domain"
)

// Store is an in-memory RAGRepository supporting real Cosine Similarity + Keyword RRF
// for unit tests and local runs without Postgres.
type Store struct {
	mu              sync.RWMutex
	docs            map[string]*domain.Document
	chunks          map[string][]domain.Chunk // document_id -> chunks
	nextChunkID     int64
	providerConfigs map[string]domain.ProviderConfigRecord
}

func New() *Store {
	return &Store{
		docs:            make(map[string]*domain.Document),
		chunks:          make(map[string][]domain.Chunk),
		providerConfigs: make(map[string]domain.ProviderConfigRecord),
	}
}

func (s *Store) Ping(_ context.Context) error { return nil }

func (s *Store) SaveDocumentWithChunks(_ context.Context, doc *domain.Document, chunks []domain.Chunk) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := *doc
	s.docs[doc.ID] = &cp
	stored := make([]domain.Chunk, len(chunks))
	for i, c := range chunks {
		s.nextChunkID++
		c.ID = s.nextChunkID
		c.DocumentID = doc.ID
		c.DocumentTitle = doc.Title
		c.Namespace = doc.Namespace
		c.CreatedAt = time.Now().UTC()
		stored[i] = c
	}
	s.chunks[doc.ID] = stored
	return nil
}

func (s *Store) GetDocument(_ context.Context, id string) (*domain.Document, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	d, ok := s.docs[id]
	if !ok {
		return nil, domain.ErrDocumentNotFound
	}
	cp := *d
	return &cp, nil
}

func (s *Store) ListDocuments(_ context.Context, namespace, search string, limit, offset int) ([]*domain.Document, int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ns := strings.TrimSpace(namespace)
	q := strings.ToLower(strings.TrimSpace(search))
	var matched []*domain.Document
	for _, d := range s.docs {
		if ns != "" && d.Namespace != ns {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(d.Title), q) && !strings.Contains(strings.ToLower(d.ID), q) {
			continue
		}
		cp := *d
		matched = append(matched, &cp)
	}
	sort.Slice(matched, func(i, j int) bool { return matched[i].CreatedAt.After(matched[j].CreatedAt) })
	total := int64(len(matched))
	if offset < 0 {
		offset = 0
	}
	if offset >= len(matched) {
		return []*domain.Document{}, total, nil
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	end := offset + limit
	if end > len(matched) {
		end = len(matched)
	}
	return matched[offset:end], total, nil
}

func (s *Store) ListDocumentChunks(_ context.Context, documentID string) ([]domain.Chunk, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	list := s.chunks[documentID]
	out := make([]domain.Chunk, len(list))
	copy(out, list)
	return out, nil
}

func (s *Store) DeleteDocument(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.docs[id]; !ok {
		return domain.ErrDocumentNotFound
	}
	delete(s.docs, id)
	delete(s.chunks, id)
	return nil
}

func (s *Store) GetStats(_ context.Context) (*domain.RAGStats, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	stats := &domain.RAGStats{DocumentCount: int64(len(s.docs))}
	nsSet := make(map[string]struct{})
	for _, d := range s.docs {
		nsSet[d.Namespace] = struct{}{}
	}
	stats.Namespaces = int64(len(nsSet))
	for _, list := range s.chunks {
		stats.ChunkCount += int64(len(list))
		for _, c := range list {
			if len(c.Embedding) > 0 {
				stats.EmbeddedChunks++
			}
		}
	}
	return stats, nil
}

func (s *Store) HybridSearch(_ context.Context, namespace, queryText string, queryEmbedding []float32, topK int) ([]domain.RetrievedChunk, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if topK <= 0 {
		topK = 5
	}
	ns := strings.TrimSpace(namespace)
	if ns == "" {
		ns = "default"
	}

	var all []domain.Chunk
	for _, list := range s.chunks {
		for _, c := range list {
			if c.Namespace == ns {
				all = append(all, c)
			}
		}
	}

	tokens := strings.Fields(strings.ToLower(queryText))
	type scored struct {
		chunk  domain.Chunk
		vscore float64
		kscore float64
	}
	items := make([]scored, 0, len(all))
	for _, c := range all {
		vs := 0.0
		if len(queryEmbedding) > 0 && len(c.Embedding) == len(queryEmbedding) {
			vs = cosineSimilarity(queryEmbedding, c.Embedding)
		}
		ks := keywordScore(strings.ToLower(c.Heading+" "+c.Content), tokens)
		if vs > 0 || ks > 0 {
			items = append(items, scored{chunk: c, vscore: vs, kscore: ks})
		}
	}

	// Compute RRF ranks
	vecOrder := make([]int, len(items))
	kwOrder := make([]int, len(items))
	for i := range items {
		vecOrder[i] = i
		kwOrder[i] = i
	}
	sort.Slice(vecOrder, func(i, j int) bool { return items[vecOrder[i]].vscore > items[vecOrder[j]].vscore })
	sort.Slice(kwOrder, func(i, j int) bool { return items[kwOrder[i]].kscore > items[kwOrder[j]].kscore })

	vecRank := make(map[int]int, len(items))
	kwRank := make(map[int]int, len(items))
	for r, idx := range vecOrder {
		if items[idx].vscore > 0 {
			vecRank[idx] = r + 1
		}
	}
	for r, idx := range kwOrder {
		if items[idx].kscore > 0 {
			kwRank[idx] = r + 1
		}
	}

	results := make([]domain.RetrievedChunk, 0, len(items))
	for i, it := range items {
		rrf := 0.0
		if r, ok := vecRank[i]; ok {
			rrf += 1.0 / (60.0 + float64(r))
		}
		if r, ok := kwRank[i]; ok {
			rrf += 1.0 / (60.0 + float64(r))
		}
		results = append(results, domain.RetrievedChunk{
			Chunk:       it.chunk,
			VectorScore: it.vscore,
			KeywordRank: it.kscore,
			RRFScore:    rrf,
		})
	}

	sort.Slice(results, func(i, j int) bool {
		if results[i].RRFScore != results[j].RRFScore {
			return results[i].RRFScore > results[j].RRFScore
		}
		return results[i].VectorScore > results[j].VectorScore
	})
	if len(results) > topK {
		results = results[:topK]
	}
	return results, nil
}

func (s *Store) UpsertProviderConfig(_ context.Context, rec domain.ProviderConfigRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rec.IsDefaultChat {
		for k, v := range s.providerConfigs {
			v.IsDefaultChat = false
			s.providerConfigs[k] = v
		}
	}
	if rec.IsDefaultEmbed {
		for k, v := range s.providerConfigs {
			v.IsDefaultEmbed = false
			s.providerConfigs[k] = v
		}
	}
	key := strings.ToLower(strings.TrimSpace(rec.Provider))
	rec.Provider = key
	rec.UpdatedAt = time.Now().UTC()
	cp := rec
	cp.Config = make(map[string]string, len(rec.Config))
	for k, v := range rec.Config {
		cp.Config[k] = v
	}
	s.providerConfigs[key] = cp
	return nil
}

func (s *Store) GetProviderConfig(_ context.Context, provider string) (*domain.ProviderConfigRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.providerConfigs[strings.ToLower(strings.TrimSpace(provider))]
	if !ok {
		return nil, domain.ErrProviderNotFound
	}
	cp := rec
	cp.Config = make(map[string]string, len(rec.Config))
	for k, v := range rec.Config {
		cp.Config[k] = v
	}
	return &cp, nil
}

func (s *Store) ListProviderConfigs(_ context.Context) ([]domain.ProviderConfigRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]domain.ProviderConfigRecord, 0, len(s.providerConfigs))
	for _, r := range s.providerConfigs {
		cp := r
		cp.Config = make(map[string]string, len(r.Config))
		for k, v := range r.Config {
			cp.Config[k] = v
		}
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Provider < out[j].Provider })
	return out, nil
}

func cosineSimilarity(a, b []float32) float64 {
	var dot, normA, normB float64
	for i := range a {
		fa, fb := float64(a[i]), float64(b[i])
		dot += fa * fb
		normA += fa * fa
		normB += fb * fb
	}
	if normA == 0 || normB == 0 {
		return 0
	}
	return dot / (math.Sqrt(normA) * math.Sqrt(normB))
}

func keywordScore(text string, tokens []string) float64 {
	if len(tokens) == 0 {
		return 0
	}
	hits := 0
	for _, tok := range tokens {
		if len(tok) >= 2 && strings.Contains(text, tok) {
			hits++
		}
	}
	return float64(hits) / float64(len(tokens))
}
