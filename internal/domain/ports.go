package domain

import "context"

// ChatRequest is the provider-agnostic LLM completion input.
type ChatRequest struct {
	Model              string
	SystemPrompt       string
	Messages           []ChatMessage
	Temperature        float64
	MaxTokens          int
	EnableWebGrounding bool
}

// ChatResult is the provider-agnostic LLM response.
type ChatResult struct {
	Content      string
	Model        string
	WebCitations []WebCitation
}

// OCRRequest sends raw PDF or image bytes to a multimodal Vision AI provider to extract clean Markdown.
type OCRRequest struct {
	Filename string
	MIMEType string
	Data     []byte
	Model    string
	Prompt   string
}

// OCRResult holds the extracted Markdown and model name from Vision OCR.
type OCRResult struct {
	Markdown string
	Model    string
}

// AIProvider is the Hexagonal Port implemented by Gemini, OpenAI, Claude, and OpenAI-Compatible adapters.
type AIProvider interface {
	Name() string
	SupportsEmbed() bool
	SupportsOCR() bool
	Chat(ctx context.Context, req ChatRequest) (*ChatResult, error)
	Embed(ctx context.Context, text string) ([]float32, error)
	ExtractDocumentMarkdown(ctx context.Context, req OCRRequest) (*OCRResult, error)
}

// RAGRepository is the persistence & vector retrieval Port backed by Supabase PostgreSQL + pgvector
// (`rag` schema) or an in-memory cosine+keyword store for unit tests.
type RAGRepository interface {
	Ping(ctx context.Context) error

	SaveDocumentWithChunks(ctx context.Context, doc *Document, chunks []Chunk) error
	UpsertDocumentWithChunks(ctx context.Context, doc *Document, chunks []Chunk) error
	UpdateDocumentPermissions(ctx context.Context, id string, allowedRoles []string, categoryPath *string) (*Document, error)
	GetDocument(ctx context.Context, id string) (*Document, error)
	GetDocumentBySource(ctx context.Context, namespace, source string) (*Document, error)
	ListDocuments(ctx context.Context, namespace, search string, limit, offset int) ([]*Document, int64, error)
	ListDocumentChunks(ctx context.Context, documentID string) ([]Chunk, error)
	ListChunksByDocuments(ctx context.Context, documentIDs []string) (map[string][]Chunk, error)
	DeleteDocument(ctx context.Context, id string) error
	GetStats(ctx context.Context) (*RAGStats, error)

	// Hierarchical Tree TOC & Index queries (lightweight metadata, no chunk/vector payloads)
	ListNamespaceIndex(ctx context.Context, namespace, pathPrefix string) ([]DocumentIndexEntry, error)
	SearchDocumentIndex(ctx context.Context, namespace, query string, limit int) ([]DocumentIndexEntry, error)

	// HybridSearch performs pgvector cosine similarity + PostgreSQL tsvector full-text search
	// merged with Reciprocal Rank Fusion (RRF). If queryEmbedding is nil/empty, runs keyword FTS.
	HybridSearch(ctx context.Context, namespace, queryText string, queryEmbedding []float32, topK int) ([]RetrievedChunk, error)
	HybridSearchScoped(ctx context.Context, namespace, queryText string, queryEmbedding []float32, topK int, scope AccessScope) ([]RetrievedChunk, error)

	// RBAC Role Policies
	UpsertRolePolicy(ctx context.Context, policy RolePolicy) error
	ListRolePolicies(ctx context.Context, namespace string) ([]RolePolicy, error)
	DeleteRolePolicy(ctx context.Context, namespace, role string) error

	// Dynamic AI Provider Configs
	UpsertProviderConfig(ctx context.Context, rec ProviderConfigRecord) error
	GetProviderConfig(ctx context.Context, provider string) (*ProviderConfigRecord, error)
	ListProviderConfigs(ctx context.Context) ([]ProviderConfigRecord, error)
}

// BatchEmbedder is an optional extension implemented by AIProviders supporting batch embeddings.
type BatchEmbedder interface {
	EmbedBatch(ctx context.Context, texts []string) ([][]float32, error)
}

// WebSearchProvider retrieves live web snippets for hybrid internal+web RAG queries.
type WebSearchProvider interface {
	Name() string
	Search(ctx context.Context, query string, maxResults int) ([]WebCitation, error)
}

// DecisionClassifier routes queries to document IDs using a specialized System-1 classifier (e.g., Laya HTTP).
type DecisionClassifier interface {
	Name() string
	SelectDocuments(ctx context.Context, query string, entries []DocumentIndexEntry, topK int) ([]string, float64, error)
}

// FileStorageClient connects to the Core Platform File Service exclusively via API_GATEWAY_BASE_URL.
type FileStorageClient interface {
	Enabled() bool
	Upload(ctx context.Context, filename, mimeType, tenantID string, data []byte) (*StoredFileRef, error)
	GetDownloadURL(ctx context.Context, fileID string) (*FileDownloadRef, error)
	DownloadBytes(ctx context.Context, fileID string, maxBytes int64) ([]byte, string, string, error)
}
