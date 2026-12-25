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
- `ingest_document` — Adaptive/code chunk, optionally `auto_classify`, `upsert_by_source`, RBAC `allowed_roles`, embed, and store a document
- `sync_code_files` — Incrementally sync source code files for Coding Agents (preserves `LineStart..LineEnd` & `Symbol`, skips unchanged `content_hash`)
- `ingest_file_ocr` — Ingest PDF/Image/Text (`data_base64`) via 2-tier native PDF + Vision AI OCR-to-Markdown
- `ocr_preview_file` — Preview Markdown extracted from PDF/Image without saving
- `list_documents` / `delete_document` — Manage knowledge base documents
- `update_document_permissions` — Update `allowed_roles` (and optional `category_path`) on an existing document without re-embedding
- `manage_role_policy` — List, upsert, or delete namespace RBAC role policies (`allowed_prefixes`, `denied_prefixes`, `allow_web_search`)
- `issue_scope_token` — Mint HMAC-signed `rscope_...` token for frontend/app RBAC enforcement
- `search_chunks` — RBAC-scoped Hybrid RRF retrieval (vector cosine + keyword FTS)
- `rag_query` — Full RAG grounded answer (`retrieval_strategy`: `hybrid | tree_index | auto`, `web_search_mode`: `off | fallback | always`, `caller_roles`)
- `get_integration_guide` — Read `AI_GUIDE.md`

## MCP Resources
- `rag://kb/entry-point` — Root Knowledge Base TOC JSON (includes `[roles: ...]` badges)
- `rag://guide/rbac` — Document Permissions & RBAC Enforcement Guide
