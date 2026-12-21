# RAG Service — MCP Server Guide

Connect any AI Agent via Streamable HTTP (`/mcp`) using `mcp.example.json`:
```json
{
  "mcpServers": {
    "rag-service": {
      "url": "http://localhost:8083/mcp",
      "headers": { "X-API-Key": "rag-dev-key-change-me" }
    }
  }
}
```

## Available MCP Tools
- `check_health` — DB/pgvector status & active AI providers
- `ingest_document` — Chunk, embed, and store a document
- `list_documents` / `delete_document` — Manage knowledge base documents
- `search_chunks` — Hybrid RRF retrieval (vector cosine + keyword FTS)
- `rag_query` — Full RAG grounded answer with citations using chosen AI provider
- `get_integration_guide` — Read `AI_GUIDE.md`
