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

	"github.com/lib/pq"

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
			search_tokens   TEXT NOT NULL DEFAULT '',
			allowed_roles   JSONB NOT NULL DEFAULT '["*"]'::jsonb,
			metadata        JSONB NOT NULL DEFAULT '{}'::jsonb,
			created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`, s.tbl("documents")),
		fmt.Sprintf(`ALTER TABLE %s ADD COLUMN IF NOT EXISTS category_path TEXT NOT NULL DEFAULT 'general'`, s.tbl("documents")),
		fmt.Sprintf(`ALTER TABLE %s ADD COLUMN IF NOT EXISTS cross_paths JSONB NOT NULL DEFAULT '[]'::jsonb`, s.tbl("documents")),
		fmt.Sprintf(`ALTER TABLE %s ADD COLUMN IF NOT EXISTS summary TEXT NOT NULL DEFAULT ''`, s.tbl("documents")),
		fmt.Sprintf(`ALTER TABLE %s ADD COLUMN IF NOT EXISTS toc_outline JSONB NOT NULL DEFAULT '[]'::jsonb`, s.tbl("documents")),
		fmt.Sprintf(`ALTER TABLE %s ADD COLUMN IF NOT EXISTS search_tokens TEXT NOT NULL DEFAULT ''`, s.tbl("documents")),
		fmt.Sprintf(`ALTER TABLE %s ADD COLUMN IF NOT EXISTS allowed_roles JSONB NOT NULL DEFAULT '["*"]'::jsonb`, s.tbl("documents")),
		fmt.Sprintf(`ALTER TABLE %s ADD COLUMN IF NOT EXISTS index_fts TSVECTOR GENERATED ALWAYS AS (setweight(to_tsvector('simple', COALESCE(title, '') || ' ' || COALESCE(category_path, '') || ' ' || COALESCE(source, '')), 'A') || setweight(to_tsvector('simple', COALESCE(search_tokens, '')), 'B') || setweight(to_tsvector('simple', COALESCE(summary, '')), 'C')) STORED`, s.tbl("documents")),
		fmt.Sprintf(`CREATE INDEX IF NOT EXISTS idx_%s_documents_ns ON %s (namespace, created_at DESC)`, s.schema, s.tbl("documents")),
		fmt.Sprintf(`CREATE INDEX IF NOT EXISTS idx_%s_documents_cat ON %s (namespace, category_path)`, s.schema, s.tbl("documents")),
		fmt.Sprintf(`CREATE INDEX IF NOT EXISTS idx_%s_documents_index_fts ON %s USING GIN (index_fts)`, s.schema, s.tbl("documents")),
		fmt.Sprintf(`CREATE INDEX IF NOT EXISTS idx_%s_documents_ns_source ON %s (namespace, source)`, s.schema, s.tbl("documents")),
		fmt.Sprintf(`CREATE INDEX IF NOT EXISTS idx_%s_documents_roles ON %s USING GIN (allowed_roles)`, s.schema, s.tbl("documents")),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			id              BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
			document_id     TEXT NOT NULL REFERENCES %s (id) ON DELETE CASCADE,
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
		)`, s.tbl("chunks"), s.tbl("documents")),
		fmt.Sprintf(`ALTER TABLE %s ADD COLUMN IF NOT EXISTS symbol TEXT NOT NULL DEFAULT ''`, s.tbl("chunks")),
		fmt.Sprintf(`ALTER TABLE %s ADD COLUMN IF NOT EXISTS line_start INTEGER NOT NULL DEFAULT 0`, s.tbl("chunks")),
		fmt.Sprintf(`ALTER TABLE %s ADD COLUMN IF NOT EXISTS line_end INTEGER NOT NULL DEFAULT 0`, s.tbl("chunks")),
		fmt.Sprintf(`ALTER TABLE %s ADD COLUMN IF NOT EXISTS search_tokens TEXT NOT NULL DEFAULT ''`, s.tbl("chunks")),
		fmt.Sprintf(`ALTER TABLE %s ADD COLUMN IF NOT EXISTS allowed_roles JSONB NOT NULL DEFAULT '["*"]'::jsonb`, s.tbl("chunks")),
		fmt.Sprintf(`ALTER TABLE %s ADD COLUMN IF NOT EXISTS ident_fts TSVECTOR GENERATED ALWAYS AS (to_tsvector('simple', COALESCE(symbol, '') || ' ' || COALESCE(search_tokens, ''))) STORED`, s.tbl("chunks")),
		fmt.Sprintf(`CREATE INDEX IF NOT EXISTS idx_%s_chunks_ns ON %s (namespace, document_id)`, s.schema, s.tbl("chunks")),
		fmt.Sprintf(`CREATE INDEX IF NOT EXISTS idx_%s_chunks_fts ON %s USING GIN (fts)`, s.schema, s.tbl("chunks")),
		fmt.Sprintf(`CREATE INDEX IF NOT EXISTS idx_%s_chunks_ident_fts ON %s USING GIN (ident_fts)`, s.schema, s.tbl("chunks")),
		fmt.Sprintf(`CREATE INDEX IF NOT EXISTS idx_%s_chunks_roles ON %s USING GIN (allowed_roles)`, s.schema, s.tbl("chunks")),
		fmt.Sprintf(`CREATE INDEX IF NOT EXISTS idx_%s_chunks_hnsw ON %s USING hnsw (embedding extensions.vector_cosine_ops)`, s.schema, s.tbl("chunks")),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			provider         TEXT PRIMARY KEY CHECK (provider IN ('gemini','openai','claude','openai_compat','web_search','classifier')),
			enabled          BOOLEAN NOT NULL DEFAULT FALSE,
			is_default_chat  BOOLEAN NOT NULL DEFAULT FALSE,
			is_default_embed BOOLEAN NOT NULL DEFAULT FALSE,
			config           JSONB NOT NULL DEFAULT '{}'::jsonb,
			updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`, s.tbl("provider_configs")),
		fmt.Sprintf(`ALTER TABLE %s DROP CONSTRAINT IF EXISTS provider_configs_provider_check`, s.tbl("provider_configs")),
		fmt.Sprintf(`ALTER TABLE %s ADD CONSTRAINT provider_configs_provider_check CHECK (provider IN ('gemini','openai','claude','openai_compat','web_search','classifier'))`, s.tbl("provider_configs")),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			namespace          TEXT NOT NULL DEFAULT 'default',
			role               TEXT NOT NULL,
			allowed_prefixes   JSONB NOT NULL DEFAULT '["*"]'::jsonb,
			denied_prefixes    JSONB NOT NULL DEFAULT '[]'::jsonb,
			allow_web_search   BOOLEAN NOT NULL DEFAULT TRUE,
			max_context_tokens INTEGER NOT NULL DEFAULT 0,
			updated_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			PRIMARY KEY (namespace, role)
		)`, s.tbl("role_policies")),
		fmt.Sprintf(`ALTER TABLE %s ENABLE ROW LEVEL SECURITY`, s.tbl("documents")),
		fmt.Sprintf(`ALTER TABLE %s ENABLE ROW LEVEL SECURITY`, s.tbl("chunks")),
		fmt.Sprintf(`ALTER TABLE %s ENABLE ROW LEVEL SECURITY`, s.tbl("provider_configs")),
		fmt.Sprintf(`ALTER TABLE %s ENABLE ROW LEVEL SECURITY`, s.tbl("role_policies")),
	}
	for _, st := range stmts {
		if _, err := s.db.ExecContext(ctx, st); err != nil {
			return fmt.Errorf("migrate failed: %w", err)
		}
	}
	return nil
}

