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
	Metadata      map[string]string `json:"metadata,omitempty"`
	CreatedAt     time.Time         `json:"created_at"`
	UpdatedAt     time.Time         `json:"updated_at"`
}

// Chunk represents a single semantically split text segment with its 768-dim embedding (`rag.chunks`).
type Chunk struct {
	ID            int64             `json:"id,omitempty"`
	DocumentID    string            `json:"document_id"`
	DocumentTitle string            `json:"document_title,omitempty"`
	Namespace     string            `json:"namespace"`
	ChunkIndex    int               `json:"chunk_index"`
	Heading       string            `json:"heading,omitempty"`
	Content       string            `json:"content"`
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
	ChunkOverlap  int               `json:"chunk_overlap,omitempty"`
	EmbedProvider string            `json:"embed_provider,omitempty"`
	Metadata      map[string]string `json:"metadata,omitempty"`
}

// SearchRequest is the payload for POST /api/v1/rag/search (retrieval-only).
type SearchRequest struct {
	Query         string  `json:"query"`
	Namespace     string  `json:"namespace,omitempty"`
	TopK          int     `json:"top_k,omitempty"`
	MinScore      float64 `json:"min_score,omitempty"`
	EmbedProvider string  `json:"embed_provider,omitempty"`
}

// ChatMessage represents a single turn in optional conversation history.
type ChatMessage struct {
	Role    string `json:"role"` // user | assistant
	Content string `json:"content"`
}

// QueryRequest is the payload for POST /api/v1/rag/query (full RAG: retrieve + generate).
type QueryRequest struct {
	Query         string        `json:"query"`
	Namespace     string        `json:"namespace,omitempty"`
	Provider      string        `json:"provider,omitempty"`       // gemini | openai | claude | openai_compat
	Model         string        `json:"model,omitempty"`          // Optional model override
	EmbedProvider string        `json:"embed_provider,omitempty"` // Optional embedding provider override
	TopK          int           `json:"top_k,omitempty"`
	Temperature   *float64      `json:"temperature,omitempty"`
	SystemPrompt  string        `json:"system_prompt,omitempty"`
	History       []ChatMessage `json:"history,omitempty"`
}

// QueryResponse is returned by POST /api/v1/rag/query with grounded answer & citations.
type QueryResponse struct {
	Answer        string           `json:"answer"`
	Provider      string           `json:"provider"`
	Model         string           `json:"model"`
	EmbedProvider string           `json:"embed_provider,omitempty"`
	RetrievalMode string           `json:"retrieval_mode"` // hybrid_rrf | keyword_fts
	Citations     []RetrievedChunk `json:"citations"`
	LatencyMs     int64            `json:"latency_ms"`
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
}
