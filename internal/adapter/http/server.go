package httpserver

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"rag-service/internal/domain"
	"rag-service/internal/service"
)

const maxBodyBytes = 10 << 20 // 10 MiB for document ingestion

type Server struct {
	svc     *service.RAGService
	apiKeys []string
	logger  *slog.Logger
	mux     *http.ServeMux
}

func New(svc *service.RAGService, apiKeys []string, logger *slog.Logger) *Server {
	if logger == nil {
		logger = slog.Default()
	}
	s := &Server{
		svc:     svc,
		apiKeys: apiKeys,
		logger:  logger,
		mux:     http.NewServeMux(),
	}

	s.mux.HandleFunc("GET /health", s.handleHealth)
	s.mux.Handle("POST /api/v1/documents", s.requireAPIKey(http.HandlerFunc(s.handleIngestDocument)))
	s.mux.Handle("POST /api/v1/documents/upload", s.requireAPIKey(http.HandlerFunc(s.handleUploadDocument)))
	s.mux.Handle("POST /api/v1/documents/ocr-preview", s.requireAPIKey(http.HandlerFunc(s.handleOCRPreview)))
	s.mux.Handle("GET /api/v1/documents", s.requireAPIKey(http.HandlerFunc(s.handleListDocuments)))
	s.mux.Handle("GET /api/v1/documents/{id}/chunks", s.requireAPIKey(http.HandlerFunc(s.handleListChunks)))
	s.mux.Handle("GET /api/v1/documents/{id}/sections", s.requireAPIKey(http.HandlerFunc(s.handleListSections)))
	s.mux.Handle("DELETE /api/v1/documents/{id}", s.requireAPIKey(http.HandlerFunc(s.handleDeleteDocument)))
	s.mux.Handle("GET /api/v1/kb/toc", s.requireAPIKey(http.HandlerFunc(s.handleKBTOC)))
	s.mux.Handle("GET /api/v1/kb/index-search", s.requireAPIKey(http.HandlerFunc(s.handleKBIndexSearch)))
	s.mux.Handle("POST /api/v1/rag/search", s.requireAPIKey(http.HandlerFunc(s.handleSearch)))
	s.mux.Handle("POST /api/v1/rag/query", s.requireAPIKey(http.HandlerFunc(s.handleQuery)))

	return s
}

func (s *Server) MountMCP(handler http.Handler) {
	if handler != nil {
		s.mux.Handle("/mcp", handler)
	}
}

func (s *Server) MountConsole(handler http.Handler) {
	if handler != nil {
		s.mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/console", http.StatusFound)
		})
		s.mux.Handle("/console", handler)
		s.mux.Handle("/console/", handler)
	}
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

func (s *Server) requireAPIKey(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		provided := strings.TrimSpace(r.Header.Get("X-API-Key"))
		if provided == "" || !s.validAPIKey(provided) {
			writeError(w, http.StatusUnauthorized, "unauthorized", "missing or invalid X-API-Key")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) validAPIKey(provided string) bool {
	pb := []byte(provided)
	for _, k := range s.apiKeys {
		if subtle.ConstantTimeCompare(pb, []byte(k)) == 1 {
			return true
		}
	}
	return false
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.HealthCheck(r.Context()); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "unhealthy", "error": err.Error()})
		return
	}
	defChat, defEmbed := s.svc.Defaults()
	writeJSON(w, http.StatusOK, map[string]any{
		"status":        "ok",
		"providers":     s.svc.ActiveProviders(),
		"default_chat":  defChat,
		"default_embed": defEmbed,
	})
}

func (s *Server) handleIngestDocument(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "failed to read request body")
		return
	}
	var req domain.IngestDocumentRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "malformed JSON payload")
		return
	}
	doc, err := s.svc.IngestDocument(r.Context(), req)
	if err != nil {
		s.mapError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, doc)
}

func (s *Server) handleUploadDocument(w http.ResponseWriter, r *http.Request) {
	req, err := s.parseFileRequest(w, r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_upload", err.Error())
		return
	}
	res, err := s.svc.IngestFile(r.Context(), req)
	if err != nil {
		s.mapError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, res)
}