func marshalStringSliceOrDefault(in []string, def []string) []byte {
	target := in
	if len(target) == 0 {
		target = def
	}
	b, err := json.Marshal(target)
	if err != nil {
		b, _ = json.Marshal(def)
	}
	return b
}

func (s *Store) insertChunksTx(ctx context.Context, tx *sql.Tx, doc *domain.Document, chunks []domain.Chunk) error {
	rolesJSON := marshalStringSliceOrDefault(doc.AllowedRoles, []string{"*"})
	qChunk := fmt.Sprintf(`INSERT INTO %s (
		document_id, namespace, chunk_index, heading, symbol, line_start, line_end,
		content, search_tokens, allowed_roles, token_estimate, embedding, metadata
	) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12::extensions.vector,$13)`, s.tbl("chunks"))

	for _, c := range chunks {
		cMeta := []byte("{}")
		if len(c.Metadata) > 0 {
			if b, err := json.Marshal(c.Metadata); err == nil {
				cMeta = b
			}
		}
		cRoles := rolesJSON
		if len(c.AllowedRoles) > 0 {
			cRoles = marshalStringSliceOrDefault(c.AllowedRoles, []string{"*"})
		}
		var vec any
		if len(c.Embedding) == domain.EmbeddingDimension {
			vec = formatVectorLiteral(c.Embedding)
		}
		if _, err := tx.ExecContext(ctx, qChunk,
			doc.ID, doc.Namespace, c.ChunkIndex, c.Heading, c.Symbol, c.LineStart, c.LineEnd,
			c.Content, c.SearchTokens, cRoles, c.TokenEstimate, vec, cMeta,
		); err != nil {
			return err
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
	crossJSON := marshalStringSliceOrDefault(doc.CrossPaths, []string{})
	tocJSON := marshalStringSliceOrDefault(doc.TOCOutline, []string{})
	rolesJSON := marshalStringSliceOrDefault(doc.AllowedRoles, []string{"*"})
	catPath := strings.TrimSpace(doc.CategoryPath)
	if catPath == "" {
		catPath = "general"
	}

	qDoc := fmt.Sprintf(`INSERT INTO %s (
		id, namespace, title, source, content_type, content_hash,
		chunk_count, char_count, chunk_size, chunk_overlap, embed_provider,
		category_path, cross_paths, summary, toc_outline, search_tokens, allowed_roles, metadata
	) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18)`, s.tbl("documents"))

	if _, err := tx.ExecContext(ctx, qDoc,
		doc.ID, doc.Namespace, doc.Title, doc.Source, doc.ContentType, doc.ContentHash,
		doc.ChunkCount, doc.CharCount, doc.ChunkSize, doc.ChunkOverlap, doc.EmbedProvider,
		catPath, crossJSON, doc.Summary, tocJSON, doc.SearchTokens, rolesJSON, metaJSON,
	); err != nil {
		return err
	}

	if err := s.insertChunksTx(ctx, tx, doc, chunks); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) UpdateDocumentPermissions(ctx context.Context, id string, allowedRoles []string, categoryPath *string) (*domain.Document, error) {
	rolesJSON := marshalStringSliceOrDefault(allowedRoles, []string{"*"})
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var res sql.Result
	if categoryPath != nil && strings.TrimSpace(*categoryPath) != "" {
		res, err = tx.ExecContext(ctx,
			fmt.Sprintf(`UPDATE %s SET allowed_roles = $2, category_path = $3, updated_at = NOW() WHERE id = $1`, s.tbl("documents")),
			id, rolesJSON, strings.TrimSpace(*categoryPath),
		)
	} else {
		res, err = tx.ExecContext(ctx,
			fmt.Sprintf(`UPDATE %s SET allowed_roles = $2, updated_at = NOW() WHERE id = $1`, s.tbl("documents")),
			id, rolesJSON,
		)
	}
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, domain.ErrDocumentNotFound
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`UPDATE %s SET allowed_roles = $2 WHERE document_id = $1`, s.tbl("chunks")), id, rolesJSON); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetDocument(ctx, id)
}

