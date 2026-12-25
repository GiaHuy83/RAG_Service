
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
	"sync"
	"time"
	"unicode/utf8"

	"rag-service/internal/adapter/ai"
	"rag-service/internal/adapter/ai/claude"
	"rag-service/internal/adapter/ai/gemini"
	"rag-service/internal/adapter/ai/openai"
	"rag-service/internal/adapter/classifier/laya"
	"rag-service/internal/adapter/filesvc"
	"rag-service/internal/adapter/websearch"
	"rag-service/internal/chunker"
	"rag-service/internal/domain"
)

const defaultRAGSystemPrompt = `You are a precise, grounded RAG AI Assistant.
Answer the user's question strictly based on the provided context below.
- Cite internal knowledge passages inline using [KB-1], [KB-2] and live web results using [WEB-1], [WEB-2].
- Prioritize INTERNAL KNOWLEDGE BASE over LIVE WEB RESULTS whenever the question concerns internal rules, products, or project code.
- If neither source contains enough information to answer, clearly state that the knowledge base does not cover this topic instead of fabricating facts.
- Reply in the same language as the user's question.`

// RAGService orchestrates adaptive/code chunking, vector embedding, hybrid retrieval (RRF),
// zero-LLM tree routing, RBAC scope enforcement, web search toggle, and multi-AI generation.
type RAGService struct {
	repo                    domain.RAGRepository
	registry                *ai.Registry
	defaultChunkSize        int
	defaultChunkOverlap     int
	defaultTopK             int
	defaultMaxContextTokens int
	defaultRouterModel      string
	logger                  *slog.Logger

	indexCache *NamespaceIndexCache
	embedCache *EmbeddingLRU
	queryCache *QueryResponseLRU
	webSearch  *websearch.Manager

	configMu   sync.RWMutex
	classifier domain.DecisionClassifier
	fileClient domain.FileStorageClient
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
		repo:                    repo,
		registry:                registry,
		defaultChunkSize:        defaultChunkSize,
		defaultChunkOverlap:     defaultChunkOverlap,
		defaultTopK:             defaultTopK,
		defaultMaxContextTokens: 2200,
		logger:                  logger,
		indexCache:              NewNamespaceIndexCache(5*time.Minute, 64),
		embedCache:              NewEmbeddingLRU(256, 30*time.Minute),
		queryCache:              NewQueryResponseLRU(128, 10*time.Minute),
		webSearch:               websearch.NewManager(nil),
	}
}

func (s *RAGService) WithWebSearch(ws *websearch.Manager) *RAGService {
	if ws != nil {
		s.webSearch = ws
	}
	return s
}

func (s *RAGService) WithClassifier(cl domain.DecisionClassifier) *RAGService {
	s.configMu.Lock()
	s.classifier = cl
	s.configMu.Unlock()
	return s
}

func (s *RAGService) WithFileClient(fc domain.FileStorageClient) *RAGService {
	s.configMu.Lock()
	s.fileClient = fc
	s.configMu.Unlock()
	return s
}

func (s *RAGService) getClassifier() domain.DecisionClassifier {
	s.configMu.RLock()
	defer s.configMu.RUnlock()
	return s.classifier
}

func (s *RAGService) getFileClient() domain.FileStorageClient {
	s.configMu.RLock()
	defer s.configMu.RUnlock()
	return s.fileClient
}

func (s *RAGService) FileStorageEnabled() bool {
	fc := s.getFileClient()
	return fc != nil && fc.Enabled()
}

func (s *RAGService) WithDefaults(routerModel string, maxContextTokens int) *RAGService {
	s.defaultRouterModel = strings.TrimSpace(routerModel)
	if maxContextTokens > 0 {
		s.defaultMaxContextTokens = maxContextTokens
	}
	return s
}

func (s *RAGService) ActiveWebSearchEngine() string {
	if s.webSearch == nil {
		return "native"
	}
	return s.webSearch.ActiveEngine()
}

func (s *RAGService) HealthCheck(ctx context.Context) error { return s.repo.Ping(ctx) }
func (s *RAGService) ActiveProviders() []string             { return s.registry.List() }
func (s *RAGService) Defaults() (string, string)            { return s.registry.Defaults() }

