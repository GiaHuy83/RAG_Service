package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"rag-service/internal/domain"
)

var validSchemaRe = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

// Store implements domain.RAGRepository backed by Supabase PostgreSQL + pgvector (`rag` schema).
type Store struct {
	db     *sql.DB
	schema string
}

func New(db *sql.DB, schema string) (*Store, error) {
	if schema == "" {
		schema = "rag"
	}
	if !validSchemaRe.MatchString(schema) {
		return nil, fmt.Errorf("invalid postgres schema name %q", schema)
	}
	return &Store{db: db, schema: schema}, nil
}

func (s *Store) tbl(name string) string { return s.schema + "." + name }
func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

func (s *Store) Migrate(ctx context.Context) error {
	stmts := []string{
		`CREATE EXTENSION IF NOT EXISTS vector WITH SCHEMA extensions`,
		fmt.Sprintf(`CREATE SCHEMA IF NOT EXISTS %s`, s.schema),
		fmt.Sprintf(`REVOKE ALL ON SCHEMA %s FROM PUBLIC`, s.schema),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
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
		)`, s.tbl("documents")),
		fmt.Sprintf(`ALTER TABLE %s ADD COLUMN IF NOT EXISTS category_path TEXT NOT NULL DEFAULT 'general'`, s.tbl("documents")),
		fmt.Sprintf(`ALTER TABLE %s ADD COLUMN IF NOT EXISTS cross_paths JSONB NOT NULL DEFAULT '[]'::jsonb`, s.tbl("documents")),
		fmt.Sprintf(`ALTER TABLE %s ADD COLUMN IF NOT EXISTS summary TEXT NOT NULL DEFAULT ''`, s.tbl("documents")),
		fmt.Sprintf(`ALTER TABLE %s ADD COLUMN IF NOT EXISTS toc_outline JSONB NOT NULL DEFAULT '[]'::jsonb`, s.tbl("documents")),
		fmt.Sprintf(`CREATE INDEX IF NOT EXISTS idx_%s_documents_ns ON %s (namespace, created_at DESC)`, s.schema, s.tbl("documents")),
		fmt.Sprintf(`CREATE INDEX IF NOT EXISTS idx_%s_documents_cat ON %s (namespace, category_path)`, s.schema, s.tbl("documents")),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			id              BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
			document_id     TEXT NOT NULL REFERENCES %s (id) ON DELETE CASCADE,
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
		)`, s.tbl("chunks"), s.tbl("documents")),
		fmt.Sprintf(`CREATE INDEX IF NOT EXISTS idx_%s_chunks_ns ON %s (namespace, document_id)`, s.schema, s.tbl("chunks")),
		fmt.Sprintf(`CREATE INDEX IF NOT EXISTS idx_%s_chunks_fts ON %s USING GIN (fts)`, s.schema, s.tbl("chunks")),
		fmt.Sprintf(`CREATE INDEX IF NOT EXISTS idx_%s_chunks_hnsw ON %s USING hnsw (embedding extensions.vector_cosine_ops)`, s.schema, s.tbl("chunks")),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			provider         TEXT PRIMARY KEY CHECK (provider IN ('gemini','openai','claude','openai_compat')),
			enabled          BOOLEAN NOT NULL DEFAULT FALSE,
			is_default_chat  BOOLEAN NOT NULL DEFAULT FALSE,
			is_default_embed BOOLEAN NOT NULL DEFAULT FALSE,
			config           JSONB NOT NULL DEFAULT '{}'::jsonb,
			updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`, s.tbl("provider_configs")),
		fmt.Sprintf(`ALTER TABLE %s ENABLE ROW LEVEL SECURITY`, s.tbl("documents")),
		fmt.Sprintf(`ALTER TABLE %s ENABLE ROW LEVEL SECURITY`, s.tbl("chunks")),
		fmt.Sprintf(`ALTER TABLE %s ENABLE ROW LEVEL SECURITY`, s.tbl("provider_configs")),
	}
	for _, st := range stmts {
		if _, err := s.db.ExecContext(ctx, st); err != nil {
			return fmt.Errorf("migrate failed: %w", err)
		}
	}
	return nil
}

func (s *Store) SaveDocumentWithChunks(ctx context.Context, doc *domain.Document, chunks []domain.Chunk) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	metaJSON := []byte("{}")
	if len(doc.Metadata) > 0 {
		if b, err := json.Marshal(doc.Metadata); err == nil {
			metaJSON = b
		}
	}
	crossJSON := []byte("[]")
	if len(doc.CrossPaths) > 0 {
		if b, err := json.Marshal(doc.CrossPaths); err == nil {
			crossJSON = b
		}
	}
	tocJSON := []byte("[]")
	if len(doc.TOCOutline) > 0 {
		if b, err := json.Marshal(doc.TOCOutline); err == nil {
			tocJSON = b
		}
	}
	catPath := strings.TrimSpace(doc.CategoryPath)
	if catPath == "" {
		catPath = "general"
	}

	qDoc := fmt.Sprintf(`INSERT INTO %s (
		id, namespace, title, source, content_type, content_hash,
		chunk_count, char_count, chunk_size, chunk_overlap, embed_provider,
		category_path, cross_paths, summary, toc_outline, metadata
	) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)`, s.tbl("documents"))

	if _, err := tx.ExecContext(ctx, qDoc,
		doc.ID, doc.Namespace, doc.Title, doc.Source, doc.ContentType, doc.ContentHash,
		doc.ChunkCount, doc.CharCount, doc.ChunkSize, doc.ChunkOverlap, doc.EmbedProvider,
		catPath, crossJSON, doc.Summary, tocJSON, metaJSON,
	); err != nil {
		return err
	}

	qChunk := fmt.Sprintf(`INSERT INTO %s (
		document_id, namespace, chunk_index, heading, content, token_estimate, embedding, metadata
	) VALUES ($1,$2,$3,$4,$5,$6,$7::extensions.vector,$8)`, s.tbl("chunks"))

	for _, c := range chunks {
		cMeta := []byte("{}")
		if len(c.Metadata) > 0 {
			if b, err := json.Marshal(c.Metadata); err == nil {
				cMeta = b
			}
		}
		var vec any
		if len(c.Embedding) == domain.EmbeddingDimension {
			vec = formatVectorLiteral(c.Embedding)
		}
		if _, err := tx.ExecContext(ctx, qChunk,
			doc.ID, doc.Namespace, c.ChunkIndex, c.Heading, c.Content, c.TokenEstimate, vec, cMeta,
		); err != nil {
			return err
		}
	}

	return tx.Commit()
}

func (s *Store) GetDocument(ctx context.Context, id string) (*domain.Document, error) {
	q := fmt.Sprintf(`SELECT id, namespace, title, source, content_type, content_hash,
		chunk_count, char_count, chunk_size, chunk_overlap, embed_provider,
		category_path, cross_paths, summary, toc_outline, metadata, created_at, updated_at
		FROM %s WHERE id = $1`, s.tbl("documents"))
	var d domain.Document
	var crossBytes, tocBytes, metaBytes []byte
	err := s.db.QueryRowContext(ctx, q, id).Scan(
		&d.ID, &d.Namespace, &d.Title, &d.Source, &d.ContentType, &d.ContentHash,
		&d.ChunkCount, &d.CharCount, &d.ChunkSize, &d.ChunkOverlap, &d.EmbedProvider,
		&d.CategoryPath, &crossBytes, &d.Summary, &tocBytes, &metaBytes, &d.CreatedAt, &d.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrDocumentNotFound
		}
		return nil, err
	}
	if len(crossBytes) > 0 {
		_ = json.Unmarshal(crossBytes, &d.CrossPaths)
	}
	if len(tocBytes) > 0 {
		_ = json.Unmarshal(tocBytes, &d.TOCOutline)
	}
	if len(metaBytes) > 0 {
		_ = json.Unmarshal(metaBytes, &d.Metadata)
	}
	return &d, nil
}

func (s *Store) ListDocuments(ctx context.Context, namespace, search string, limit, offset int) ([]*domain.Document, int64, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}

	var conds []string
	var args []any
	idx := 1
	if ns := strings.TrimSpace(namespace); ns != "" {
		conds = append(conds, fmt.Sprintf("namespace = $%d", idx))
		args = append(args, ns)
		idx++
	}
	if q := strings.TrimSpace(search); q != "" {
		like := "%" + q + "%"
		conds = append(conds, fmt.Sprintf("(title ILIKE $%d OR source ILIKE $%d OR id ILIKE $%d)", idx, idx, idx))
		args = append(args, like)
		idx++
	}

	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}

	var total int64
	if err := s.db.QueryRowContext(ctx, fmt.Sprintf(`SELECT COUNT(*) FROM %s%s`, s.tbl("documents"), where), args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	q := fmt.Sprintf(`SELECT id, namespace, title, source, content_type, content_hash,
		chunk_count, char_count, chunk_size, chunk_overlap, embed_provider,
		category_path, cross_paths, summary, toc_outline, metadata, created_at, updated_at
		FROM %s%s ORDER BY created_at DESC LIMIT $%d OFFSET $%d`, s.tbl("documents"), where, idx, idx+1)
	rows, err := s.db.QueryContext(ctx, q, append(append([]any{}, args...), limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var out []*domain.Document
	for rows.Next() {
		var d domain.Document
		var crossBytes, tocBytes, metaBytes []byte
		if err := rows.Scan(
			&d.ID, &d.Namespace, &d.Title, &d.Source, &d.ContentType, &d.ContentHash,
			&d.ChunkCount, &d.CharCount, &d.ChunkSize, &d.ChunkOverlap, &d.EmbedProvider,
			&d.CategoryPath, &crossBytes, &d.Summary, &tocBytes, &metaBytes, &d.CreatedAt, &d.UpdatedAt,
		); err != nil {
			return nil, 0, err
		}
		if len(crossBytes) > 0 {
			_ = json.Unmarshal(crossBytes, &d.CrossPaths)
		}
		if len(tocBytes) > 0 {
			_ = json.Unmarshal(tocBytes, &d.TOCOutline)
		}
		if len(metaBytes) > 0 {
			_ = json.Unmarshal(metaBytes, &d.Metadata)
		}
		out = append(out, &d)
	}
	return out, total, rows.Err()
}

func (s *Store) ListDocumentChunks(ctx context.Context, documentID string) ([]domain.Chunk, error) {
	q := fmt.Sprintf(`SELECT c.id, c.document_id, d.title, c.namespace, c.chunk_index, c.heading, c.content, c.token_estimate, c.created_at
		FROM %s c JOIN %s d ON d.id = c.document_id
		WHERE c.document_id = $1 ORDER BY c.chunk_index ASC`, s.tbl("chunks"), s.tbl("documents"))
	rows, err := s.db.QueryContext(ctx, q, documentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.Chunk
	for rows.Next() {
		var c domain.Chunk
		if err := rows.Scan(&c.ID, &c.DocumentID, &c.DocumentTitle, &c.Namespace, &c.ChunkIndex, &c.Heading, &c.Content, &c.TokenEstimate, &c.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) DeleteDocument(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, fmt.Sprintf(`DELETE FROM %s WHERE id = $1`, s.tbl("documents")), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return domain.ErrDocumentNotFound
	}
	return nil
}

func (s *Store) GetStats(ctx context.Context) (*domain.RAGStats, error) {
	stats := &domain.RAGStats{}
	_ = s.db.QueryRowContext(ctx, fmt.Sprintf(`SELECT COUNT(*), COUNT(DISTINCT namespace), COUNT(DISTINCT category_path) FROM %s`, s.tbl("documents"))).Scan(&stats.DocumentCount, &stats.Namespaces, &stats.CategoryCount)
	_ = s.db.QueryRowContext(ctx, fmt.Sprintf(`SELECT COUNT(*), COUNT(embedding) FROM %s`, s.tbl("chunks"))).Scan(&stats.ChunkCount, &stats.EmbeddedChunks)
	return stats, nil
}

func (s *Store) ListNamespaceIndex(ctx context.Context, namespace, pathPrefix string) ([]domain.DocumentIndexEntry, error) {
	ns := strings.TrimSpace(namespace)
	if ns == "" {
		ns = "default"
	}
	prefix := strings.Trim(strings.TrimSpace(pathPrefix), "/")

	var q string
	var args []any
	if prefix == "" {
		q = fmt.Sprintf(`SELECT id, namespace, title, source, category_path, cross_paths, summary, toc_outline, chunk_count, char_count, updated_at
			FROM %s WHERE namespace = $1 ORDER BY category_path ASC, title ASC`, s.tbl("documents"))
		args = []any{ns}
	} else {
		likePrefix := prefix + "/%"
		q = fmt.Sprintf(`SELECT id, namespace, title, source, category_path, cross_paths, summary, toc_outline, chunk_count, char_count, updated_at
			FROM %s
			WHERE namespace = $1 AND (
				category_path = $2 OR category_path LIKE $3 OR (
					jsonb_typeof(cross_paths) = 'array' AND EXISTS (
						SELECT 1 FROM jsonb_array_elements_text(cross_paths) xp
						WHERE xp = $2 OR xp LIKE $3
					)
				)
			)
			ORDER BY category_path ASC, title ASC`, s.tbl("documents"))
		args = []any{ns, prefix, likePrefix}
	}

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.DocumentIndexEntry
	for rows.Next() {
		var e domain.DocumentIndexEntry
		var crossBytes, tocBytes []byte
		if err := rows.Scan(
			&e.ID, &e.Namespace, &e.Title, &e.Source, &e.CategoryPath,
			&crossBytes, &e.Summary, &tocBytes, &e.ChunkCount, &e.CharCount, &e.UpdatedAt,
		); err != nil {
			return nil, err
		}
		if len(crossBytes) > 0 {
			_ = json.Unmarshal(crossBytes, &e.CrossPaths)
		}
		if len(tocBytes) > 0 {
			_ = json.Unmarshal(tocBytes, &e.TOCOutline)
		}
		if prefix != "" && e.CategoryPath != prefix && !strings.HasPrefix(e.CategoryPath, prefix+"/") {
			e.IsCrossRef = true
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) SearchDocumentIndex(ctx context.Context, namespace, query string, limit int) ([]domain.DocumentIndexEntry, error) {
	ns := strings.TrimSpace(namespace)
	if ns == "" {
		ns = "default"
	}
	if limit <= 0 || limit > 50 {
		limit = 15
	}
	rawTokens := strings.Fields(strings.ToLower(strings.TrimSpace(query)))
	var tokens []string
	for _, t := range rawTokens {
		if len(t) >= 2 {
			tokens = append(tokens, t)
		}
		if len(tokens) >= 6 {
			break
		}
	}
	if len(tokens) == 0 {
		return []domain.DocumentIndexEntry{}, nil
	}

	var orConds []string
	args := []any{ns}
	idx := 2
	for _, tok := range tokens {
		like := "%" + tok + "%"
		orConds = append(orConds, fmt.Sprintf("(title ILIKE $%d OR category_path ILIKE $%d OR summary ILIKE $%d OR toc_outline::text ILIKE $%d)", idx, idx, idx, idx))
		args = append(args, like)
		idx++
	}

	q := fmt.Sprintf(`SELECT id, namespace, title, source, category_path, cross_paths, summary, toc_outline, chunk_count, char_count, updated_at
		FROM %s WHERE namespace = $1 AND (%s)
		ORDER BY updated_at DESC LIMIT $%d`, s.tbl("documents"), strings.Join(orConds, " OR "), idx)
	args = append(args, limit*3)

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.DocumentIndexEntry
	for rows.Next() {
		var e domain.DocumentIndexEntry
		var crossBytes, tocBytes []byte
		if err := rows.Scan(
			&e.ID, &e.Namespace, &e.Title, &e.Source, &e.CategoryPath,
			&crossBytes, &e.Summary, &tocBytes, &e.ChunkCount, &e.CharCount, &e.UpdatedAt,
		); err != nil {
			return nil, err
		}
		if len(crossBytes) > 0 {
			_ = json.Unmarshal(crossBytes, &e.CrossPaths)
		}
		if len(tocBytes) > 0 {
			_ = json.Unmarshal(tocBytes, &e.TOCOutline)
		}
		titleLower := strings.ToLower(e.Title)
		catLower := strings.ToLower(e.CategoryPath + " " + strings.Join(e.CrossPaths, " "))
		tocLower := strings.ToLower(strings.Join(e.TOCOutline, " "))
		sumLower := strings.ToLower(e.Summary)
		score := 0.0
		for _, tok := range tokens {
			if strings.Contains(titleLower, tok) {
				score += 3.0
			}
			if strings.Contains(catLower, tok) {
				score += 2.0
			}
			if strings.Contains(tocLower, tok) {
				score += 2.0
			}
			if strings.Contains(sumLower, tok) {
				score += 1.5
			}
		}
		e.Score = score
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Sort by computed relevance score descending
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j].Score > out[i].Score {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// HybridSearch executes pgvector cosine similarity + PostgreSQL tsvector full-text search
// merged via Reciprocal Rank Fusion (RRF, k=60).
func (s *Store) HybridSearch(ctx context.Context, namespace, queryText string, queryEmbedding []float32, topK int) ([]domain.RetrievedChunk, error) {
	if topK <= 0 || topK > 30 {
		topK = 5
	}
	ns := strings.TrimSpace(namespace)
	if ns == "" {
		ns = "default"
	}

	if len(queryEmbedding) == domain.EmbeddingDimension {
		vecLit := formatVectorLiteral(queryEmbedding)
		q := fmt.Sprintf(`
			WITH vec AS (
				SELECT id,
				       1.0 - (embedding <=> $2::extensions.vector) AS vscore,
				       ROW_NUMBER() OVER (ORDER BY embedding <=> $2::extensions.vector ASC) AS vrnk
				FROM %s
				WHERE namespace = $1 AND embedding IS NOT NULL
				ORDER BY embedding <=> $2::extensions.vector ASC
				LIMIT $4
			),
			kw AS (
				SELECT id,
				       ts_rank_cd(fts, plainto_tsquery('simple', $3)) AS krank,
				       ROW_NUMBER() OVER (ORDER BY ts_rank_cd(fts, plainto_tsquery('simple', $3)) DESC) AS krnk
				FROM %s
				WHERE namespace = $1 AND fts @@ plainto_tsquery('simple', $3)
				ORDER BY krank DESC
				LIMIT $4
			),
			merged AS (
				SELECT COALESCE(vec.id, kw.id) AS id,
				       COALESCE(vec.vscore, 0.0) AS vscore,
				       COALESCE(kw.krank, 0.0) AS krank,
				       (COALESCE(1.0 / (60.0 + vec.vrnk), 0.0) + COALESCE(1.0 / (60.0 + kw.krnk), 0.0)) AS rrf
				FROM vec FULL OUTER JOIN kw ON vec.id = kw.id
			)
			SELECT c.id, c.document_id, d.title, c.namespace, c.chunk_index, c.heading, c.content, c.token_estimate,
			       m.vscore, m.krank, m.rrf
			FROM merged m
			JOIN %s c ON c.id = m.id
			JOIN %s d ON d.id = c.document_id
			ORDER BY m.rrf DESC, m.vscore DESC
			LIMIT $5`,
			s.tbl("chunks"), s.tbl("chunks"), s.tbl("chunks"), s.tbl("documents"),
		)
		return s.scanRetrieved(s.db.QueryContext(ctx, q, ns, vecLit, queryText, topK*4, topK))
	}

	// Keyword FTS fallback when no embedding provider is configured
	qFTS := fmt.Sprintf(`
		SELECT c.id, c.document_id, d.title, c.namespace, c.chunk_index, c.heading, c.content, c.token_estimate,
		       0.0 AS vscore,
		       ts_rank_cd(c.fts, plainto_tsquery('simple', $2)) AS krank,
		       ts_rank_cd(c.fts, plainto_tsquery('simple', $2)) AS rrf
		FROM %s c
		JOIN %s d ON d.id = c.document_id
		WHERE c.namespace = $1 AND (c.fts @@ plainto_tsquery('simple', $2) OR c.content ILIKE '%%' || $2 || '%%')
		ORDER BY krank DESC, c.chunk_index ASC
		LIMIT $3`, s.tbl("chunks"), s.tbl("documents"))
	return s.scanRetrieved(s.db.QueryContext(ctx, qFTS, ns, queryText, topK))
}

func (s *Store) scanRetrieved(rows *sql.Rows, err error) ([]domain.RetrievedChunk, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.RetrievedChunk
	for rows.Next() {
		var rc domain.RetrievedChunk
		if err := rows.Scan(
			&rc.ID, &rc.DocumentID, &rc.DocumentTitle, &rc.Namespace,
			&rc.ChunkIndex, &rc.Heading, &rc.Content, &rc.TokenEstimate,
			&rc.VectorScore, &rc.KeywordRank, &rc.RRFScore,
		); err != nil {
			return nil, err
		}
		out = append(out, rc)
	}
	return out, rows.Err()
}

func (s *Store) UpsertProviderConfig(ctx context.Context, rec domain.ProviderConfigRecord) error {
	cfgJSON, err := encryptConfigJSON(rec.Config)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if rec.IsDefaultChat {
		_, _ = tx.ExecContext(ctx, fmt.Sprintf(`UPDATE %s SET is_default_chat = FALSE`, s.tbl("provider_configs")))
	}
	if rec.IsDefaultEmbed {
		_, _ = tx.ExecContext(ctx, fmt.Sprintf(`UPDATE %s SET is_default_embed = FALSE`, s.tbl("provider_configs")))
	}

	q := fmt.Sprintf(`INSERT INTO %s (provider, enabled, is_default_chat, is_default_embed, config, updated_at)
		VALUES ($1,$2,$3,$4,$5,NOW())
		ON CONFLICT (provider) DO UPDATE SET
			enabled = EXCLUDED.enabled,
			is_default_chat = EXCLUDED.is_default_chat,
			is_default_embed = EXCLUDED.is_default_embed,
			config = EXCLUDED.config,
			updated_at = NOW()`, s.tbl("provider_configs"))
	if _, err := tx.ExecContext(ctx, q, strings.ToLower(rec.Provider), rec.Enabled, rec.IsDefaultChat, rec.IsDefaultEmbed, cfgJSON); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) GetProviderConfig(ctx context.Context, provider string) (*domain.ProviderConfigRecord, error) {
	q := fmt.Sprintf(`SELECT provider, enabled, is_default_chat, is_default_embed, config, updated_at FROM %s WHERE provider = $1`, s.tbl("provider_configs"))
	var rec domain.ProviderConfigRecord
	var cfgBytes []byte
	err := s.db.QueryRowContext(ctx, q, strings.ToLower(strings.TrimSpace(provider))).Scan(
		&rec.Provider, &rec.Enabled, &rec.IsDefaultChat, &rec.IsDefaultEmbed, &cfgBytes, &rec.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrProviderNotFound
		}
		return nil, err
	}
	rec.Config = decryptConfigJSON(cfgBytes)
	return &rec, nil
}

func (s *Store) ListProviderConfigs(ctx context.Context) ([]domain.ProviderConfigRecord, error) {
	q := fmt.Sprintf(`SELECT provider, enabled, is_default_chat, is_default_embed, config, updated_at FROM %s ORDER BY provider ASC`, s.tbl("provider_configs"))
	rows, err := s.db.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.ProviderConfigRecord
	for rows.Next() {
		var rec domain.ProviderConfigRecord
		var cfgBytes []byte
		if err := rows.Scan(&rec.Provider, &rec.Enabled, &rec.IsDefaultChat, &rec.IsDefaultEmbed, &cfgBytes, &rec.UpdatedAt); err != nil {
			return nil, err
		}
		rec.Config = decryptConfigJSON(cfgBytes)
		out = append(out, rec)
	}
	return out, rows.Err()
}

func formatVectorLiteral(v []float32) string {
	var sb strings.Builder
	sb.WriteByte('[')
	for i, f := range v {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(strconv.FormatFloat(float64(f), 'f', 6, 32))
	}
	sb.WriteByte(']')
	return sb.String()
}
