# RAG Service — AI Agent Integration Guide

Standalone, stateless **Multi-AI RAG Microservice** in Go 1.22 backed by **Supabase PostgreSQL + pgvector** (`rag` schema).

## 1. Real RAG Pipeline
1. **Heading-Aware Recursive Chunking**: Splits Markdown/text by `#` headings → paragraphs → lines → sentences → words with configurable `chunk_size` (default 800) & `chunk_overlap` (default 150).
2. **768-dim Vector Embeddings**: Gemini (`text-embedding-004`) or OpenAI (`text-embedding-3-small`) stored in `rag.chunks.embedding` (`extensions.vector(768)`) with an HNSW cosine index.
3. **Hybrid Retrieval (RRF) & Hierarchical Tree-Index RAG**:
   - `hybrid`: Combines `pgvector` Cosine Similarity + PostgreSQL `tsvector` Full-Text Search via Reciprocal Rank Fusion (`k=60`).
   - `tree_index`: Navigates a multi-level **Knowledge Entry-Point TOC** (`category_path` + `cross_paths` symlinks + `toc_outline`) in `O(log N)` hops without requiring embeddings, then reads de-overlapped `# Heading` sections directly.
   - `auto`: Uses `tree_index` automatically when no embedding provider is active or when `embed_provider="none"`, falling back to `hybrid` if needed.
4. **Grounded Multi-AI Generation**: Switch dynamically between `gemini`, `openai`, `claude`, and `openai_compat` with inline citations `[1]`, `[2]`.

## 2. REST API (Auth: `X-API-Key`)
- `POST /api/v1/documents` — Ingest document (supports `category_path`, `cross_paths`, `summary`, `auto_classify`, `upsert_by_source`, `allowed_roles`)
- `POST /api/v1/documents/upload` — Upload PDF / Image (`png`, `jpeg`, `webp`) / Text via `multipart/form-data` or JSON `data_base64` with 2-tier OCR (`ocr_mode`: `auto|force_ocr|native_only`) & Pre-OCR SHA-256 dedupe
- `POST /api/v1/documents/sync` — Batch incremental source code sync for Coding Agents (`files[]` with symbol/line chunking)
- `POST /api/v1/documents/ocr-preview` — Extract Markdown from PDF/Image without saving
- `PATCH /api/v1/documents/{id}/permissions` — Update document `allowed_roles` (and optional `category_path`) without re-embedding
- `POST /api/v1/auth/scope-token` — Issue HMAC-signed `rscope_` token for frontend RBAC enforcement
- `GET/PUT/DELETE /api/v1/rbac/policies` — Manage per-role category prefix & web search policies
- `GET /api/v1/documents` — List documents (`?namespace=...&search=...`)
- `GET /api/v1/documents/{id}/chunks` — Inspect generated chunks (with `symbol`, `line_start`, `line_end`)
- `GET /api/v1/documents/{id}/sections` — Read clean de-overlapped logical `# Heading` sections (`?heading=...`)
- `DELETE /api/v1/documents/{id}` — Delete document & chunks
- `GET /api/v1/kb/toc` — Browse RBAC-filtered Hierarchical Knowledge TOC (`?namespace=...&path=...`)
- `GET /api/v1/kb/index-search` — Fast GIN weighted `tsvector` index search (`?namespace=...&q=...`)
- `POST /api/v1/rag/search` — RBAC-scoped hybrid retrieval (`caller_roles`)
- `POST /api/v1/rag/query` — Full RAG query (`provider`, `router_model`, `retrieval_strategy`: `hybrid|tree_index|auto`, `web_search_mode`: `off|fallback|always`, `caller_roles`) → grounded answer + `[KB-x]`/`[WEB-x]` citations + `tree_trace`
- `GET /health` — Health check & active AI providers
