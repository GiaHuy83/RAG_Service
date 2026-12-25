package domain

import "time"

// EmbeddingDimension is the unified vector size stored in pgvector (`extensions.vector(768)`).
const EmbeddingDimension = 768

// Document represents an ingested knowledge base document (`rag.documents`).
type Document struct {
	ID            string            `json:"id"`
	Namespace     string            `json:"namespace"`
	Title         string            `json:"title"`
	Source        string            `json:"source"`
	ContentType   string            `json:"content_type"`
	ContentHash   string            `json:"content_hash"`
	ChunkCount    int               `json:"chunk_count"`
	CharCount     int               `json:"char_count"`
	ChunkSize     int               `json:"chunk_size"`
	ChunkOverlap  int               `json:"chunk_overlap"`
	EmbedProvider string            `json:"embed_provider,omitempty"`
	CategoryPath  string            `json:"category_path"`
	CrossPaths    []string          `json:"cross_paths,omitempty"`
	Summary       string            `json:"summary,omitempty"`
	TOCOutline    []string          `json:"toc_outline,omitempty"`
	SearchTokens  string            `json:"-"`
	AllowedRoles  []string          `json:"allowed_roles,omitempty"`
	Metadata      map[string]string `json:"metadata,omitempty"`
	CreatedAt     time.Time         `json:"created_at"`
	UpdatedAt     time.Time         `json:"updated_at"`
}

// Chunk represents a single semantically split text segment with its 768-dim embedding (`rag.chunks`).
type Chunk struct {
	ID            int64             `json:"id,omitempty"`
	DocumentID    string            `json:"document_id"`
	DocumentTitle string            `json:"document_title,omitempty"`
	Source        string            `json:"source,omitempty"`
	Namespace     string            `json:"namespace"`
	ChunkIndex    int               `json:"chunk_index"`
	Heading       string            `json:"heading,omitempty"`
	Symbol        string            `json:"symbol,omitempty"`
	LineStart     int               `json:"line_start,omitempty"`
	LineEnd       int               `json:"line_end,omitempty"`
	Content       string            `json:"content"`
	SearchTokens  string            `json:"-"`
	AllowedRoles  []string          `json:"allowed_roles,omitempty"`
	TokenEstimate int               `json:"token_estimate"`
	Embedding     []float32         `json:"-"`
	Metadata      map[string]string `json:"metadata,omitempty"`
	CreatedAt     time.Time         `json:"created_at,omitempty"`
}

// RetrievedChunk is a ranked search hit returned by Hybrid Retrieval (Vector Cosine + Full-Text RRF).
type RetrievedChunk struct {
	Chunk
	VectorScore float64 `json:"vector_score"`
	KeywordRank float64 `json:"keyword_rank"`
	RRFScore    float64 `json:"score"`
}

// IngestDocumentRequest is the payload for POST /api/v1/documents.
type IngestDocumentRequest struct {
	Namespace     string            `json:"namespace,omitempty"`
	Title         string            `json:"title"`
	Source        string            `json:"source,omitempty"`
	ContentType   string            `json:"content_type,omitempty"`
	Content       string            `json:"content"`
	ChunkSize     int               `json:"chunk_size,omitempty"`
	ChunkOverlap  *int              `json:"chunk_overlap,omitempty"`
	EmbedProvider string            `json:"embed_provider,omitempty"`
	CategoryPath  string            `json:"category_path,omitempty"`
	CrossPaths    []string          `json:"cross_paths,omitempty"`
	Summary       string            `json:"summary,omitempty"`
	AutoClassify   bool              `json:"auto_classify,omitempty"`
	UpsertBySource bool              `json:"upsert_by_source,omitempty"`
	AllowedRoles   []string          `json:"allowed_roles,omitempty"`
	ChatProvider   string            `json:"chat_provider,omitempty"`
	Metadata       map[string]string `json:"metadata,omitempty"`
}

// SyncCodeFileItem represents one source file pushed by a Coding Agent for incremental sync.
type SyncCodeFileItem struct {
	Path         string `json:"path"`
	Content      string `json:"content"`
	ContentType  string `json:"content_type,omitempty"`
	CategoryPath string `json:"category_path,omitempty"`
}

// SyncCodeFilesRequest is the payload for POST /api/v1/documents/sync.
type SyncCodeFilesRequest struct {
	Namespace     string             `json:"namespace,omitempty"`
	Files         []SyncCodeFileItem `json:"files"`
	EmbedProvider string             `json:"embed_provider,omitempty"`
	AllowedRoles  []string           `json:"allowed_roles,omitempty"`
	DeleteMissing bool               `json:"delete_missing,omitempty"`
}

