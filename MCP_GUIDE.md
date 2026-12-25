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
- `browse_knowledge_toc` — Navigate the Entry-Point Hierarchical TOC (`path`, `namespace`) in `O(log N)` hops
- `search_knowledge_index` — Search document titles, category paths, summaries, and headings without reading chunks
- `read_document_sections` — Read clean de-overlapped logical `# Heading` sections of a document
- `ingest_document` — Chunk, optionally `auto_classify` into `category_path`/`cross_paths`, embed, and store a document
- `ingest_file_ocr` — Ingest PDF/Image/Text (`data_base64`) via 2-tier native PDF + Vision AI OCR-to-Markdown
- `ocr_preview_file` — Preview Markdown extracted from PDF/Image without saving
- `list_documents` / `delete_document` — Manage knowledge base documents
- `search_chunks` — Hybrid RRF retrieval (vector cosine + keyword FTS)
- `rag_query` — Full RAG grounded answer with citations (`retrieval_strategy`: `hybrid | tree_index | auto`)
- `get_integration_guide` — Read `AI_GUIDE.md`

## MCP Resources
- `rag://kb/entry-point` — Root Knowledge Base TOC JSON