func (s *Store) UpsertDocumentWithChunks(ctx context.Context, doc *domain.Document, chunks []domain.Chunk) error {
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
	crossJSON := marshalStringSliceOrDefault(doc.CrossPaths, []string{})
	tocJSON := marshalStringSliceOrDefault(doc.TOCOutline, []string{})
	rolesJSON := marshalStringSliceOrDefault(doc.AllowedRoles, []string{"*"})
	catPath := strings.TrimSpace(doc.CategoryPath)
	if catPath == "" {
		catPath = "general"
	}

	qDoc := fmt.Sprintf(`UPDATE %s SET
		title=$2, source=$3, content_type=$4, content_hash=$5,
		chunk_count=$6, char_count=$7, chunk_size=$8, chunk_overlap=$9, embed_provider=$10,
		category_path=$11, cross_paths=$12, summary=$13, toc_outline=$14, search_tokens=$15,
		allowed_roles=$16, metadata=$17, updated_at=NOW()
		WHERE id = $1`, s.tbl("documents"))

	res, err := tx.ExecContext(ctx, qDoc,
		doc.ID, doc.Title, doc.Source, doc.ContentType, doc.ContentHash,
		doc.ChunkCount, doc.CharCount, doc.ChunkSize, doc.ChunkOverlap, doc.EmbedProvider,
		catPath, crossJSON, doc.Summary, tocJSON, doc.SearchTokens, rolesJSON, metaJSON,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return s.SaveDocumentWithChunks(ctx, doc, chunks)
	}

	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`DELETE FROM %s WHERE document_id = $1`, s.tbl("chunks")), doc.ID); err != nil {
		return err
	}
	if err := s.insertChunksTx(ctx, tx, doc, chunks); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) UpdateDocumentPermissions(ctx context.Context, id string, allowedRoles []string, categoryPath *string) (*domain.Document, error) {
	rolesJSON := marshalStringSliceOrDefault(allowedRoles, []string{"*"})
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var res sql.Result
	if categoryPath != nil && strings.TrimSpace(*categoryPath) != "" {
		res, err = tx.ExecContext(ctx,
			fmt.Sprintf(`UPDATE %s SET allowed_roles = $2, category_path = $3, updated_at = NOW() WHERE id = $1`, s.tbl("documents")),
			id, rolesJSON, strings.TrimSpace(*categoryPath),
		)
	} else {
		res, err = tx.ExecContext(ctx,
			fmt.Sprintf(`UPDATE %s SET allowed_roles = $2, updated_at = NOW() WHERE id = $1`, s.tbl("documents")),
			id, rolesJSON,
		)
	}
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, domain.ErrDocumentNotFound
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`UPDATE %s SET allowed_roles = $2 WHERE document_id = $1`, s.tbl("chunks")), id, rolesJSON); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetDocument(ctx, id)
}