// SyncCodeFilesResponse summarizes incremental code synchronization results.
type SyncCodeFilesResponse struct {
	Namespace        string   `json:"namespace"`
	Ingested         int      `json:"ingested"`
	Updated          int      `json:"updated"`
	SkippedUnchanged int      `json:"skipped_unchanged"`
	Deleted          int      `json:"deleted"`
	DocumentIDs      []string `json:"document_ids"`
}

// DocumentIndexEntry is a lightweight metadata node used by the Hierarchical Tree TOC.
type DocumentIndexEntry struct {
	ID           string    `json:"id"`
	Namespace    string    `json:"namespace"`
	Title        string    `json:"title"`
	Source       string    `json:"source"`
	CategoryPath string    `json:"category_path"`
	CrossPaths   []string  `json:"cross_paths,omitempty"`
	Summary      string    `json:"summary,omitempty"`
	TOCOutline   []string  `json:"toc_outline,omitempty"`
	SearchTokens string    `json:"-"`
	AllowedRoles []string  `json:"allowed_roles,omitempty"`
	ChunkCount   int       `json:"chunk_count"`
	CharCount    int       `json:"char_count"`
	IsCrossRef   bool      `json:"is_cross_ref,omitempty"`
	Score        float64   `json:"score,omitempty"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// TOCBranch summarizes a direct child category under the current TOC node.
type TOCBranch struct {
	Name          string `json:"name"`
	Path          string `json:"path"`
	DocCount      int    `json:"doc_count"`
	SubtopicCount int    `json:"subtopic_count"`
}

// TOCNodeResponse is the Entry-Point & Hierarchical Table of Contents view at a category path.
type TOCNodeResponse struct {
	Namespace          string               `json:"namespace"`
	CurrentPath        string               `json:"current_path"`
	ParentPath         string               `json:"parent_path"`
	Breadcrumbs        []string             `json:"breadcrumbs"`
	TotalDocsInSubtree int                  `json:"total_docs_in_subtree"`
	Branches           []TOCBranch          `json:"branches"`
	Documents          []DocumentIndexEntry `json:"documents"`
	TOCMarkdown        string               `json:"toc_markdown"`
}

// DocumentSection represents a reconstructed logical section (de-overlapped chunks under a heading).
type DocumentSection struct {
	Heading       string `json:"heading"`
	Symbol        string `json:"symbol,omitempty"`
	LineStart     int    `json:"line_start,omitempty"`
	LineEnd       int    `json:"line_end,omitempty"`
	Content       string `json:"content"`
	TokenEstimate int    `json:"token_estimate"`
	ChunkStart    int    `json:"chunk_start"`
	ChunkEnd      int    `json:"chunk_end"`
}

// UpdateDocumentPermissionsRequest updates RBAC allowed_roles (and optional category_path) without re-embedding.
type UpdateDocumentPermissionsRequest struct {
	AllowedRoles []string `json:"allowed_roles"`
	CategoryPath *string  `json:"category_path,omitempty"`
}

// DocumentSectionsResponse returns clean logical sections for direct Agent/Tree-RAG reading.
type DocumentSectionsResponse struct {
	DocumentID   string            `json:"document_id"`
	Title        string            `json:"title"`
	Source       string            `json:"source,omitempty"`
	CategoryPath string            `json:"category_path"`
	AllowedRoles []string          `json:"allowed_roles,omitempty"`
	Summary      string            `json:"summary,omitempty"`
	TOCOutline   []string          `json:"toc_outline,omitempty"`
	TotalTokens  int               `json:"total_tokens"`
	Sections     []DocumentSection `json:"sections"`
}

// AccessScope defines the resolved RBAC & category path guardrails for a caller.
type AccessScope struct {
	CallerRoles      []string `json:"caller_roles,omitempty"`
	AllowedPrefixes  []string `json:"allowed_prefixes,omitempty"`
	DeniedPrefixes   []string `json:"denied_prefixes,omitempty"`
	AllowWebSearch   *bool    `json:"allow_web_search,omitempty"`
	MaxContextTokens int      `json:"max_context_tokens,omitempty"`
	LockedNamespace  string   `json:"-"`
	BypassRBAC       bool     `json:"-"`
}

// RolePolicy configures namespace-scoped category & capability guardrails for a role.
type RolePolicy struct {
	Namespace        string    `json:"namespace"`
	Role             string    `json:"role"`
	AllowedPrefixes  []string  `json:"allowed_prefixes"`
	DeniedPrefixes   []string  `json:"denied_prefixes"`
	AllowWebSearch   bool      `json:"allow_web_search"`
	MaxContextTokens int       `json:"max_context_tokens"`
	UpdatedAt        time.Time `json:"updated_at,omitempty"`
}

// ScopeTokenRequest issues an HMAC-signed rscope_ token for untrusted browser/app clients.
type ScopeTokenRequest struct {
	Namespace       string   `json:"namespace,omitempty"`
	Roles           []string `json:"roles"`
	AllowedPrefixes []string `json:"allowed_prefixes,omitempty"`
	DeniedPrefixes  []string `json:"denied_prefixes,omitempty"`
	TTLSeconds      int      `json:"ttl_seconds,omitempty"`
}

// ScopeTokenResponse returns the signed scope token.
type ScopeTokenResponse struct {
	Token     string    `json:"token"`
	Namespace string    `json:"namespace"`
	Roles     []string  `json:"roles"`
	ExpiresAt time.Time `json:"expires_at"`
}

// SearchRequest is the payload for POST /api/v1/rag/search (retrieval-only).
type SearchRequest struct {
	Query         string       `json:"query"`
	Namespace     string       `json:"namespace,omitempty"`
	TopK          int          `json:"top_k,omitempty"`
	MinScore      float64      `json:"min_score,omitempty"`
	EmbedProvider string       `json:"embed_provider,omitempty"`
	CallerRoles   []string     `json:"caller_roles,omitempty"`
	Scope         *AccessScope `json:"-"`
}

// ChatMessage represents a single turn in optional conversation history.
type ChatMessage struct {
	Role    string `json:"role"` // user | assistant
	Content string `json:"content"`
}

// WebCitation represents a live web search result cited alongside internal knowledge.
type WebCitation struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
	Engine  string `json:"engine,omitempty"`
}

// QueryRequest is the payload for POST /api/v1/rag/query (full RAG: retrieve + generate).
type QueryRequest struct {
	Query             string        `json:"query"`
	Namespace         string        `json:"namespace,omitempty"`
	Provider          string        `json:"provider,omitempty"`           // gemini | openai | claude | openai_compat
	Model             string        `json:"model,omitempty"`              // Optional model override
	RouterModel       string        `json:"router_model,omitempty"`       // Optional lightweight model for Tree-Index routing
	EmbedProvider     string        `json:"embed_provider,omitempty"`     // Optional embedding provider override
	RetrievalStrategy string        `json:"retrieval_strategy,omitempty"` // "" | "hybrid" | "tree_index" | "auto"
	WebSearchMode     string        `json:"web_search_mode,omitempty"`    // "" | "off" | "fallback" | "always"
	WebMaxResults     int           `json:"web_max_results,omitempty"`
	MaxContextTokens  int           `json:"max_context_tokens,omitempty"`
	MaxHistoryTurns   int           `json:"max_history_turns,omitempty"`
	TopK              int           `json:"top_k,omitempty"`
	Temperature       *float64      `json:"temperature,omitempty"`
	SystemPrompt      string        `json:"system_prompt,omitempty"`
	History           []ChatMessage `json:"history,omitempty"`
	CallerRoles       []string      `json:"caller_roles,omitempty"`
	Scope             *AccessScope  `json:"-"`
}

// QueryResponse is returned by POST /api/v1/rag/query with grounded answer & citations.
type QueryResponse struct {
	Answer           string           `json:"answer"`
	Provider         string           `json:"provider"`
	Model            string           `json:"model"`
	EmbedProvider    string           `json:"embed_provider,omitempty"`
	RetrievalMode    string           `json:"retrieval_mode"` // hybrid_rrf | keyword_fts | tree_index
	TreeTrace        []string         `json:"tree_trace,omitempty"`
	ContextTokensEst int              `json:"context_tokens_est,omitempty"`
	Citations        []RetrievedChunk `json:"citations"`
	WebSearchUsed    bool             `json:"web_search_used,omitempty"`
	WebCitations     []WebCitation    `json:"web_citations,omitempty"`
	SecurityWarnings []string         `json:"security_warnings,omitempty"`
	CacheHit         bool             `json:"cache_hit,omitempty"`
	LatencyMs        int64            `json:"latency_ms"`
}

// ProviderConfigRecord persists dynamic AI provider credentials in `rag.provider_configs`.
type ProviderConfigRecord struct {
	Provider       string            `json:"provider"`
	Enabled        bool              `json:"enabled"`
	IsDefaultChat  bool              `json:"is_default_chat"`
	IsDefaultEmbed bool              `json:"is_default_embed"`
	Config         map[string]string `json:"config"`
	UpdatedAt      time.Time         `json:"updated_at"`
}

// RAGStats aggregates knowledge base metrics for the Admin Console.
type RAGStats struct {
	DocumentCount  int64 `json:"document_count"`
	ChunkCount     int64 `json:"chunk_count"`
	EmbeddedChunks int64 `json:"embedded_chunks"`
	Namespaces     int64 `json:"namespaces"`
	CategoryCount  int64 `json:"category_count"`
}

// IngestFileRequest supports uploading PDF, images (PNG/JPEG/WEBP), or text/Markdown files.
type IngestFileRequest struct {
	Filename      string            `json:"filename"`
	ContentType   string            `json:"content_type,omitempty"`
	Data          []byte            `json:"-"`
	DataBase64    string            `json:"data_base64,omitempty"`
	Namespace     string            `json:"namespace,omitempty"`
	Title         string            `json:"title,omitempty"`
	Source        string            `json:"source,omitempty"`
	CategoryPath  string            `json:"category_path,omitempty"`
	CrossPaths    []string          `json:"cross_paths,omitempty"`
	Summary       string            `json:"summary,omitempty"`
	AutoClassify   bool              `json:"auto_classify,omitempty"`
	UpsertBySource bool              `json:"upsert_by_source,omitempty"`
	AllowedRoles   []string          `json:"allowed_roles,omitempty"`
	StoreOriginal  *bool             `json:"store_original,omitempty"`
	OCRMode        string            `json:"ocr_mode,omitempty"` // auto (default) | force_ocr | native_only
	OCRProvider   string            `json:"ocr_provider,omitempty"`
	ChatProvider  string            `json:"chat_provider,omitempty"`
	EmbedProvider string            `json:"embed_provider,omitempty"`
	ChunkSize     int               `json:"chunk_size,omitempty"`
	ChunkOverlap  *int              `json:"chunk_overlap,omitempty"`
	Metadata      map[string]string `json:"metadata,omitempty"`
}

// FileExtractionResult is returned by POST /api/v1/documents/ocr-preview.
type FileExtractionResult struct {
	Filename         string `json:"filename"`
	ContentType      string `json:"content_type"`
	ExtractionMethod string `json:"extraction_method"` // plain_text | pdf_native_text | vision_ai_ocr
	OCRProvider      string `json:"ocr_provider,omitempty"`
	OCRModel         string `json:"ocr_model,omitempty"`
	EstimatedPages   int    `json:"estimated_pages"`
	CharCount        int    `json:"char_count"`
	Markdown         string `json:"markdown"`
}

// IngestFileResponse is returned by POST /api/v1/documents/upload.
type IngestFileResponse struct {
	Document         *Document `json:"document"`
	ExtractionMethod string    `json:"extraction_method"`
	OCRProvider      string    `json:"ocr_provider,omitempty"`
	OCRModel         string    `json:"ocr_model,omitempty"`
	EstimatedPages   int       `json:"estimated_pages"`
	ExtractedPreview string    `json:"extracted_preview"`
}

// StoredFileRef references an original file stored in the Core Platform File Service.
type StoredFileRef struct {
	FileID    string `json:"file_id"`
	Provider  string `json:"provider,omitempty"`
	Bucket    string `json:"bucket,omitempty"`
	ObjectKey string `json:"object_key,omitempty"`
}

// FileDownloadRef is a short-lived presigned download URL returned by File Service.
type FileDownloadRef struct {
	FileID    string     `json:"file_id"`
	Provider  string     `json:"provider,omitempty"`
	URL       string     `json:"url"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// IngestFromFileRequest ingests a document already uploaded to File Service by its file_id.
type IngestFromFileRequest struct {
	FileID         string            `json:"file_id"`
	Filename       string            `json:"filename,omitempty"`
	ContentType    string            `json:"content_type,omitempty"`
	Namespace      string            `json:"namespace,omitempty"`
	Title          string            `json:"title,omitempty"`
	Source         string            `json:"source,omitempty"`
	CategoryPath   string            `json:"category_path,omitempty"`
	CrossPaths     []string          `json:"cross_paths,omitempty"`
	Summary        string            `json:"summary,omitempty"`
	AutoClassify   bool              `json:"auto_classify,omitempty"`
	UpsertBySource bool              `json:"upsert_by_source,omitempty"`
	AllowedRoles   []string          `json:"allowed_roles,omitempty"`
	OCRMode        string            `json:"ocr_mode,omitempty"`
	OCRProvider    string            `json:"ocr_provider,omitempty"`
	ChatProvider   string            `json:"chat_provider,omitempty"`
	EmbedProvider  string            `json:"embed_provider,omitempty"`
	ChunkSize      int               `json:"chunk_size,omitempty"`
	ChunkOverlap   *int              `json:"chunk_overlap,omitempty"`
	Metadata       map[string]string `json:"metadata,omitempty"`
}