func (s *Server) handleOCRPreview(w http.ResponseWriter, r *http.Request) {
	req, err := s.parseFileRequest(w, r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_upload", err.Error())
		return
	}
	data := req.Data
	if len(data) == 0 && strings.TrimSpace(req.DataBase64) != "" {
		res, err := s.svc.IngestFilePreviewOnly(r.Context(), req)
		if err != nil {
			s.mapError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
		return
	}
	res, err := s.svc.ExtractFileMarkdown(r.Context(), req.Filename, req.ContentType, data, req.OCRMode, req.OCRProvider)
	if err != nil {
		s.mapError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) parseFileRequest(w http.ResponseWriter, r *http.Request) (domain.IngestFileRequest, error) {
	const maxUploadBytes = 16 << 20
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadBytes)
	ct := strings.ToLower(r.Header.Get("Content-Type"))

	if strings.HasPrefix(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(maxUploadBytes); err != nil {
			return domain.IngestFileRequest{}, err
		}
		file, hdr, err := r.FormFile("file")
		if err != nil {
			return domain.IngestFileRequest{}, errors.New("missing multipart form field 'file'")
		}
		defer file.Close()
		data, err := io.ReadAll(io.LimitReader(file, 15<<20+1))
		if err != nil {
			return domain.IngestFileRequest{}, err
		}

		var cross []string
		if rawCross := strings.TrimSpace(r.FormValue("cross_paths")); rawCross != "" {
			for _, p := range strings.Split(rawCross, ",") {
				if tp := strings.TrimSpace(p); tp != "" {
					cross = append(cross, tp)
				}
			}
		}
		chunkSize, _ := strconv.Atoi(r.FormValue("chunk_size"))
		chunkOverlap, _ := strconv.Atoi(r.FormValue("chunk_overlap"))
		autoClassify := strings.EqualFold(strings.TrimSpace(r.FormValue("auto_classify")), "true") ||
			strings.TrimSpace(r.FormValue("auto_classify")) == "1"

		return domain.IngestFileRequest{
			Filename:      hdr.Filename,
			ContentType:   hdr.Header.Get("Content-Type"),
			Data:          data,
			Namespace:     r.FormValue("namespace"),
			Title:         r.FormValue("title"),
			Source:        r.FormValue("source"),
			CategoryPath:  r.FormValue("category_path"),
			CrossPaths:    cross,
			Summary:       r.FormValue("summary"),
			AutoClassify:  autoClassify,
			OCRMode:       r.FormValue("ocr_mode"),
			OCRProvider:   r.FormValue("ocr_provider"),
			ChatProvider:  r.FormValue("chat_provider"),
			EmbedProvider: r.FormValue("embed_provider"),
			ChunkSize:     chunkSize,
			ChunkOverlap:  chunkOverlap,
		}, nil
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		return domain.IngestFileRequest{}, err
	}
	var req domain.IngestFileRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return domain.IngestFileRequest{}, errors.New("malformed JSON payload")
	}
	return req, nil
}

func (s *Server) handleListDocuments(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	items, total, err := s.svc.ListDocuments(r.Context(), q.Get("namespace"), q.Get("search"), limit, offset)
	if err != nil {
		s.mapError(w, err)
		return
	}
	if items == nil {
		items = []*domain.Document{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": total})
}

func (s *Server) handleListChunks(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	chunks, err := s.svc.ListDocumentChunks(r.Context(), id)
	if err != nil {
		s.mapError(w, err)
		return
	}
	if chunks == nil {
		chunks = []domain.Chunk{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": chunks})
}

func (s *Server) handleListSections(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	heading := r.URL.Query().Get("heading")
	resp, err := s.svc.ReadDocumentSections(r.Context(), id, heading)
	if err != nil {
		s.mapError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleKBTOC(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	node, err := s.svc.GetKnowledgeTOC(r.Context(), q.Get("namespace"), q.Get("path"), limit)
	if err != nil {
		s.mapError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, node)
}

func (s *Server) handleKBIndexSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	items, err := s.svc.SearchKnowledgeIndex(r.Context(), q.Get("namespace"), q.Get("q"), limit)
	if err != nil {
		s.mapError(w, err)
		return
	}
	if items == nil {
		items = []domain.DocumentIndexEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleDeleteDocument(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.svc.DeleteDocument(r.Context(), id); err != nil {
		s.mapError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "failed to read body")
		return
	}
	var req domain.SearchRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "malformed JSON")
		return
	}
	hits, mode, embedProv, err := s.svc.Search(r.Context(), req)
	if err != nil {
		s.mapError(w, err)
		return
	}
	if hits == nil {
		hits = []domain.RetrievedChunk{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"retrieval_mode": mode,
		"embed_provider": embedProv,
		"items":          hits,
	})
}

func (s *Server) handleQuery(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "failed to read body")
		return
	}
	var req domain.QueryRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "malformed JSON")
		return
	}
	resp, err := s.svc.Query(r.Context(), req)
	if err != nil {
		s.mapError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) mapError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, domain.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, "invalid_input", err.Error())
	case errors.Is(err, domain.ErrUnauthorized):
		writeError(w, http.StatusUnauthorized, "unauthorized", err.Error())
	case errors.Is(err, domain.ErrDocumentNotFound):
		writeError(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, domain.ErrProviderNotFound), errors.Is(err, domain.ErrEmbeddingNotReady):
		writeError(w, http.StatusBadRequest, "provider_not_configured", err.Error())
	case errors.Is(err, domain.ErrProviderFailure):
		writeError(w, http.StatusBadGateway, "provider_error", err.Error())
	default:
		s.logger.Error("unhandled server error", "err", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "internal server error")
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": message}})
}