func scanDocumentRow(scan func(dest ...any) error) (*domain.Document, error) {
	var d domain.Document
	var crossBytes, tocBytes, rolesBytes, metaBytes []byte
	err := scan(
		&d.ID, &d.Namespace, &d.Title, &d.Source, &d.ContentType, &d.ContentHash,
		&d.ChunkCount, &d.CharCount, &d.ChunkSize, &d.ChunkOverlap, &d.EmbedProvider,
		&d.CategoryPath, &crossBytes, &d.Summary, &tocBytes, &d.SearchTokens, &rolesBytes, &metaBytes,
		&d.CreatedAt, &d.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	if len(crossBytes) > 0 {
		_ = json.Unmarshal(crossBytes, &d.CrossPaths)
	}
	if len(tocBytes) > 0 {
		_ = json.Unmarshal(tocBytes, &d.TOCOutline)
	}
	if len(rolesBytes) > 0 {
		_ = json.Unmarshal(rolesBytes, &d.AllowedRoles)
	}
	if len(d.AllowedRoles) == 0 {
		d.AllowedRoles = []string{"*"}
	}
	if len(metaBytes) > 0 {
		_ = json.Unmarshal(metaBytes, &d.Metadata)
	}
	return &d, nil
}

func (s *Store) GetDocument(ctx context.Context, id string) (*domain.Document, error) {
	q := fmt.Sprintf(`SELECT id, namespace, title, source, content_type, content_hash,
		chunk_count, char_count, chunk_size, chunk_overlap, embed_provider,
		category_path, cross_paths, summary, toc_outline, search_tokens, allowed_roles, metadata, created_at, updated_at
		FROM %s WHERE id = $1`, s.tbl("documents"))
	d, err := scanDocumentRow(s.db.QueryRowContext(ctx, q, id).Scan)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrDocumentNotFound
		}
		return nil, err
	}
	return d, nil
}

