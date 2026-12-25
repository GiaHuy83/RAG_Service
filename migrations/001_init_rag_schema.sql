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

-- 2. Chunked Segments + 768-dim pgvector Embedding + Full-Text Search (Hybrid RAG)
CREATE TABLE IF NOT EXISTS rag.chunks (
    id              BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    document_id     TEXT NOT NULL REFERENCES rag.documents (id) ON DELETE CASCADE,
    namespace       TEXT NOT NULL DEFAULT 'default',
    chunk_index     INTEGER NOT NULL,
    heading         TEXT NOT NULL DEFAULT '',
    content         TEXT NOT NULL,
    token_estimate  INTEGER NOT NULL DEFAULT 0,
    embedding       extensions.vector(768),
    fts             TSVECTOR GENERATED ALWAYS AS (to_tsvector('simple', COALESCE(heading, '') || ' ' || content)) STORED,
    metadata        JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (document_id, chunk_index)
);

CREATE INDEX IF NOT EXISTS idx_rag_chunks_namespace
    ON rag.chunks (namespace, document_id);

CREATE INDEX IF NOT EXISTS idx_rag_chunks_fts
    ON rag.chunks USING GIN (fts);

CREATE INDEX IF NOT EXISTS idx_rag_chunks_embedding_hnsw
    ON rag.chunks USING hnsw (embedding extensions.vector_cosine_ops);

-- 3. Dynamic AI Provider Credentials (Hot-reloaded via /console)
CREATE TABLE IF NOT EXISTS rag.provider_configs (
    provider         TEXT PRIMARY KEY CHECK (provider IN ('gemini', 'openai', 'claude', 'openai_compat')),
    enabled          BOOLEAN NOT NULL DEFAULT FALSE,
    is_default_chat  BOOLEAN NOT NULL DEFAULT FALSE,
    is_default_embed BOOLEAN NOT NULL DEFAULT FALSE,
    config           JSONB NOT NULL DEFAULT '{}'::jsonb,
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- 4. Security: Row Level Security
ALTER TABLE rag.documents        ENABLE ROW LEVEL SECURITY;
ALTER TABLE rag.chunks           ENABLE ROW LEVEL SECURITY;
ALTER TABLE rag.provider_configs ENABLE ROW LEVEL SECURITY;
