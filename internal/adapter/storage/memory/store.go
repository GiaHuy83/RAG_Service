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
	rolePolicies    map[string]domain.RolePolicy // "ns|role" -> policy
}

func New() *Store {
	return &Store{
		docs:            make(map[string]*domain.Document),
		chunks:          make(map[string][]domain.Chunk),
		providerConfigs: make(map[string]domain.ProviderConfigRecord),
		rolePolicies:    make(map[string]domain.RolePolicy),
	}
}

func (s *Store) Ping(_ context.Context) error { return nil }

func cloneStringSlice(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func cloneDoc(d *domain.Document) *domain.Document {
	cp := *d
	cp.CrossPaths = cloneStringSlice(d.CrossPaths)
	cp.TOCOutline = cloneStringSlice(d.TOCOutline)
	cp.AllowedRoles = cloneStringSlice(d.AllowedRoles)
	if len(cp.AllowedRoles) == 0 {
		cp.AllowedRoles = []string{"*"}
	}
	if len(d.Metadata) > 0 {
		cp.Metadata = make(map[string]string, len(d.Metadata))
		for k, v := range d.Metadata {
			cp.Metadata[k] = v
		}
	}
	return &cp
}

func (s *Store) SaveDocumentWithChunks(_ context.Context, doc *domain.Document, chunks []domain.Chunk) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(doc.CategoryPath) == "" {
		doc.CategoryPath = "general"
	}
	if len(doc.AllowedRoles) == 0 {
		doc.AllowedRoles = []string{"*"}
	}
	s.docs[doc.ID] = cloneDoc(doc)
	stored := make([]domain.Chunk, len(chunks))
	for i, c := range chunks {
		s.nextChunkID++
		c.ID = s.nextChunkID
		c.DocumentID = doc.ID
		c.DocumentTitle = doc.Title
		c.Source = doc.Source
		c.Namespace = doc.Namespace
		if len(c.AllowedRoles) == 0 {
			c.AllowedRoles = cloneStringSlice(doc.AllowedRoles)
		}
		c.CreatedAt = time.Now().UTC()
		stored[i] = c
	}
	s.chunks[doc.ID] = stored
	return nil
}

func (s *Store) UpsertDocumentWithChunks(ctx context.Context, doc *domain.Document, chunks []domain.Chunk) error {
	return s.SaveDocumentWithChunks(ctx, doc, chunks)
}

func (s *Store) UpdateDocumentPermissions(_ context.Context, id string, allowedRoles []string, categoryPath *string) (*domain.Document, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.docs[id]
	if !ok {
		return nil, domain.ErrDocumentNotFound
	}
	roles := cloneStringSlice(allowedRoles)
	if len(roles) == 0 {
		roles = []string{"*"}
	}
	d.AllowedRoles = roles
	if categoryPath != nil && strings.TrimSpace(*categoryPath) != "" {
		d.CategoryPath = strings.TrimSpace(*categoryPath)
	}
	d.UpdatedAt = time.Now().UTC()
	chunks := s.chunks[id]
	for i := range chunks {
		chunks[i].AllowedRoles = cloneStringSlice(roles)
	}
	s.chunks[id] = chunks
	return cloneDoc(d), nil
}

func (s *Store) GetDocumentBySource(_ context.Context, namespace, source string) (*domain.Document, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ns := strings.TrimSpace(namespace)
	if ns == "" {
		ns = "default"
	}
	var best *domain.Document
	for _, d := range s.docs {
		if d.Namespace == ns && d.Source == source {
			if best == nil || d.UpdatedAt.After(best.UpdatedAt) {
				best = d
			}
		}
	}
	if best == nil {
		return nil, domain.ErrDocumentNotFound
	}
	return cloneDoc(best), nil
}