func (s *Store) GetDocumentBySource(ctx context.Context, namespace, source string) (*domain.Document, error) {
	ns := strings.TrimSpace(namespace)
	if ns == "" {
		ns = "default"
	}
	q := fmt.Sprintf(`SELECT id, namespace, title, source, content_type, content_hash,
		chunk_count, char_count, chunk_size, chunk_overlap, embed_provider,
		category_path, cross_paths, summary, toc_outline, search_tokens, allowed_roles, metadata, created_at, updated_at
		FROM %s WHERE namespace = $1 AND source = $2 ORDER BY updated_at DESC LIMIT 1`, s.tbl("documents"))
	d, err := scanDocumentRow(s.db.QueryRowContext(ctx, q, ns, source).Scan)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrDocumentNotFound
		}
		return nil, err
	}
	return d, nil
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
		category_path, cross_paths, summary, toc_outline, search_tokens, allowed_roles, metadata, created_at, updated_at
		FROM %s%s ORDER BY created_at DESC LIMIT $%d OFFSET $%d`, s.tbl("documents"), where, idx, idx+1)
	rows, err := s.db.QueryContext(ctx, q, append(append([]any{}, args...), limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var out []*domain.Document
	for rows.Next() {
		d, err := scanDocumentRow(rows.Scan)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, d)
	}
	return out, total, rows.Err()
}

func (s *Store) ListDocumentChunks(ctx context.Context, documentID string) ([]domain.Chunk, error) {
	q := fmt.Sprintf(`SELECT c.id, c.document_id, d.title, d.source, c.namespace, c.chunk_index, c.heading,
		c.symbol, c.line_start, c.line_end, c.content, c.search_tokens, c.allowed_roles, c.token_estimate, c.created_at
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
		var rolesBytes []byte
		if err := rows.Scan(
			&c.ID, &c.DocumentID, &c.DocumentTitle, &c.Source, &c.Namespace, &c.ChunkIndex, &c.Heading,
			&c.Symbol, &c.LineStart, &c.LineEnd, &c.Content, &c.SearchTokens, &rolesBytes, &c.TokenEstimate, &c.CreatedAt,
		); err != nil {
			return nil, err
		}
		if len(rolesBytes) > 0 {
			_ = json.Unmarshal(rolesBytes, &c.AllowedRoles)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) ListChunksByDocuments(ctx context.Context, documentIDs []string) (map[string][]domain.Chunk, error) {
	out := make(map[string][]domain.Chunk, len(documentIDs))
	if len(documentIDs) == 0 {
		return out, nil
	}
	q := fmt.Sprintf(`SELECT c.id, c.document_id, d.title, d.source, c.namespace, c.chunk_index, c.heading,
		c.symbol, c.line_start, c.line_end, c.content, c.search_tokens, c.allowed_roles, c.token_estimate, c.created_at
		FROM %s c JOIN %s d ON d.id = c.document_id
		WHERE c.document_id = ANY($1) ORDER BY c.document_id ASC, c.chunk_index ASC`, s.tbl("chunks"), s.tbl("documents"))
	rows, err := s.db.QueryContext(ctx, q, pq.Array(documentIDs))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var c domain.Chunk
		var rolesBytes []byte
		if err := rows.Scan(
			&c.ID, &c.DocumentID, &c.DocumentTitle, &c.Source, &c.Namespace, &c.ChunkIndex, &c.Heading,
			&c.Symbol, &c.LineStart, &c.LineEnd, &c.Content, &c.SearchTokens, &rolesBytes, &c.TokenEstimate, &c.CreatedAt,
		); err != nil {
			return nil, err
		}
		if len(rolesBytes) > 0 {
			_ = json.Unmarshal(rolesBytes, &c.AllowedRoles)
		}
		out[c.DocumentID] = append(out[c.DocumentID], c)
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
		q = fmt.Sprintf(`SELECT id, namespace, title, source, category_path, cross_paths, summary, toc_outline, search_tokens, allowed_roles, chunk_count, char_count, updated_at
			FROM %s WHERE namespace = $1 ORDER BY category_path ASC, title ASC`, s.tbl("documents"))
		args = []any{ns}
	} else {
		likePrefix := prefix + "/%"
		q = fmt.Sprintf(`SELECT id, namespace, title, source, category_path, cross_paths, summary, toc_outline, search_tokens, allowed_roles, chunk_count, char_count, updated_at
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
		var crossBytes, tocBytes, rolesBytes []byte
		if err := rows.Scan(
			&e.ID, &e.Namespace, &e.Title, &e.Source, &e.CategoryPath,
			&crossBytes, &e.Summary, &tocBytes, &e.SearchTokens, &rolesBytes, &e.ChunkCount, &e.CharCount, &e.UpdatedAt,
		); err != nil {
			return nil, err
		}
		if len(crossBytes) > 0 {
			_ = json.Unmarshal(crossBytes, &e.CrossPaths)
		}
		if len(tocBytes) > 0 {
			_ = json.Unmarshal(tocBytes, &e.TOCOutline)
		}
		if len(rolesBytes) > 0 {
			_ = json.Unmarshal(rolesBytes, &e.AllowedRoles)
		}
		if len(e.AllowedRoles) == 0 {
			e.AllowedRoles = []string{"*"}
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
	trimmedQuery := strings.TrimSpace(query)
	if trimmedQuery == "" {
		return []domain.DocumentIndexEntry{}, nil
	}
	rawTokens := strings.Fields(strings.ToLower(trimmedQuery))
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

	q := fmt.Sprintf(`SELECT id, namespace, title, source, category_path, cross_paths, summary, toc_outline, search_tokens, allowed_roles, chunk_count, char_count, updated_at,
		COALESCE(ts_rank_cd(index_fts, websearch_to_tsquery('simple', $2)), 0.0) AS fts_rank
		FROM %s
		WHERE namespace = $1 AND (
			index_fts @@ websearch_to_tsquery('simple', $2)
			OR title ILIKE '%%' || $3 || '%%'
			OR source ILIKE '%%' || $3 || '%%'
			OR category_path ILIKE '%%' || $3 || '%%'
		)
		ORDER BY fts_rank DESC, updated_at DESC LIMIT $4`, s.tbl("documents"))

	rows, err := s.db.QueryContext(ctx, q, ns, trimmedQuery, tokens[0], limit*3)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.DocumentIndexEntry
	for rows.Next() {
		var e domain.DocumentIndexEntry
		var crossBytes, tocBytes, rolesBytes []byte
		var ftsRank float64
		if err := rows.Scan(
			&e.ID, &e.Namespace, &e.Title, &e.Source, &e.CategoryPath,
			&crossBytes, &e.Summary, &tocBytes, &e.SearchTokens, &rolesBytes, &e.ChunkCount, &e.CharCount, &e.UpdatedAt, &ftsRank,
		); err != nil {
			return nil, err
		}
		if len(crossBytes) > 0 {
			_ = json.Unmarshal(crossBytes, &e.CrossPaths)
		}
		if len(tocBytes) > 0 {
			_ = json.Unmarshal(tocBytes, &e.TOCOutline)
		}
		if len(rolesBytes) > 0 {
			_ = json.Unmarshal(rolesBytes, &e.AllowedRoles)
		}
		if len(e.AllowedRoles) == 0 {
			e.AllowedRoles = []string{"*"}
		}
		titleLower := strings.ToLower(e.Title + " " + e.Source)
		catLower := strings.ToLower(e.CategoryPath + " " + strings.Join(e.CrossPaths, " "))
		tocLower := strings.ToLower(strings.Join(e.TOCOutline, " ") + " " + e.SearchTokens)
		sumLower := strings.ToLower(e.Summary)
		score := ftsRank * 4.0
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
	return s.HybridSearchScoped(ctx, namespace, queryText, queryEmbedding, topK, domain.AccessScope{BypassRBAC: true})
}

func (s *Store) HybridSearchScoped(ctx context.Context, namespace, queryText string, queryEmbedding []float32, topK int, scope domain.AccessScope) ([]domain.RetrievedChunk, error) {
	if topK <= 0 || topK > 30 {
		topK = 5
	}
	ns := strings.TrimSpace(namespace)
	if ns == "" {
		ns = "default"
	}

	rolesArg := scope.CallerRoles
	if len(rolesArg) == 0 {
		rolesArg = []string{"__none__"}
	}
	fetchLimit := topK * 3
	if len(scope.AllowedPrefixes) > 0 || len(scope.DeniedPrefixes) > 0 {
		fetchLimit = topK * 5
	}

	roleFilter := `($6::bool OR allowed_roles @> '["*"]'::jsonb OR EXISTS (SELECT 1 FROM jsonb_array_elements_text(allowed_roles) r WHERE r = ANY($5)))`
	roleFilterJoined := `($6::bool OR c.allowed_roles @> '["*"]'::jsonb OR EXISTS (SELECT 1 FROM jsonb_array_elements_text(c.allowed_roles) r WHERE r = ANY($5)))`

	var hits []domain.RetrievedChunk
	var err error
	if len(queryEmbedding) == domain.EmbeddingDimension {
		vecLit := formatVectorLiteral(queryEmbedding)
		q := fmt.Sprintf(`
			WITH vec AS (
				SELECT id,
				       1.0 - (embedding <=> $7::extensions.vector) AS vscore,
				       ROW_NUMBER() OVER (ORDER BY embedding <=> $7::extensions.vector ASC) AS vrnk
				FROM %s
				WHERE namespace = $1 AND embedding IS NOT NULL AND %s
				ORDER BY embedding <=> $7::extensions.vector ASC
				LIMIT $3
			),
			kw AS (
				SELECT id,
				       GREATEST(ts_rank_cd(fts, plainto_tsquery('simple', $2)), ts_rank_cd(ident_fts, plainto_tsquery('simple', $2))) AS krank,
				       ROW_NUMBER() OVER (ORDER BY GREATEST(ts_rank_cd(fts, plainto_tsquery('simple', $2)), ts_rank_cd(ident_fts, plainto_tsquery('simple', $2))) DESC) AS krnk
				FROM %s
				WHERE namespace = $1 AND %s AND (fts @@ plainto_tsquery('simple', $2) OR ident_fts @@ plainto_tsquery('simple', $2))
				ORDER BY krank DESC
				LIMIT $3
			),
			merged AS (
				SELECT COALESCE(vec.id, kw.id) AS id,
				       COALESCE(vec.vscore, 0.0) AS vscore,
				       COALESCE(kw.krank, 0.0) AS krank,
				       (COALESCE(1.0 / (60.0 + vec.vrnk), 0.0) + COALESCE(1.0 / (60.0 + kw.krnk), 0.0)) AS rrf
				FROM vec FULL OUTER JOIN kw ON vec.id = kw.id
			)
			SELECT c.id, c.document_id, d.title, d.source, d.category_path, c.namespace, c.chunk_index, c.heading,
			       c.symbol, c.line_start, c.line_end, c.content, c.allowed_roles, c.token_estimate,
			       m.vscore, m.krank, m.rrf
			FROM merged m
			JOIN %s c ON c.id = m.id
			JOIN %s d ON d.id = c.document_id
			ORDER BY m.rrf DESC, m.vscore DESC
			LIMIT $4`,
			s.tbl("chunks"), roleFilter, s.tbl("chunks"), roleFilter, s.tbl("chunks"), s.tbl("documents"),
		)
		hits, err = s.scanRetrieved(s.db.QueryContext(ctx, q, ns, queryText, topK*4, fetchLimit, pq.Array(rolesArg), scope.BypassRBAC, vecLit))
	} else {
		qFTS := fmt.Sprintf(`
			SELECT c.id, c.document_id, d.title, d.source, d.category_path, c.namespace, c.chunk_index, c.heading,
			       c.symbol, c.line_start, c.line_end, c.content, c.allowed_roles, c.token_estimate,
			       0.0 AS vscore,
			       GREATEST(ts_rank_cd(c.fts, plainto_tsquery('simple', $2)), ts_rank_cd(c.ident_fts, plainto_tsquery('simple', $2))) AS krank,
			       GREATEST(ts_rank_cd(c.fts, plainto_tsquery('simple', $2)), ts_rank_cd(c.ident_fts, plainto_tsquery('simple', $2))) AS rrf
			FROM %s c
			JOIN %s d ON d.id = c.document_id
			WHERE c.namespace = $1 AND %s AND (
				c.fts @@ plainto_tsquery('simple', $2)
				OR c.ident_fts @@ plainto_tsquery('simple', $2)
				OR c.content ILIKE '%%' || $2 || '%%'
			)
			ORDER BY krank DESC, c.chunk_index ASC
			LIMIT $4`, s.tbl("chunks"), s.tbl("documents"), roleFilterJoined)
		_ = topK * 4
		hits, err = s.scanRetrieved(s.db.QueryContext(ctx, qFTS, ns, queryText, topK*4, fetchLimit, pq.Array(rolesArg), scope.BypassRBAC))
	}
	if err != nil {
		return nil, err
	}
	if len(scope.AllowedPrefixes) > 0 || len(scope.DeniedPrefixes) > 0 {
		filtered := make([]domain.RetrievedChunk, 0, len(hits))
		for _, h := range hits {
			cat := ""
			if h.Metadata != nil {
				cat = h.Metadata["category_path"]
			}
			if domainCategoryAllowed(cat, scope) {
				filtered = append(filtered, h)
			}
		}
		hits = filtered
	}
	if len(hits) > topK {
		hits = hits[:topK]
	}
	return hits, nil
}

func domainCategoryAllowed(cat string, scope domain.AccessScope) bool {
	if scope.BypassRBAC {
		return true
	}
	c := strings.Trim(strings.ToLower(strings.TrimSpace(cat)), "/")
	if c == "" {
		c = "general"
	}
	for _, dp := range scope.DeniedPrefixes {
		d := strings.Trim(strings.ToLower(strings.TrimSpace(dp)), "/")
		if d != "" && (c == d || strings.HasPrefix(c, d+"/")) {
			return false
		}
	}
	if len(scope.AllowedPrefixes) == 0 {
		return true
	}
	for _, ap := range scope.AllowedPrefixes {
		a := strings.Trim(strings.ToLower(strings.TrimSpace(ap)), "/")
		if a == "*" || a == "" || c == a || strings.HasPrefix(c, a+"/") {
			return true
		}
	}
	return false
}

func (s *Store) scanRetrieved(rows *sql.Rows, err error) ([]domain.RetrievedChunk, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.RetrievedChunk
	for rows.Next() {
		var rc domain.RetrievedChunk
		var catPath string
		var rolesBytes []byte
		if err := rows.Scan(
			&rc.ID, &rc.DocumentID, &rc.DocumentTitle, &rc.Source, &catPath, &rc.Namespace,
			&rc.ChunkIndex, &rc.Heading, &rc.Symbol, &rc.LineStart, &rc.LineEnd,
			&rc.Content, &rolesBytes, &rc.TokenEstimate,
			&rc.VectorScore, &rc.KeywordRank, &rc.RRFScore,
		); err != nil {
			return nil, err
		}
		if len(rolesBytes) > 0 {
			_ = json.Unmarshal(rolesBytes, &rc.AllowedRoles)
		}
		if rc.Metadata == nil {
			rc.Metadata = map[string]string{}
		}
		rc.Metadata["category_path"] = catPath
		out = append(out, rc)
	}
	return out, rows.Err()
}

func (s *Store) UpsertRolePolicy(ctx context.Context, policy domain.RolePolicy) error {
	ns := strings.TrimSpace(policy.Namespace)
	if ns == "" {
		ns = "default"
	}
	role := strings.ToLower(strings.TrimSpace(policy.Role))
	if role == "" {
		return fmt.Errorf("%w: role is required", domain.ErrInvalidInput)
	}
	allowJSON := marshalStringSliceOrDefault(policy.AllowedPrefixes, []string{"*"})
	denyJSON := marshalStringSliceOrDefault(policy.DeniedPrefixes, []string{})
	q := fmt.Sprintf(`INSERT INTO %s (namespace, role, allowed_prefixes, denied_prefixes, allow_web_search, max_context_tokens, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,NOW())
		ON CONFLICT (namespace, role) DO UPDATE SET
			allowed_prefixes = EXCLUDED.allowed_prefixes,
			denied_prefixes = EXCLUDED.denied_prefixes,
			allow_web_search = EXCLUDED.allow_web_search,
			max_context_tokens = EXCLUDED.max_context_tokens,
			updated_at = NOW()`, s.tbl("role_policies"))
	_, err := s.db.ExecContext(ctx, q, ns, role, allowJSON, denyJSON, policy.AllowWebSearch, policy.MaxContextTokens)
	return err
}

func (s *Store) ListRolePolicies(ctx context.Context, namespace string) ([]domain.RolePolicy, error) {
	ns := strings.TrimSpace(namespace)
	var q string
	var args []any
	if ns != "" {
		q = fmt.Sprintf(`SELECT namespace, role, allowed_prefixes, denied_prefixes, allow_web_search, max_context_tokens, updated_at FROM %s WHERE namespace = $1 ORDER BY role ASC`, s.tbl("role_policies"))
		args = []any{ns}
	} else {
		q = fmt.Sprintf(`SELECT namespace, role, allowed_prefixes, denied_prefixes, allow_web_search, max_context_tokens, updated_at FROM %s ORDER BY namespace ASC, role ASC`, s.tbl("role_policies"))
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.RolePolicy
	for rows.Next() {
		var p domain.RolePolicy
		var allowBytes, denyBytes []byte
		if err := rows.Scan(&p.Namespace, &p.Role, &allowBytes, &denyBytes, &p.AllowWebSearch, &p.MaxContextTokens, &p.UpdatedAt); err != nil {
			return nil, err
		}
		if len(allowBytes) > 0 {
			_ = json.Unmarshal(allowBytes, &p.AllowedPrefixes)
		}
		if len(denyBytes) > 0 {
			_ = json.Unmarshal(denyBytes, &p.DeniedPrefixes)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) DeleteRolePolicy(ctx context.Context, namespace, role string) error {
	ns := strings.TrimSpace(namespace)
	if ns == "" {
		ns = "default"
	}
	_, err := s.db.ExecContext(ctx, fmt.Sprintf(`DELETE FROM %s WHERE namespace = $1 AND role = $2`, s.tbl("role_policies")), ns, strings.ToLower(strings.TrimSpace(role)))
	return err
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
