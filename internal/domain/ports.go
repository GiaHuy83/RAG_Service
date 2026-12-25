package domain

import "context"

// ChatRequest is the provider-agnostic LLM completion input.
type ChatRequest struct {
	Model        string
	SystemPrompt string
	Messages     []ChatMessage
	Temperature  float64
}

// ChatResult is the provider-agnostic LLM response.
type ChatResult struct {
	Content string
	Model   string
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
	GetDocument(ctx context.Context, id string) (*Document, error)
	ListDocuments(ctx context.Context, namespace, search string, limit, offset int) ([]*Document, int64, error)
	ListDocumentChunks(ctx context.Context, documentID string) ([]Chunk, error)
	DeleteDocument(ctx context.Context, id string) error
	GetStats(ctx context.Context) (*RAGStats, error)

	// Hierarchical Tree TOC & Index queries (lightweight metadata, no chunk/vector payloads)
	ListNamespaceIndex(ctx context.Context, namespace, pathPrefix string) ([]DocumentIndexEntry, error)
	SearchDocumentIndex(ctx context.Context, namespace, query string, limit int) ([]DocumentIndexEntry, error)

	// HybridSearch performs pgvector cosine similarity + PostgreSQL tsvector full-text search
	// merged with Reciprocal Rank Fusion (RRF). If queryEmbedding is nil/empty, runs keyword FTS.
	HybridSearch(ctx context.Context, namespace, queryText string, queryEmbedding []float32, topK int) ([]RetrievedChunk, error)

	// Dynamic AI Provider Configs
	UpsertProviderConfig(ctx context.Context, rec ProviderConfigRecord) error
	GetProviderConfig(ctx context.Context, provider string) (*ProviderConfigRecord, error)
	ListProviderConfigs(ctx context.Context) ([]ProviderConfigRecord, error)
}