func (s *Store) GetDocument(_ context.Context, id string) (*domain.Document, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	d, ok := s.docs[id]
	if !ok {
		return nil, domain.ErrDocumentNotFound
	}
	return cloneDoc(d), nil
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
		matched = append(matched, cloneDoc(d))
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

func (s *Store) ListChunksByDocuments(_ context.Context, documentIDs []string) (map[string][]domain.Chunk, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string][]domain.Chunk, len(documentIDs))
	for _, id := range documentIDs {
		list := s.chunks[id]
		if len(list) == 0 {
			continue
		}
		cp := make([]domain.Chunk, len(list))
		copy(cp, list)
		out[id] = cp
	}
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
	catSet := make(map[string]struct{})
	for _, d := range s.docs {
		nsSet[d.Namespace] = struct{}{}
		cat := d.CategoryPath
		if cat == "" {
			cat = "general"
		}
		catSet[cat] = struct{}{}
	}
	stats.Namespaces = int64(len(nsSet))
	stats.CategoryCount = int64(len(catSet))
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

func pathMatchesPrefix(p, prefix string) bool {
	return p == prefix || strings.HasPrefix(p, prefix+"/")
}

func toIndexEntry(d *domain.Document, isCrossRef bool) domain.DocumentIndexEntry {
	cat := d.CategoryPath
	if cat == "" {
		cat = "general"
	}
	return domain.DocumentIndexEntry{
		ID:           d.ID,
		Namespace:    d.Namespace,
		Title:        d.Title,
		Source:       d.Source,
		CategoryPath: cat,
		CrossPaths:   cloneStringSlice(d.CrossPaths),
		Summary:      d.Summary,
		TOCOutline:   cloneStringSlice(d.TOCOutline),
		SearchTokens: d.SearchTokens,
		AllowedRoles: cloneStringSlice(d.AllowedRoles),
		ChunkCount:   d.ChunkCount,
		CharCount:    d.CharCount,
		IsCrossRef:   isCrossRef,
		UpdatedAt:    d.UpdatedAt,
	}
}

func (s *Store) ListNamespaceIndex(_ context.Context, namespace, pathPrefix string) ([]domain.DocumentIndexEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ns := strings.TrimSpace(namespace)
	if ns == "" {
		ns = "default"
	}
	prefix := strings.Trim(strings.TrimSpace(pathPrefix), "/")

	var out []domain.DocumentIndexEntry
	for _, d := range s.docs {
		if d.Namespace != ns {
			continue
		}
		cat := d.CategoryPath
		if cat == "" {
			cat = "general"
		}
		if prefix == "" {
			out = append(out, toIndexEntry(d, false))
			continue
		}
		if pathMatchesPrefix(cat, prefix) {
			out = append(out, toIndexEntry(d, false))
			continue
		}
		matchedCross := false
		for _, xp := range d.CrossPaths {
			if pathMatchesPrefix(xp, prefix) {
				matchedCross = true
				break
			}
		}
		if matchedCross {
			out = append(out, toIndexEntry(d, true))
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].CategoryPath != out[j].CategoryPath {
			return out[i].CategoryPath < out[j].CategoryPath
		}
		return out[i].Title < out[j].Title
	})
	return out, nil
}

func (s *Store) SearchDocumentIndex(_ context.Context, namespace, query string, limit int) ([]domain.DocumentIndexEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ns := strings.TrimSpace(namespace)
	if ns == "" {
		ns = "default"
	}
	if limit <= 0 || limit > 50 {
		limit = 15
	}
	tokens := strings.Fields(strings.ToLower(strings.TrimSpace(query)))
	if len(tokens) == 0 {
		return []domain.DocumentIndexEntry{}, nil
	}

	var results []domain.DocumentIndexEntry
	for _, d := range s.docs {
		if d.Namespace != ns {
			continue
		}
		titleLower := strings.ToLower(d.Title + " " + d.Source)
		catLower := strings.ToLower(d.CategoryPath + " " + strings.Join(d.CrossPaths, " "))
		tocLower := strings.ToLower(strings.Join(d.TOCOutline, " ") + " " + d.SearchTokens)
		sumLower := strings.ToLower(d.Summary)

		score := 0.0
		for _, tok := range tokens {
			if len(tok) < 2 {
				continue
			}
			if strings.Contains(titleLower, tok) {
				score += 3.0
			}
			if strings.Contains(catLower, tok) {
				score += 2.0
			}
			if strings.Contains(tocLower, tok) {
				score += 2.0
			}
			if strings.Contains(sumLower, tok) {
				score += 1.5
			}
		}
		if score > 0 {
			entry := toIndexEntry(d, false)
			entry.Score = score
			results = append(results, entry)
		}
	}

	sort.Slice(results, func(i, j int) bool {
		if results[i].Score != results[j].Score {
			return results[i].Score > results[j].Score
		}
		return results[i].UpdatedAt.After(results[j].UpdatedAt)
	})
	if len(results) > limit {
		results = results[:limit]
	}
	return results, nil
}

