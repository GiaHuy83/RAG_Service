# RAG Service — AI Agent Integration Guide

Standalone, stateless **Multi-AI RAG Microservice** in Go 1.22 backed by **Supabase PostgreSQL + pgvector** (`rag` schema).

## 1. Real RAG Pipeline
1. **Heading-Aware Recursive Chunking**: Splits Markdown/text by `#` headings → paragraphs → lines → sentences → words with configurable `chunk_size` (default 800) & `chunk_overlap` (default 150).
2. **768-dim Vector Embeddings**: Gemini (`text-embedding-004`) or OpenAI (`text-embedding-3-small`) stored in `rag.chunks.embedding` (`extensions.vector(768)`) with an HNSW cosine index.
3. **Hybrid Retrieval (RRF)**: Combines `pgvector` Cosine Similarity + PostgreSQL `tsvector` Full-Text Search via Reciprocal Rank Fusion (`k=60`).
4. **Grounded Multi-AI Generation**: Switch dynamically between `gemini`, `openai`, `claude`, and `openai_compat` with inline citations `[1]`, `[2]`.

## 2. REST API (Auth: `X-API-Key`)
- `POST /api/v1/documents` — Ingest document (chunk + embed + save)
- `GET /api/v1/documents` — List documents (`?namespace=...&search=...`)
- `GET /api/v1/documents/{id}/chunks` — Inspect generated chunks
- `DELETE /api/v1/documents/{id}` — Delete document & chunks
- `POST /api/v1/rag/search` — Hybrid retrieval only (returns ranked chunks + cosine/RRF scores)
- `POST /api/v1/rag/query` — Full RAG query (`provider`, `namespace`, `top_k`, `query`) → grounded answer + `citations`
- `GET /health` — Health check & active AI providers
