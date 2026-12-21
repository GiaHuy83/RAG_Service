# Multi-AI RAG Service (Go 1.22 + Supabase pgvector)

Standalone, stateless **Retrieval-Augmented Generation (RAG) Microservice** rewritten in **Go 1.22**, sharing Supabase PostgreSQL in an isolated **`rag`** schema with **`pgvector` HNSW** + **Full-Text Search Hybrid Retrieval (RRF)**.

## Key Features
- **Plug-and-Play Multi-AI**: Hot-reload API keys and switch models anytime in `/console` across **Google Gemini**, **OpenAI**, **Anthropic Claude**, and **OpenAI-Compatible** (OpenRouter / Groq / DeepSeek / Ollama).
- **100% Real RAG Techniques**:
  - Heading-aware recursive semantic chunker with sliding-window overlap (`chunk_size`, `chunk_overlap`).
  - 768-dim vector embeddings (`pgvector` HNSW cosine index).
  - Hybrid Retrieval combining Vector Cosine Similarity + PostgreSQL `tsvector` FTS via **Reciprocal Rank Fusion (RRF)**.
  - Grounded generation with inline `[1]`, `[2]` citations & anti-hallucination system prompt.
- **Embedded Admin Console (`/console`)**: RAG Chat Playground, Document Upload & Chunk Inspector, Dynamic AI Key Manager, and MCP Guide.
- **Built-in MCP Server (`/mcp` & `cmd/mcp`)**: JSON-RPC 2.0 Streamable HTTP + Stdio.

## Run Locally
```bash
cp .env.example .env
go test -v ./...
go run ./cmd/server
```