// IngestDocument chunks a document semantically (heading-aware recursive splitter with overlap),
// generates 768-dim vector embeddings via the configured embedding provider (if enabled),
// and persists the document + chunks atomically.
func (s *RAGService) IngestDocument(ctx context.Context, req domain.IngestDocumentRequest) (*domain.Document, error) {
	req.Title = strings.TrimSpace(StripInvisibleUnicode(req.Title))
	rawSignals := DetectDocumentInjectionSignals(req.Content)
	req.Content = strings.TrimSpace(StripInvisibleUnicode(req.Content))
	if req.Title == "" || req.Content == "" {
		return nil, fmt.Errorf("%w: title and content are required", domain.ErrInvalidInput)
	}
	if len(rawSignals) > 0 {
		if req.Metadata == nil {
			req.Metadata = map[string]string{}
		}
		req.Metadata["security_flag"] = "suspected_prompt_injection"
		req.Metadata["security_signals"] = strings.Join(rawSignals, ",")
		s.logger.Warn("ingested document contains suspected prompt injection signals",
			"title", req.Title,
			"source", req.Source,
			"signals", rawSignals,
		)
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
	if req.ChunkSize == 0 {
		req.ChunkSize = s.defaultChunkSize
	} else if req.ChunkSize < 800 || req.ChunkSize > 1200 {
		return nil, fmt.Errorf("%w: chunk_size must be between 800 and 1200 characters (got %d)", domain.ErrInvalidInput, req.ChunkSize)
	}
	overlap := s.defaultChunkOverlap
	if req.ChunkOverlap != nil {
		if *req.ChunkOverlap < 0 {
			overlap = s.defaultChunkOverlap
		} else {
			overlap = *req.ChunkOverlap
		}
	}
	if overlap >= req.ChunkSize {
		overlap = req.ChunkSize / 5
	}

	sum := sha256.Sum256([]byte(req.Content))
	contentHash := hex.EncodeToString(sum[:])

	var existingDoc *domain.Document
	if req.UpsertBySource && req.Source != "" {
		if ex, err := s.repo.GetDocumentBySource(ctx, req.Namespace, req.Source); err == nil && ex != nil {
			if ex.ContentHash == contentHash {
				return ex, nil
			}
			existingDoc = ex
		}
	}

	segments := chunker.Split(req.Content, chunker.Options{
		ChunkSize:    req.ChunkSize,
		ChunkOverlap: overlap,
		Filename:     req.Source,
		ContentType:  req.ContentType,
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

	allowedRoles := NormalizeAllowedRoles(req.AllowedRoles)

	var vectors [][]float32
	if embedProv != nil {
		embedInputs := make([]string, len(segments))
		for i, seg := range segments {
			if seg.Heading != "" {
				embedInputs[i] = seg.Heading + "\n" + seg.Content
			} else {
				embedInputs[i] = seg.Content
			}
		}
		var embErr error
		vectors, embErr = s.embedSegments(ctx, embedProv, embedInputs)
		if embErr != nil {
			return nil, fmt.Errorf("embedding chunks via %s failed: %w", embedProv.Name(), embErr)
		}
	}

	chunks := make([]domain.Chunk, 0, len(segments))
	for i, seg := range segments {
		var vec []float32
		if i < len(vectors) {
			vec = vectors[i]
		}
		chunks = append(chunks, domain.Chunk{
			Namespace:     req.Namespace,
			Source:        req.Source,
			ChunkIndex:    seg.Index,
			Heading:       seg.Heading,
			Symbol:        seg.Symbol,
			LineStart:     seg.LineStart,
			LineEnd:       seg.LineEnd,
			Content:       seg.Content,
			SearchTokens:  seg.SearchTokens,
			AllowedRoles:  allowedRoles,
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

	now := time.Now().UTC()
	docID := "doc_" + randomHex(10)
	createdAt := now
	if existingDoc != nil {
		docID = existingDoc.ID
		createdAt = existingDoc.CreatedAt
	}
	searchTokens := chunker.SplitCodeIdentifiers(req.Title + " " + req.Source + " " + catPath + " " + strings.Join(outline, " "))

	doc := &domain.Document{
		ID:            docID,
		Namespace:     req.Namespace,
		Title:         req.Title,
		Source:        req.Source,
		ContentType:   req.ContentType,
		ContentHash:   contentHash,
		ChunkCount:    len(chunks),
		CharCount:     utf8.RuneCountInString(req.Content),
		ChunkSize:     req.ChunkSize,
		ChunkOverlap:  overlap,
		EmbedProvider: embedProviderName,
		CategoryPath:  catPath,
		CrossPaths:    crossPaths,
		Summary:       summary,
		TOCOutline:    outline,
		SearchTokens:  searchTokens,
		AllowedRoles:  allowedRoles,
		Metadata:      req.Metadata,
		CreatedAt:     createdAt,
		UpdatedAt:     now,
	}

	if existingDoc != nil {
		if err := s.repo.UpsertDocumentWithChunks(ctx, doc, chunks); err != nil {
			return nil, err
		}
	} else {
		if err := s.repo.SaveDocumentWithChunks(ctx, doc, chunks); err != nil {
			return nil, err
		}
	}
	if s.indexCache != nil {
		s.indexCache.Invalidate(doc.Namespace)
	}

	s.logger.Info("document ingested",
		"document_id", doc.ID,
		"namespace", doc.Namespace,
		"chunks", doc.ChunkCount,
		"embed_provider", embedProviderName,
	)
	return doc, nil
}

func (s *RAGService) embedSegments(ctx context.Context, embedProv domain.AIProvider, inputs []string) ([][]float32, error) {
	if len(inputs) == 0 {
		return nil, nil
	}
	if be, ok := embedProv.(domain.BatchEmbedder); ok {
		vecs, err := be.EmbedBatch(ctx, inputs)
		if err == nil && len(vecs) == len(inputs) {
			return vecs, nil
		}
		if err != nil {
			s.logger.Warn("batch embedding failed, falling back to concurrent single embeds", "provider", embedProv.Name(), "err", err)
		}
	}

	out := make([][]float32, len(inputs))
	const workers = 4
	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup
	var firstErr error
	var errOnce sync.Once

	for i, text := range inputs {
		wg.Add(1)
		go func(idx int, txt string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			v, err := embedProv.Embed(ctx, txt)
			if err != nil {
				errOnce.Do(func() { firstErr = err })
				return
			}
			out[idx] = v
		}(i, text)
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	return out, nil
}

// Search performs RBAC-scoped Hybrid Retrieval (pgvector Cosine Similarity + PostgreSQL FTS via RRF).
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

	scope, err := s.ResolveEffectiveScope(ctx, req.Namespace, req.CallerRoles, req.Scope)
	if err != nil {
		return nil, "", "", err
	}

	var queryVec []float32
	embedProvName := ""
	mode := "keyword_fts"

	if !strings.EqualFold(strings.TrimSpace(req.EmbedProvider), "none") {
		if embedProv, err := s.registry.GetEmbed(req.EmbedProvider); err == nil && embedProv != nil {
			embedProvName = embedProv.Name()
			if s.embedCache != nil {
				if cachedVec, ok := s.embedCache.Get(embedProvName, req.Query); ok {
					queryVec = cachedVec
					mode = "hybrid_rrf"
				}
			}
			if len(queryVec) == 0 {
				vec, err := embedProv.Embed(ctx, req.Query)
				if err != nil {
					s.logger.Warn("query embedding failed, falling back to keyword FTS", "provider", embedProvName, "err", err)
				} else {
					queryVec = vec
					mode = "hybrid_rrf"
					if s.embedCache != nil {
						s.embedCache.Set(embedProvName, req.Query, vec)
					}
				}
			}
		}
	}

	hits, err := s.repo.HybridSearchScoped(ctx, req.Namespace, req.Query, queryVec, req.TopK, scope)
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
// 1. Resolve RBAC AccessScope & check role-partitioned QueryResponseLRU
// 2. Retrieve internal KB (Zero-LLM System-1 Gate / Tree-Index / Hybrid RRF) + optional Web Search (off | fallback | always)
// 3. Coalesce overlapping chunks, enforce token & history budgets, and call AI provider with Dual-Source Grounding
func (s *RAGService) Query(ctx context.Context, req domain.QueryRequest) (*domain.QueryResponse, error) {
	start := time.Now()
	req.Query = strings.TrimSpace(req.Query)
	if req.Query == "" {
		return nil, fmt.Errorf("%w: query is required", domain.ErrInvalidInput)
	}
	// Layer 1: Direct Prompt Injection Guard on query & user history
	var securityWarnings []string
	qGuard := InspectDirectPromptInjection(req.Query)
	if qGuard.Blocked {
		s.logger.Warn("blocked direct prompt injection attempt",
			"namespace", req.Namespace,
			"risk_score", qGuard.RiskScore,
			"signals", qGuard.Signals,
		)
		return nil, fmt.Errorf("%w: detected %s", domain.ErrPromptInjection, strings.Join(qGuard.Signals, ", "))
	}
	req.Query = strings.TrimSpace(qGuard.Sanitized)
	if len(qGuard.Signals) > 0 {
		securityWarnings = append(securityWarnings, qGuard.Signals...)
	}
	for i := range req.History {
		hGuard := InspectDirectPromptInjection(req.History[i].Content)
		if hGuard.Blocked {
			s.logger.Warn("blocked prompt injection in chat history", "role", req.History[i].Role, "signals", hGuard.Signals)
			return nil, fmt.Errorf("%w: detected %s in history", domain.ErrPromptInjection, strings.Join(hGuard.Signals, ", "))
		}
		if strings.EqualFold(req.History[i].Role, "user") {
			req.History[i].Content = hGuard.Sanitized
		} else {
			// Also sanitize non-user (assistant) history turns against spoofed indirect directives
			cleanHist, mod := SanitizeUntrustedContext(hGuard.Sanitized)
			req.History[i].Content = cleanHist
			if mod {
				securityWarnings = append(securityWarnings, "history_context_sanitized")
			}
		}
	}
	if req.Namespace == "" {
		req.Namespace = "default"
	}
	if req.TopK <= 0 {
		req.TopK = s.defaultTopK
	}

	scope, err := s.ResolveEffectiveScope(ctx, req.Namespace, req.CallerRoles, req.Scope)
	if err != nil {
		return nil, err
	}

	webMode := strings.ToLower(strings.TrimSpace(req.WebSearchMode))
	if webMode == "" {
		webMode = "off"
	}
	if webMode != "off" && webMode != "fallback" && webMode != "always" {
		return nil, fmt.Errorf("%w: invalid web_search_mode %q (expected off | fallback | always)", domain.ErrInvalidInput, req.WebSearchMode)
	}
	if scope.AllowWebSearch != nil && !*scope.AllowWebSearch {
		webMode = "off"
	}

	chatProv, err := s.registry.GetChat(req.Provider)
	if err != nil {
		return nil, err
	}

	strategy := strings.ToLower(strings.TrimSpace(req.RetrievalStrategy))
	nsVer := uint64(0)
	if s.indexCache != nil {
		nsVer = s.indexCache.Version(req.Namespace)
	}
	qCacheKey := ""
	if len(req.History) == 0 && req.Temperature == nil && s.queryCache != nil {
		rawKey := fmt.Sprintf("%s|%d|%s|%s|%s|%s|%s|%d|%s",
			req.Namespace, nsVer, ScopeCacheKey(scope), chatProv.Name(), req.Model, strategy, webMode, req.TopK, strings.ToLower(req.Query))
		sum := sha256.Sum256([]byte(rawKey))
		qCacheKey = hex.EncodeToString(sum[:16])
		if cachedResp, ok := s.queryCache.Get(qCacheKey); ok {
			return cachedResp, nil
		}
	}

	// Parallel web search launch when web_search_mode == "always"
	type webResult struct {
		cites []domain.WebCitation
		err   error
	}
	var webCh chan webResult
	webMax := req.WebMaxResults
	if webMax <= 0 {
		webMax = 3
	}
	if webMode == "always" && s.webSearch != nil && s.webSearch.ActiveEngine() != "native" {
		webCh = make(chan webResult, 1)
		go func() {
			wctx, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()
			cites, werr := s.webSearch.Search(wctx, req.Query, webMax)
			webCh <- webResult{cites: cites, err: werr}
		}()
	}

	var hits []domain.RetrievedChunk
	var mode, embedProvName string
	var treeTrace []string
	var contextTokensEst int

	switch strategy {
	case "tree_index":
		hits, treeTrace, contextTokensEst, err = s.retrieveViaTreeIndex(ctx, req, chatProv, scope)
		if err != nil {
			return nil, err
		}
		mode = "tree_index"
	case "auto":
		if strings.EqualFold(req.EmbedProvider, "none") {
			hits, treeTrace, contextTokensEst, err = s.retrieveViaTreeIndex(ctx, req, chatProv, scope)
			if err != nil {
				return nil, err
			}
			mode = "tree_index"
		} else if _, embErr := s.registry.GetEmbed(req.EmbedProvider); embErr != nil {
			hits, treeTrace, contextTokensEst, err = s.retrieveViaTreeIndex(ctx, req, chatProv, scope)
			if err != nil {
				return nil, err
			}
			mode = "tree_index"
		} else {
			hits, treeTrace, contextTokensEst, err = s.retrieveViaTreeIndex(ctx, req, chatProv, scope)
			if err == nil && len(hits) > 0 {
				mode = "tree_index"
			} else {
				hits, mode, embedProvName, err = s.Search(ctx, domain.SearchRequest{
					Query:         req.Query,
					Namespace:     req.Namespace,
					TopK:          req.TopK,
					EmbedProvider: req.EmbedProvider,
					Scope:         &scope,
				})
				if err != nil {
					return nil, err
				}
			}
		}
	default:
		hits, mode, embedProvName, err = s.Search(ctx, domain.SearchRequest{
			Query:         req.Query,
			Namespace:     req.Namespace,
			TopK:          req.TopK,
			EmbedProvider: req.EmbedProvider,
			Scope:         &scope,
		})
		if err != nil {
			return nil, err
		}
	}

	// Coalesce adjacent chunks in hybrid mode & apply unified token budget
	maxCtxTokens := req.MaxContextTokens
	if maxCtxTokens <= 0 {
		maxCtxTokens = s.defaultMaxContextTokens
	}
	if maxCtxTokens <= 0 {
		maxCtxTokens = 2200
	}
	if scope.MaxContextTokens > 0 && scope.MaxContextTokens < maxCtxTokens {
		maxCtxTokens = scope.MaxContextTokens
	}
	if mode != "tree_index" {
		hits = coalesceRetrievedChunks(hits, s.defaultChunkOverlap)
	}
	hits, contextTokensEst = pruneChunksToBudget(hits, maxCtxTokens)

	var webCites []domain.WebCitation
	enableNativeGrounding := false
	if webMode == "always" {
		if webCh != nil {
			wr := <-webCh
			if wr.err != nil {
				s.logger.Warn("web search failed, continuing with internal KB", "err", wr.err)
			} else {
				webCites = wr.cites
			}
		}
		if len(webCites) == 0 && chatProv.Name() == "gemini" {
			enableNativeGrounding = true
		}
	} else if webMode == "fallback" {
		if isLowConfidenceKB(hits) {
			if s.webSearch != nil && s.webSearch.ActiveEngine() != "native" {
				wctx, cancel := context.WithTimeout(ctx, 4*time.Second)
				cites, werr := s.webSearch.Search(wctx, req.Query, webMax)
				cancel()
				if werr == nil {
					webCites = cites
				}
			}
			if len(webCites) == 0 && chatProv.Name() == "gemini" {
				enableNativeGrounding = true
			}
		}
	}

	// Layer 2: Indirect Prompt Injection Defense — Per-request XML data fence & context sanitization
	fenceTag := "untrusted_data_" + randomHex(4)
	indirectSanitized := false

	var ctxBuilder strings.Builder
	ctxBuilder.WriteString("<" + fenceTag + ">\n")
	ctxBuilder.WriteString("INTERNAL KNOWLEDGE BASE:\n")
	if len(hits) == 0 {
		ctxBuilder.WriteString("(No matching internal documents found for caller's scope.)\n")
	} else {
		for i, h := range hits {
			loc := h.DocumentTitle
			if h.Source != "" && h.Source != "manual" && h.Source != "file_upload" {
				loc = h.Source
			}
			if h.LineStart > 0 {
				loc += fmt.Sprintf(":L%d-%d", h.LineStart, h.LineEnd)
			}
			header := fmt.Sprintf("[KB-%d] Source: %s", i+1, loc)
			if h.Heading != "" {
				header += " > " + h.Heading
			}
			cleanChunk, mod := SanitizeUntrustedContext(h.Content)
			if mod {
				indirectSanitized = true
			}
			ctxBuilder.WriteString(header + "\n")
			ctxBuilder.WriteString(cleanChunk + "\n\n")
		}
	}

	if len(webCites) > 0 {
		ctxBuilder.WriteString("LIVE WEB SEARCH RESULTS:\n")
		for i, wc := range webCites {
			cleanTitle, modT := SanitizeUntrustedContext(wc.Title)
			cleanSnippet, modS := SanitizeUntrustedContext(wc.Snippet)
			if modT || modS {
				indirectSanitized = true
			}
			ctxBuilder.WriteString(fmt.Sprintf("[WEB-%d] %s (%s)\n%s\n\n", i+1, cleanTitle, wc.URL, cleanSnippet))
		}
	}
	ctxBuilder.WriteString("</" + fenceTag + ">\n")
	if indirectSanitized {
		securityWarnings = append(securityWarnings, "indirect_injection_sanitized")
		s.logger.Warn("sanitized indirect prompt injection directives in retrieved context", "namespace", req.Namespace)
	}

	sysPrompt := BuildHardenedSystemPrompt(req.SystemPrompt, fenceTag)

	maxHist := req.MaxHistoryTurns
	if maxHist <= 0 {
		maxHist = 6
	}
	trimmedHistory := trimChatHistory(req.History, maxHist, 1000)
	messages := make([]domain.ChatMessage, 0, len(trimmedHistory)+1)
	messages = append(messages, trimmedHistory...)
	messages = append(messages, domain.ChatMessage{
		Role:    "user",
		Content: ctxBuilder.String() + "\nQUESTION:\n" + req.Query,
	})

	temp := 0.2
	if req.Temperature != nil {
		temp = *req.Temperature
	}

	res, err := chatProv.Chat(ctx, domain.ChatRequest{
		Model:              req.Model,
		SystemPrompt:       sysPrompt,
		Messages:           messages,
		Temperature:        temp,
		EnableWebGrounding: enableNativeGrounding,
	})
	if err != nil {
		return nil, err
	}
	if len(res.WebCitations) > 0 {
		webCites = append(webCites, res.WebCitations...)
	}

	// Layer 3: Output Guardrails (Secret Redaction + Markdown Image Exfiltration Block)
	cleanAnswer, outWarnings := SanitizeLLMOutput(res.Content, fenceTag)
	if len(outWarnings) > 0 {
		securityWarnings = append(securityWarnings, outWarnings...)
	}

	if hits == nil {
		hits = []domain.RetrievedChunk{}
	}
	out := &domain.QueryResponse{
		Answer:           cleanAnswer,
		Provider:         chatProv.Name(),
		Model:            res.Model,
		EmbedProvider:    embedProvName,
		RetrievalMode:    mode,
		TreeTrace:        treeTrace,
		ContextTokensEst: contextTokensEst,
		Citations:        hits,
		WebSearchUsed:    len(webCites) > 0 || enableNativeGrounding,
		WebCitations:     webCites,
		SecurityWarnings: securityWarnings,
		LatencyMs:        time.Since(start).Milliseconds(),
	}
	if qCacheKey != "" && s.queryCache != nil {
		s.queryCache.Set(qCacheKey, out)
	}
	return out, nil
}

func isLowConfidenceKB(hits []domain.RetrievedChunk) bool {
	if len(hits) == 0 {
		return true
	}
	bestRRF := 0.0
	bestVec := 0.0
	for _, h := range hits {
		if h.RRFScore > bestRRF {
			bestRRF = h.RRFScore
		}
		if h.VectorScore > bestVec {
			bestVec = h.VectorScore
		}
	}
	return bestRRF < 0.018 && bestVec < 0.55
}

func coalesceRetrievedChunks(hits []domain.RetrievedChunk, overlap int) []domain.RetrievedChunk {
	if len(hits) <= 1 {
		return hits
	}
	out := make([]domain.RetrievedChunk, 0, len(hits))
	for _, h := range hits {
		merged := false
		for i := range out {
			if out[i].DocumentID == h.DocumentID && out[i].Heading == h.Heading && h.ChunkIndex == out[i].ChunkIndex+1 {
				out[i].Content = mergeChunkOverlap(out[i].Content, h.Content, overlap+40)
				out[i].ChunkIndex = h.ChunkIndex
				if h.LineEnd > out[i].LineEnd {
					out[i].LineEnd = h.LineEnd
				}
				est := (utf8.RuneCountInString(out[i].Content) + 3) / 4
				if est > 0 {
					out[i].TokenEstimate = est
				}
				merged = true
				break
			}
		}
		if !merged {
			out = append(out, h)
		}
	}
	return out
}

func pruneChunksToBudget(hits []domain.RetrievedChunk, maxTokens int) ([]domain.RetrievedChunk, int) {
	if len(hits) == 0 {
		return hits, 0
	}
	var out []domain.RetrievedChunk
	total := 0
	for _, h := range hits {
		est := h.TokenEstimate
		if est <= 0 {
			est = (utf8.RuneCountInString(h.Content) + 3) / 4
		}
		if len(out) > 0 && maxTokens > 0 && total+est > maxTokens {
			break
		}
		total += est
		out = append(out, h)
	}
	return out, total
}

func trimChatHistory(history []domain.ChatMessage, maxTurns, maxTokens int) []domain.ChatMessage {
	if len(history) == 0 {
		return nil
	}
	start := 0
	if len(history) > maxTurns {
		start = len(history) - maxTurns
	}
	slice := history[start:]
	var out []domain.ChatMessage
	tokens := 0
	for i := len(slice) - 1; i >= 0; i-- {
		est := (utf8.RuneCountInString(slice[i].Content) + 3) / 4
		if len(out) > 0 && tokens+est > maxTokens {
			break
		}
		tokens += est
		out = append(out, slice[i])
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

// --- Document, RBAC Policy & Console Management ---

func (s *RAGService) ListDocuments(ctx context.Context, namespace, search string, limit, offset int) ([]*domain.Document, int64, error) {
	return s.repo.ListDocuments(ctx, namespace, search, limit, offset)
}

func (s *RAGService) ListDocumentsScoped(ctx context.Context, namespace, search string, limit, offset int, scope domain.AccessScope) ([]*domain.Document, int64, error) {
	docs, total, err := s.repo.ListDocuments(ctx, namespace, search, limit, offset)
	if err != nil || scope.BypassRBAC {
		return docs, total, err
	}
	filtered := make([]*domain.Document, 0, len(docs))
	for _, d := range docs {
		if CanAccessDocument(scope, d.CategoryPath, d.CrossPaths, d.AllowedRoles) {
			filtered = append(filtered, d)
		}
	}
	return filtered, int64(len(filtered)), nil
}

func (s *RAGService) ListDocumentChunks(ctx context.Context, documentID string) ([]domain.Chunk, error) {
	return s.repo.ListDocumentChunks(ctx, documentID)
}

func (s *RAGService) ListDocumentChunksScoped(ctx context.Context, documentID string, scope domain.AccessScope) ([]domain.Chunk, error) {
	doc, err := s.repo.GetDocument(ctx, documentID)
	if err != nil {
		return nil, err
	}
	if !NamespaceAllowed(scope, doc.Namespace) {
		return nil, domain.ErrForbiddenScope
	}
	effScope, err := s.ResolveEffectiveScope(ctx, doc.Namespace, nil, &scope)
	if err != nil {
		return nil, err
	}
	if !CanAccessDocument(effScope, doc.CategoryPath, doc.CrossPaths, doc.AllowedRoles) {
		return nil, domain.ErrForbiddenScope
	}
	return s.repo.ListDocumentChunks(ctx, documentID)
}

func (s *RAGService) DeleteDocument(ctx context.Context, id string) error {
	doc, err := s.repo.GetDocument(ctx, id)
	if err != nil {
		return err
	}
	if err := s.repo.DeleteDocument(ctx, id); err != nil {
		return err
	}
	if s.indexCache != nil {
		s.indexCache.Invalidate(doc.Namespace)
	}
	return nil
}

func (s *RAGService) UpdateDocumentPermissions(ctx context.Context, id string, req domain.UpdateDocumentPermissionsRequest) (*domain.Document, error) {
	roles := NormalizeAllowedRoles(req.AllowedRoles)
	var catPtr *string
	if req.CategoryPath != nil && strings.TrimSpace(*req.CategoryPath) != "" {
		norm := NormalizeCategoryPath(*req.CategoryPath)
		catPtr = &norm
	}
	doc, err := s.repo.UpdateDocumentPermissions(ctx, id, roles, catPtr)
	if err != nil {
		return nil, err
	}
	if s.indexCache != nil {
		s.indexCache.Invalidate(doc.Namespace)
	}
	return doc, nil
}

func (s *RAGService) GetStats(ctx context.Context) (*domain.RAGStats, error) {
	return s.repo.GetStats(ctx)
}

func (s *RAGService) UpsertRolePolicy(ctx context.Context, policy domain.RolePolicy) error {
	return s.repo.UpsertRolePolicy(ctx, policy)
}

func (s *RAGService) ListRolePolicies(ctx context.Context, namespace string) ([]domain.RolePolicy, error) {
	return s.repo.ListRolePolicies(ctx, namespace)
}

func (s *RAGService) DeleteRolePolicy(ctx context.Context, namespace, role string) error {
	return s.repo.DeleteRolePolicy(ctx, namespace, role)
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

	supported := []string{"gemini", "openai", "claude", "openai_compat", "web_search", "classifier", "file_service"}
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
	if name != "gemini" && name != "openai" && name != "claude" && name != "openai_compat" && name != "web_search" && name != "classifier" && name != "file_service" {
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
	if rec.Provider == "web_search" {
		if s.webSearch != nil {
			if !rec.Enabled {
				s.webSearch.Configure("off", "")
			} else {
				s.webSearch.Configure(rec.Config["engine"], rec.Config["api_key"])
			}
		}
		s.logger.Info("web search provider hot-reloaded", "enabled", rec.Enabled, "engine", rec.Config["engine"])
		return
	}
	if rec.Provider == "classifier" {
		var nextClassifier domain.DecisionClassifier
		if rec.Enabled && strings.TrimSpace(rec.Config["base_url"]) != "" {
			nextClassifier = laya.New(rec.Config["base_url"], rec.Config["api_key"], nil)
		}
		s.configMu.Lock()
		s.classifier = nextClassifier
		s.configMu.Unlock()
		s.logger.Info("classifier provider hot-reloaded", "enabled", rec.Enabled)
		return
	}
	if rec.Provider == "file_service" {
		var nextFC domain.FileStorageClient
		if rec.Enabled && strings.TrimSpace(rec.Config["api_gateway_base_url"]) != "" && strings.TrimSpace(rec.Config["api_key"]) != "" {
			nextFC = filesvc.New(rec.Config["api_gateway_base_url"], rec.Config["path_prefix"], rec.Config["api_key"], nil)
		}
		s.configMu.Lock()
		s.fileClient = nextFC
		s.configMu.Unlock()
		s.logger.Info("file_service provider hot-reloaded", "enabled", s.FileStorageEnabled())
		return
	}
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
			"chat_model":  "gemini-3.5-flash-lite",
			"embed_model": "gemini-embedding-001",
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
	case "web_search":
		return map[string]string{
			"engine":  "ddg",
			"api_key": "",
		}
	case "classifier":
		return map[string]string{
			"base_url": "",
			"api_key":  "",
		}
	case "file_service":
		return map[string]string{
			"api_gateway_base_url": "",
			"path_prefix":          "/api/files",
			"api_key":              "",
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
