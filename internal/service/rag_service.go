package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"rag-service/internal/adapter/ai"
	"rag-service/internal/adapter/ai/claude"
	"rag-service/internal/adapter/ai/gemini"
	"rag-service/internal/adapter/ai/openai"
	"rag-service/internal/chunker"
	"rag-service/internal/domain"
)

const defaultRAGSystemPrompt = `You are a precise, grounded RAG AI Assistant.
Answer the user's question strictly based on the provided CONTEXT passages below.
- Cite sources inline using bracketed numbers like [1], [2] matching the context passage numbers.
- If the context does not contain enough information to answer, clearly state that the knowledge base does not cover this topic instead of fabricating facts.
- Reply in the same language as the user's question.`

// RAGService orchestrates document chunking, vector embedding, hybrid retrieval (RRF),
// grounded multi-AI generation, and dynamic AI provider key management.
type RAGService struct {
	repo                domain.RAGRepository
	registry            *ai.Registry
	defaultChunkSize    int
	defaultChunkOverlap int
	defaultTopK         int
	logger              *slog.Logger
}

func NewRAGService(
	repo domain.RAGRepository,
	registry *ai.Registry,
	defaultChunkSize, defaultChunkOverlap, defaultTopK int,
	logger *slog.Logger,
) *RAGService {
	if defaultChunkSize <= 0 {
		defaultChunkSize = 800
	}
	if defaultChunkOverlap < 0 {
		defaultChunkOverlap = 150
	}
	if defaultTopK <= 0 {
		defaultTopK = 5
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &RAGService{
		repo:                repo,
		registry:            registry,
		defaultChunkSize:    defaultChunkSize,
		defaultChunkOverlap: defaultChunkOverlap,
		defaultTopK:         defaultTopK,
		logger:              logger,
	}
}

func (s *RAGService) HealthCheck(ctx context.Context) error { return s.repo.Ping(ctx) }
func (s *RAGService) ActiveProviders() []string             { return s.registry.List() }
func (s *RAGService) Defaults() (string, string)            { return s.registry.Defaults() }

// IngestDocument chunks a document semantically (heading-aware recursive splitter with overlap),
// generates 768-dim vector embeddings via the configured embedding provider (if enabled),
// and persists the document + chunks atomically.
func (s *RAGService) IngestDocument(ctx context.Context, req domain.IngestDocumentRequest) (*domain.Document, error) {
	req.Title = strings.TrimSpace(req.Title)
	req.Content = strings.TrimSpace(req.Content)
	if req.Title == "" || req.Content == "" {
		return nil, fmt.Errorf("%w: title and content are required", domain.ErrInvalidInput)
	}
	if strings.TrimSpace(req.Namespace) == "" {
		req.Namespace = "default"
	}
	if strings.TrimSpace(req.Source) == "" {
		req.Source = "manual"
	}
	if strings.TrimSpace(req.ContentType) == "" {
		req.ContentType = "text/markdown"
	}
	if req.ChunkSize <= 0 {
		req.ChunkSize = s.defaultChunkSize
	}
	if req.ChunkOverlap <= 0 {
		req.ChunkOverlap = s.defaultChunkOverlap
	}

	segments := chunker.Split(req.Content, chunker.Options{
		ChunkSize:    req.ChunkSize,
		ChunkOverlap: req.ChunkOverlap,
	})
	if len(segments) == 0 {
		return nil, fmt.Errorf("%w: content produced zero chunks", domain.ErrInvalidInput)
	}

	var embedProv domain.AIProvider
	embedProviderName := ""
	if !strings.EqualFold(strings.TrimSpace(req.EmbedProvider), "none") {
		if ep, embedErr := s.registry.GetEmbed(req.EmbedProvider); embedErr == nil && ep != nil {
			embedProv = ep
			embedProviderName = ep.Name()
		}
	}

	chunks := make([]domain.Chunk, 0, len(segments))
	for _, seg := range segments {
		var vec []float32
		if embedProv != nil {
			embedInput := seg.Content
			if seg.Heading != "" {
				embedInput = seg.Heading + "\n" + seg.Content
			}
			v, err := embedProv.Embed(ctx, embedInput)
			if err != nil {
				return nil, fmt.Errorf("embedding chunk %d via %s failed: %w", seg.Index, embedProv.Name(), err)
			}
			vec = v
		}
		chunks = append(chunks, domain.Chunk{
			Namespace:     req.Namespace,
			ChunkIndex:    seg.Index,
			Heading:       seg.Heading,
			Content:       seg.Content,
			TokenEstimate: seg.TokenEstimate,
			Embedding:     vec,
			Metadata:      req.Metadata,
		})
	}

	outline := ExtractOutlineFromSegments(segments)
	catPath := NormalizeCategoryPath(req.CategoryPath)
	crossPaths := NormalizeCrossPaths(catPath, req.CrossPaths)
	summary := strings.TrimSpace(req.Summary)

	if req.AutoClassify {
		autoCat, autoCross, autoSum := s.autoClassifyDocument(ctx, req.ChatProvider, req.Title, req.Content, outline, req.Namespace)
		if strings.TrimSpace(req.CategoryPath) == "" {
			catPath = autoCat
		}
		if len(crossPaths) == 0 {
			crossPaths = NormalizeCrossPaths(catPath, autoCross)
		}
		if summary == "" {
			summary = autoSum
		}
	}
	if summary == "" {
		summary = BuildFallbackSummary(req.Content, outline)
	}

	sum := sha256.Sum256([]byte(req.Content))
	now := time.Now().UTC()
	doc := &domain.Document{
		ID:            "doc_" + randomHex(10),
		Namespace:     req.Namespace,
		Title:         req.Title,
		Source:        req.Source,
		ContentType:   req.ContentType,
		ContentHash:   hex.EncodeToString(sum[:]),
		ChunkCount:    len(chunks),
		CharCount:     utf8.RuneCountInString(req.Content),
		ChunkSize:     req.ChunkSize,
		ChunkOverlap:  req.ChunkOverlap,
		EmbedProvider: embedProviderName,
		CategoryPath:  catPath,
		CrossPaths:    crossPaths,
		Summary:       summary,
		TOCOutline:    outline,
		Metadata:      req.Metadata,
		CreatedAt:     now,
		UpdatedAt:     now,
	}

	if err := s.repo.SaveDocumentWithChunks(ctx, doc, chunks); err != nil {
		return nil, err
	}

	s.logger.Info("document ingested",
		"document_id", doc.ID,
		"namespace", doc.Namespace,
		"chunks", doc.ChunkCount,
		"embed_provider", embedProviderName,
	)
	return doc, nil
}

// Search performs Hybrid Retrieval (pgvector Cosine Similarity + PostgreSQL FTS via RRF).
func (s *RAGService) Search(ctx context.Context, req domain.SearchRequest) ([]domain.RetrievedChunk, string, string, error) {
	req.Query = strings.TrimSpace(req.Query)
	if req.Query == "" {
		return nil, "", "", fmt.Errorf("%w: query is required", domain.ErrInvalidInput)
	}
	if req.Namespace == "" {
		req.Namespace = "default"
	}
	if req.TopK <= 0 {
		req.TopK = s.defaultTopK
	}

	var queryVec []float32
	embedProvName := ""
	mode := "keyword_fts"

	if embedProv, err := s.registry.GetEmbed(req.EmbedProvider); err == nil && embedProv != nil {
		vec, err := embedProv.Embed(ctx, req.Query)
		if err != nil {
			s.logger.Warn("query embedding failed, falling back to keyword FTS", "provider", embedProv.Name(), "err", err)
		} else {
			queryVec = vec
			embedProvName = embedProv.Name()
			mode = "hybrid_rrf"
		}
	}

	hits, err := s.repo.HybridSearch(ctx, req.Namespace, req.Query, queryVec, req.TopK)
	if err != nil {
		return nil, mode, embedProvName, err
	}

	if req.MinScore > 0 {
		filtered := make([]domain.RetrievedChunk, 0, len(hits))
		for _, h := range hits {
			if h.RRFScore >= req.MinScore || h.VectorScore >= req.MinScore {
				filtered = append(filtered, h)
			}
		}
		hits = filtered
	}
	return hits, mode, embedProvName, nil
}

// Query executes the full RAG pipeline:
// 1. Hybrid Retrieve top-K relevant chunks (pgvector cosine + FTS RRF)
// 2. Build numbered citation context prompt
// 3. Call the selected AI provider (Gemini / OpenAI / Claude / OpenAI-Compatible)
func (s *RAGService) Query(ctx context.Context, req domain.QueryRequest) (*domain.QueryResponse, error) {
	start := time.Now()
	req.Query = strings.TrimSpace(req.Query)
	if req.Query == "" {
		return nil, fmt.Errorf("%w: query is required", domain.ErrInvalidInput)
	}
	if req.Namespace == "" {
		req.Namespace = "default"
	}
	if req.TopK <= 0 {
		req.TopK = s.defaultTopK
	}

	chatProv, err := s.registry.GetChat(req.Provider)
	if err != nil {
		return nil, err
	}

	strategy := strings.ToLower(strings.TrimSpace(req.RetrievalStrategy))
	var hits []domain.RetrievedChunk
	var mode, embedProvName string
	var treeTrace []string
	var contextTokensEst int

	switch strategy {
	case "tree_index":
		hits, treeTrace, contextTokensEst, err = s.retrieveViaTreeIndex(ctx, req, chatProv)
		if err != nil {
			return nil, err
		}
		mode = "tree_index"
	case "auto":
		if strings.EqualFold(req.EmbedProvider, "none") {
			hits, treeTrace, contextTokensEst, err = s.retrieveViaTreeIndex(ctx, req, chatProv)
			if err != nil {
				return nil, err
			}
			mode = "tree_index"
		} else {
			if _, embErr := s.registry.GetEmbed(req.EmbedProvider); embErr != nil {
				hits, treeTrace, contextTokensEst, err = s.retrieveViaTreeIndex(ctx, req, chatProv)
				if err != nil {
					return nil, err
				}
				mode = "tree_index"
			} else {
				hits, treeTrace, contextTokensEst, err = s.retrieveViaTreeIndex(ctx, req, chatProv)
				if err == nil && len(hits) > 0 {
					mode = "tree_index"
				} else {
					hits, mode, embedProvName, err = s.Search(ctx, domain.SearchRequest{
						Query:         req.Query,
						Namespace:     req.Namespace,
						TopK:          req.TopK,
						EmbedProvider: req.EmbedProvider,
					})
					if err != nil {
						return nil, err
					}
				}
			}
		}
	default:
		hits, mode, embedProvName, err = s.Search(ctx, domain.SearchRequest{
			Query:         req.Query,
			Namespace:     req.Namespace,
			TopK:          req.TopK,
			EmbedProvider: req.EmbedProvider,
		})
		if err != nil {
			return nil, err
		}
	}

	if contextTokensEst == 0 {
		for _, h := range hits {
			contextTokensEst += h.TokenEstimate
		}
	}

	var ctxBuilder strings.Builder
	ctxBuilder.WriteString("CONTEXT:\n")
	if len(hits) == 0 {
		ctxBuilder.WriteString("(No matching documents found in the knowledge base.)\n")
	} else {
		for i, h := range hits {
			header := fmt.Sprintf("[%d] Source: %s", i+1, h.DocumentTitle)
			if h.Heading != "" {
				header += " > " + h.Heading
			}
			ctxBuilder.WriteString(header + "\n")
			ctxBuilder.WriteString(h.Content + "\n\n")
		}
	}

	sysPrompt := strings.TrimSpace(req.SystemPrompt)
	if sysPrompt == "" {
		sysPrompt = defaultRAGSystemPrompt
	}

	messages := make([]domain.ChatMessage, 0, len(req.History)+1)
	messages = append(messages, req.History...)
	messages = append(messages, domain.ChatMessage{
		Role:    "user",
		Content: ctxBuilder.String() + "\nQUESTION:\n" + req.Query,
	})

	temp := 0.2
	if req.Temperature != nil {
		temp = *req.Temperature
	}

	res, err := chatProv.Chat(ctx, domain.ChatRequest{
		Model:        req.Model,
		SystemPrompt: sysPrompt,
		Messages:     messages,
		Temperature:  temp,
	})
	if err != nil {
		return nil, err
	}

	if hits == nil {
		hits = []domain.RetrievedChunk{}
	}
	return &domain.QueryResponse{
		Answer:           res.Content,
		Provider:         chatProv.Name(),
		Model:            res.Model,
		EmbedProvider:    embedProvName,
		RetrievalMode:    mode,
		TreeTrace:        treeTrace,
		ContextTokensEst: contextTokensEst,
		Citations:        hits,
		LatencyMs:        time.Since(start).Milliseconds(),
	}, nil
}

// --- Document & Console Management ---

func (s *RAGService) ListDocuments(ctx context.Context, namespace, search string, limit, offset int) ([]*domain.Document, int64, error) {
	return s.repo.ListDocuments(ctx, namespace, search, limit, offset)
}

func (s *RAGService) ListDocumentChunks(ctx context.Context, documentID string) ([]domain.Chunk, error) {
	return s.repo.ListDocumentChunks(ctx, documentID)
}

func (s *RAGService) DeleteDocument(ctx context.Context, id string) error {
	return s.repo.DeleteDocument(ctx, id)
}

func (s *RAGService) GetStats(ctx context.Context) (*domain.RAGStats, error) {
	return s.repo.GetStats(ctx)
}

func (s *RAGService) ListProviderConfigs(ctx context.Context) ([]domain.ProviderConfigRecord, error) {
	saved, err := s.repo.ListProviderConfigs(ctx)
	if err != nil {
		return nil, err
	}
	byName := make(map[string]domain.ProviderConfigRecord, len(saved))
	for _, r := range saved {
		byName[r.Provider] = r
	}
	defChat, defEmbed := s.registry.Defaults()
	activeSet := make(map[string]bool)
	for _, p := range s.registry.List() {
		activeSet[p] = true
	}

	supported := []string{"gemini", "openai", "claude", "openai_compat"}
	out := make([]domain.ProviderConfigRecord, 0, len(supported))
	for _, name := range supported {
		rec, ok := byName[name]
		if !ok {
			rec = domain.ProviderConfigRecord{
				Provider:       name,
				Enabled:        activeSet[name],
				IsDefaultChat:  defChat == name,
				IsDefaultEmbed: defEmbed == name,
				Config:         defaultProviderFields(name),
			}
		}
		masked := make(map[string]string, len(rec.Config))
		for k, v := range rec.Config {
			if k == "api_key" && v != "" {
				masked[k] = maskSecret(v)
			} else {
				masked[k] = v
			}
		}
		rec.Config = masked
		out = append(out, rec)
	}
	return out, nil
}

func (s *RAGService) SaveProviderConfig(ctx context.Context, providerName string, enabled, defChat, defEmbed bool, incoming map[string]string) error {
	name := strings.ToLower(strings.TrimSpace(providerName))
	if name != "gemini" && name != "openai" && name != "claude" && name != "openai_compat" {
		return fmt.Errorf("%w: unsupported AI provider %q", domain.ErrInvalidInput, providerName)
	}

	merged := defaultProviderFields(name)
	if existing, err := s.repo.GetProviderConfig(ctx, name); err == nil {
		for k, v := range existing.Config {
			merged[k] = v
		}
	}
	for k, v := range incoming {
		trimmed := strings.TrimSpace(v)
		if k == "api_key" && (trimmed == "" || strings.Contains(trimmed, "••••")) {
			continue
		}
		merged[k] = trimmed
	}

	rec := domain.ProviderConfigRecord{
		Provider:       name,
		Enabled:        enabled,
		IsDefaultChat:  defChat,
		IsDefaultEmbed: defEmbed,
		Config:         merged,
	}
	if err := s.repo.UpsertProviderConfig(ctx, rec); err != nil {
		return err
	}
	s.applyProviderConfig(rec)
	return nil
}

func (s *RAGService) LoadProvidersFromDB(ctx context.Context) error {
	configs, err := s.repo.ListProviderConfigs(ctx)
	if err != nil {
		return err
	}
	for _, rec := range configs {
		s.applyProviderConfig(rec)
	}
	return nil
}

func (s *RAGService) applyProviderConfig(rec domain.ProviderConfigRecord) {
	if !rec.Enabled {
		s.registry.Unregister(rec.Provider)
		return
	}
	httpClient := &http.Client{Timeout: 120 * time.Second}
	switch rec.Provider {
	case "gemini":
		s.registry.Register(gemini.New(gemini.Config{
			BaseURL:    rec.Config["base_url"],
			APIKey:     rec.Config["api_key"],
			ChatModel:  rec.Config["chat_model"],
			EmbedModel: rec.Config["embed_model"],
		}, httpClient), rec.IsDefaultChat, rec.IsDefaultEmbed)
	case "openai":
		s.registry.Register(openai.New(openai.Config{
			ProviderName: "openai",
			BaseURL:      rec.Config["base_url"],
			APIKey:       rec.Config["api_key"],
			ChatModel:    rec.Config["chat_model"],
			EmbedModel:   rec.Config["embed_model"],
		}, httpClient), rec.IsDefaultChat, rec.IsDefaultEmbed)
	case "claude":
		s.registry.Register(claude.New(claude.Config{
			BaseURL:   rec.Config["base_url"],
			APIKey:    rec.Config["api_key"],
			ChatModel: rec.Config["chat_model"],
		}, httpClient), rec.IsDefaultChat, false)
	case "openai_compat":
		s.registry.Register(openai.New(openai.Config{
			ProviderName: "openai_compat",
			BaseURL:      rec.Config["base_url"],
			APIKey:       rec.Config["api_key"],
			ChatModel:    rec.Config["chat_model"],
			EmbedModel:   rec.Config["embed_model"],
		}, httpClient), rec.IsDefaultChat, rec.IsDefaultEmbed)
	}
	s.logger.Info("AI provider hot-reloaded", "provider", rec.Provider, "default_chat", rec.IsDefaultChat, "default_embed", rec.IsDefaultEmbed)
}

func defaultProviderFields(name string) map[string]string {
	switch name {
	case "gemini":
		return map[string]string{
			"base_url":    "https://generativelanguage.googleapis.com",
			"api_key":     "",
			"chat_model":  "gemini-2.5-flash",
			"embed_model": "text-embedding-004",
		}
	case "openai":
		return map[string]string{
			"base_url":    "https://api.openai.com/v1",
			"api_key":     "",
			"chat_model":  "gpt-4o-mini",
			"embed_model": "text-embedding-3-small",
		}
	case "claude":
		return map[string]string{
			"base_url":   "https://api.anthropic.com",
			"api_key":    "",
			"chat_model": "claude-3-5-sonnet-latest",
		}
	case "openai_compat":
		return map[string]string{
			"base_url":    "https://openrouter.ai/api/v1",
			"api_key":     "",
			"chat_model":  "openai/gpt-4o-mini",
			"embed_model": "",
		}
	default:
		return map[string]string{}
	}
}

func maskSecret(s string) string {
	if len(s) <= 8 {
		return "••••••••"
	}
	return s[:4] + "••••" + s[len(s)-4:]
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