func (s *Store) HybridSearch(ctx context.Context, namespace, queryText string, queryEmbedding []float32, topK int) ([]domain.RetrievedChunk, error) {
	return s.HybridSearchScoped(ctx, namespace, queryText, queryEmbedding, topK, domain.AccessScope{BypassRBAC: true})
}

func memRoleAllowed(docRoles []string, scope domain.AccessScope, catPath string) bool {
	if scope.BypassRBAC {
		return true
	}
	roleMatched := false
	if len(docRoles) == 0 {
		roleMatched = true
	} else {
		for _, dr := range docRoles {
			if dr == "*" {
				roleMatched = true
				break
			}
			for _, cr := range scope.CallerRoles {
				if strings.EqualFold(dr, cr) {
					roleMatched = true
					break
				}
			}
			if roleMatched {
				break
			}
		}
	}
	if !roleMatched {
		return false
	}
	c := strings.Trim(strings.ToLower(strings.TrimSpace(catPath)), "/")
	if c == "" {
		c = "general"
	}
	for _, dp := range scope.DeniedPrefixes {
		d := strings.Trim(strings.ToLower(strings.TrimSpace(dp)), "/")
		if d != "" && (c == d || strings.HasPrefix(c, d+"/")) {
			return false
		}
	}
	if len(scope.AllowedPrefixes) == 0 {
		return true
	}
	for _, ap := range scope.AllowedPrefixes {
		a := strings.Trim(strings.ToLower(strings.TrimSpace(ap)), "/")
		if a == "*" || a == "" || c == a || strings.HasPrefix(c, a+"/") {
			return true
		}
	}
	return false
}

func (s *Store) HybridSearchScoped(_ context.Context, namespace, queryText string, queryEmbedding []float32, topK int, scope domain.AccessScope) ([]domain.RetrievedChunk, error) {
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
	for docID, list := range s.chunks {
		doc := s.docs[docID]
		catPath := "general"
		var docRoles []string
		if doc != nil {
			catPath = doc.CategoryPath
			docRoles = doc.AllowedRoles
		}
		if !memRoleAllowed(docRoles, scope, catPath) {
			continue
		}
		for _, c := range list {
			if c.Namespace == ns {
				if len(c.AllowedRoles) > 0 && !memRoleAllowed(c.AllowedRoles, scope, catPath) {
					continue
				}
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
		ks := keywordScore(strings.ToLower(c.Heading+" "+c.Symbol+" "+c.SearchTokens+" "+c.Content), tokens)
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

func (s *Store) UpsertRolePolicy(_ context.Context, policy domain.RolePolicy) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ns := strings.TrimSpace(policy.Namespace)
	if ns == "" {
		ns = "default"
	}
	role := strings.ToLower(strings.TrimSpace(policy.Role))
	policy.Namespace = ns
	policy.Role = role
	policy.UpdatedAt = time.Now().UTC()
	if len(policy.AllowedPrefixes) == 0 {
		policy.AllowedPrefixes = []string{"*"}
	}
	s.rolePolicies[ns+"|"+role] = policy
	return nil
}

func (s *Store) ListRolePolicies(_ context.Context, namespace string) ([]domain.RolePolicy, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ns := strings.TrimSpace(namespace)
	var out []domain.RolePolicy
	for _, p := range s.rolePolicies {
		if ns != "" && p.Namespace != ns {
			continue
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Role < out[j].Role })
	return out, nil
}

func (s *Store) DeleteRolePolicy(_ context.Context, namespace, role string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ns := strings.TrimSpace(namespace)
	if ns == "" {
		ns = "default"
	}
	delete(s.rolePolicies, ns+"|"+strings.ToLower(strings.TrimSpace(role)))
	return nil
}
