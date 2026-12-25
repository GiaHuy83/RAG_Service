-- ============================================================================
-- RAG Service — Supabase PostgreSQL + pgvector Schema Migration
-- ============================================================================
-- Shares the same Supabase PostgreSQL instance as Auth App (`public`),
-- Payment Gateway (`payments`), Notification Service (`notifications`), and
-- File Service (`files`), isolated inside its own `rag` schema.
-- ============================================================================

CREATE EXTENSION IF NOT EXISTS vector WITH SCHEMA extensions;

CREATE SCHEMA IF NOT EXISTS rag;
REVOKE ALL ON SCHEMA rag FROM PUBLIC;

-- 1. Ingested Knowledge Documents
CREATE TABLE IF NOT EXISTS rag.documents (
    id              TEXT PRIMARY KEY,
    namespace       TEXT NOT NULL DEFAULT 'default',
    title           TEXT NOT NULL,
    source          TEXT NOT NULL DEFAULT 'manual',
    content_type    TEXT NOT NULL DEFAULT 'text/markdown',
    content_hash    TEXT NOT NULL,
    chunk_count     INTEGER NOT NULL DEFAULT 0,
    char_count      INTEGER NOT NULL DEFAULT 0,
    chunk_size      INTEGER NOT NULL DEFAULT 800,
    chunk_overlap   INTEGER NOT NULL DEFAULT 150,
    embed_provider  TEXT NOT NULL DEFAULT '',
    category_path   TEXT NOT NULL DEFAULT 'general',
    cross_paths     JSONB NOT NULL DEFAULT '[]'::jsonb,
    summary         TEXT NOT NULL DEFAULT '',
    toc_outline     JSONB NOT NULL DEFAULT '[]'::jsonb,
    search_tokens   TEXT NOT NULL DEFAULT '',
    allowed_roles   JSONB NOT NULL DEFAULT '["*"]'::jsonb,
    metadata        JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_rag_documents_namespace
    ON rag.documents (namespace, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_rag_documents_category
    ON rag.documents (namespace, category_path);

-- Idempotent column upgrades for existing databases
ALTER TABLE rag.documents ADD COLUMN IF NOT EXISTS category_path TEXT NOT NULL DEFAULT 'general';
ALTER TABLE rag.documents ADD COLUMN IF NOT EXISTS cross_paths JSONB NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE rag.documents ADD COLUMN IF NOT EXISTS summary TEXT NOT NULL DEFAULT '';
ALTER TABLE rag.documents ADD COLUMN IF NOT EXISTS toc_outline JSONB NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE rag.documents ADD COLUMN IF NOT EXISTS search_tokens TEXT NOT NULL DEFAULT '';
ALTER TABLE rag.documents ADD COLUMN IF NOT EXISTS allowed_roles JSONB NOT NULL DEFAULT '["*"]'::jsonb;
ALTER TABLE rag.documents ADD COLUMN IF NOT EXISTS index_fts TSVECTOR GENERATED ALWAYS AS (
    setweight(to_tsvector('simple', COALESCE(title, '') || ' ' || COALESCE(category_path, '') || ' ' || COALESCE(source, '')), 'A') ||
    setweight(to_tsvector('simple', COALESCE(search_tokens, '')), 'B') ||
    setweight(to_tsvector('simple', COALESCE(summary, '')), 'C')
) STORED;

CREATE INDEX IF NOT EXISTS idx_rag_documents_index_fts
    ON rag.documents USING GIN (index_fts);

CREATE INDEX IF NOT EXISTS idx_rag_documents_ns_source
    ON rag.documents (namespace, source);

CREATE INDEX IF NOT EXISTS idx_rag_documents_roles
    ON rag.documents USING GIN (allowed_roles);

-- 2. Chunked Segments + 768-dim pgvector Embedding + Full-Text Search (Hybrid RAG)
CREATE TABLE IF NOT EXISTS rag.chunks (
    id              BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    document_id     TEXT NOT NULL REFERENCES rag.documents (id) ON DELETE CASCADE,
    namespace       TEXT NOT NULL DEFAULT 'default',
    chunk_index     INTEGER NOT NULL,
    heading         TEXT NOT NULL DEFAULT '',
    symbol          TEXT NOT NULL DEFAULT '',
    line_start      INTEGER NOT NULL DEFAULT 0,
    line_end        INTEGER NOT NULL DEFAULT 0,
    content         TEXT NOT NULL,
    search_tokens   TEXT NOT NULL DEFAULT '',
    allowed_roles   JSONB NOT NULL DEFAULT '["*"]'::jsonb,
    token_estimate  INTEGER NOT NULL DEFAULT 0,
    embedding       extensions.vector(768),
    fts             TSVECTOR GENERATED ALWAYS AS (to_tsvector('simple', COALESCE(heading, '') || ' ' || content)) STORED,
    metadata        JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (document_id, chunk_index)
);

ALTER TABLE rag.chunks ADD COLUMN IF NOT EXISTS symbol TEXT NOT NULL DEFAULT '';
ALTER TABLE rag.chunks ADD COLUMN IF NOT EXISTS line_start INTEGER NOT NULL DEFAULT 0;
ALTER TABLE rag.chunks ADD COLUMN IF NOT EXISTS line_end INTEGER NOT NULL DEFAULT 0;
ALTER TABLE rag.chunks ADD COLUMN IF NOT EXISTS search_tokens TEXT NOT NULL DEFAULT '';
ALTER TABLE rag.chunks ADD COLUMN IF NOT EXISTS allowed_roles JSONB NOT NULL DEFAULT '["*"]'::jsonb;
ALTER TABLE rag.chunks ADD COLUMN IF NOT EXISTS ident_fts TSVECTOR GENERATED ALWAYS AS (
    to_tsvector('simple', COALESCE(symbol, '') || ' ' || COALESCE(search_tokens, ''))
) STORED;

CREATE INDEX IF NOT EXISTS idx_rag_chunks_namespace
    ON rag.chunks (namespace, document_id);

CREATE INDEX IF NOT EXISTS idx_rag_chunks_fts
    ON rag.chunks USING GIN (fts);

CREATE INDEX IF NOT EXISTS idx_rag_chunks_ident_fts
    ON rag.chunks USING GIN (ident_fts);

CREATE INDEX IF NOT EXISTS idx_rag_chunks_roles
    ON rag.chunks USING GIN (allowed_roles);

CREATE INDEX IF NOT EXISTS idx_rag_chunks_embedding_hnsw
    ON rag.chunks USING hnsw (embedding extensions.vector_cosine_ops);

-- 3. Dynamic AI Provider & Web Search Credentials (Hot-reloaded via /console)
CREATE TABLE IF NOT EXISTS rag.provider_configs (
    provider         TEXT PRIMARY KEY CHECK (provider IN ('gemini', 'openai', 'claude', 'openai_compat', 'web_search', 'classifier', 'file_service')),
    enabled          BOOLEAN NOT NULL DEFAULT FALSE,
    is_default_chat  BOOLEAN NOT NULL DEFAULT FALSE,
    is_default_embed BOOLEAN NOT NULL DEFAULT FALSE,
    config           JSONB NOT NULL DEFAULT '{}'::jsonb,
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

ALTER TABLE rag.provider_configs DROP CONSTRAINT IF EXISTS provider_configs_provider_check;
ALTER TABLE rag.provider_configs ADD CONSTRAINT provider_configs_provider_check
    CHECK (provider IN ('gemini', 'openai', 'claude', 'openai_compat', 'web_search', 'classifier', 'file_service'));

-- 4. Role-Based Access Policies (RBAC Scope Guardrails)
CREATE TABLE IF NOT EXISTS rag.role_policies (
    namespace          TEXT NOT NULL DEFAULT 'default',
    role               TEXT NOT NULL,
    allowed_prefixes   JSONB NOT NULL DEFAULT '["*"]'::jsonb,
    denied_prefixes    JSONB NOT NULL DEFAULT '[]'::jsonb,
    allow_web_search   BOOLEAN NOT NULL DEFAULT TRUE,
    max_context_tokens INTEGER NOT NULL DEFAULT 0,
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (namespace, role)
);

-- 5. Security: Row Level Security
ALTER TABLE rag.documents        ENABLE ROW LEVEL SECURITY;
ALTER TABLE rag.chunks           ENABLE ROW LEVEL SECURITY;
ALTER TABLE rag.provider_configs ENABLE ROW LEVEL SECURITY;
ALTER TABLE rag.role_policies    ENABLE ROW LEVEL SECURITY;
