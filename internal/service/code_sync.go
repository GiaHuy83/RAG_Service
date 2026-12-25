package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"strings"

	"rag-service/internal/chunker"
	"rag-service/internal/domain"
)

// SyncCodeFiles incrementally ingests/updates source code files for Coding Agents.
// Unchanged files (matching content_hash) are skipped with 0 embedding/LLM calls.
func (s *RAGService) SyncCodeFiles(ctx context.Context, req domain.SyncCodeFilesRequest) (*domain.SyncCodeFilesResponse, error) {
	if len(req.Files) == 0 {
		return nil, fmt.Errorf("%w: files array is required", domain.ErrInvalidInput)
	}
	ns := strings.TrimSpace(req.Namespace)
	if ns == "" {
		ns = "default"
	}

	resp := &domain.SyncCodeFilesResponse{
		Namespace:   ns,
		DocumentIDs: make([]string, 0, len(req.Files)),
	}

	activeSources := make(map[string]struct{}, len(req.Files))
	for _, f := range req.Files {
		cleanSource := strings.TrimLeft(strings.ReplaceAll(strings.TrimSpace(f.Path), "\\", "/"), "/")
		trimmedContent := strings.TrimSpace(f.Content)
		if cleanSource == "" || trimmedContent == "" {
			continue
		}
		activeSources[cleanSource] = struct{}{}

		sum := sha256.Sum256([]byte(trimmedContent))
		newHash := hex.EncodeToString(sum[:])

		existing, err := s.repo.GetDocumentBySource(ctx, ns, cleanSource)
		if err == nil && existing != nil && existing.ContentHash == newHash {
			resp.SkippedUnchanged++
			resp.DocumentIDs = append(resp.DocumentIDs, existing.ID)
			continue
		}

		catPath := strings.TrimSpace(f.CategoryPath)
		if catPath == "" {
			dir := path.Dir(cleanSource)
			if dir == "." || dir == "/" || dir == "" {
				catPath = "code"
			} else {
				catPath = NormalizeCategoryPath("code/" + dir)
			}
		}

		// Extract top symbols for a zero-token summary
		segs := chunker.Split(f.Content, chunker.Options{
			ChunkSize:    s.defaultChunkSize,
			ChunkOverlap: s.defaultChunkOverlap,
			Filename:     cleanSource,
			ContentType:  f.ContentType,
		})
		var syms []string
		seenSym := make(map[string]struct{})
		for _, seg := range segs {
			sym := strings.TrimSpace(seg.Symbol)
			if sym == "" || sym == "module" {
				continue
			}
			if _, ok := seenSym[sym]; ok {
				continue
			}
			seenSym[sym] = struct{}{}
			syms = append(syms, sym)
			if len(syms) >= 8 {
				break
			}
		}
		summary := "Source file " + cleanSource
		if len(syms) > 0 {
			summary += " — symbols: " + strings.Join(syms, ", ")
		}

		doc, err := s.IngestDocument(ctx, domain.IngestDocumentRequest{
			Namespace:      ns,
			Title:          path.Base(cleanSource),
			Source:         cleanSource,
			ContentType:    f.ContentType,
			Content:        f.Content,
			EmbedProvider:  req.EmbedProvider,
			CategoryPath:   catPath,
			Summary:        summary,
			UpsertBySource: true,
			AllowedRoles:   req.AllowedRoles,
		})
		if err != nil {
			return nil, err
		}
		if existing != nil {
			resp.Updated++
		} else {
			resp.Ingested++
		}
		resp.DocumentIDs = append(resp.DocumentIDs, doc.ID)
	}

	if req.DeleteMissing {
		entries, err := s.repo.ListNamespaceIndex(ctx, ns, "code")
		if err == nil {
			for _, e := range entries {
				if e.Source == "" {
					continue
				}
				if _, keep := activeSources[e.Source]; !keep {
					if err := s.DeleteDocument(ctx, e.ID); err == nil {
						resp.Deleted++
					}
				}
			}
		}
	}

	return resp, nil
}
