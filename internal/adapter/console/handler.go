package console

import (
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"rag-service/internal/service"
)

type Handler struct {
	svc      *service.RAGService
	apiKeys  []string
	appURL   string
	dbSchema string
	mux      *http.ServeMux
}

func NewHandler(svc *service.RAGService, apiKeys []string, appURL, dbSchema string) *Handler {
	h := &Handler{
		svc:      svc,
		apiKeys:  apiKeys,
		appURL:   strings.TrimRight(appURL, "/"),
		dbSchema: dbSchema,
		mux:      http.NewServeMux(),
	}

	h.mux.HandleFunc("GET /console", h.handleUI)
	h.mux.HandleFunc("GET /console/", h.handleUI)
	h.mux.Handle("GET /console/api/overview", h.requireAuth(http.HandlerFunc(h.handleOverview)))
	h.mux.Handle("GET /console/api/providers", h.requireAuth(http.HandlerFunc(h.handleListProviders)))
	h.mux.Handle("PUT /console/api/providers/{provider}", h.requireAuth(http.HandlerFunc(h.handleSaveProvider)))

	return h
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) { h.mux.ServeHTTP(w, r) }

func (h *Handler) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := strings.TrimSpace(r.Header.Get("X-API-Key"))
		if token == "" {
			if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
				token = strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
			}
		}
		if token == "" || !h.validKey(token) {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized: invalid API key"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h *Handler) validKey(provided string) bool {
	pb := []byte(provided)
	for _, k := range h.apiKeys {
		if subtle.ConstantTimeCompare(pb, []byte(k)) == 1 {
			return true
		}
	}
	return false
}

func (h *Handler) handleUI(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; connect-src 'self'; object-src 'none'; base-uri 'self'; frame-ancestors 'none';")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(consoleHTML))
}

func (h *Handler) handleOverview(w http.ResponseWriter, r *http.Request) {
	stats, err := h.svc.GetStats(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	defChat, defEmbed := h.svc.Defaults()
	writeJSON(w, http.StatusOK, map[string]any{
		"app_url":          h.appURL,
		"db_schema":        h.dbSchema,
		"active_providers": h.svc.ActiveProviders(),
		"default_chat":     defChat,
		"default_embed":    defEmbed,
		"stats":            stats,
	})
}

func (h *Handler) handleListProviders(w http.ResponseWriter, r *http.Request) {
	configs, err := h.svc.ListProviderConfigs(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"providers": configs})
}

func (h *Handler) handleSaveProvider(w http.ResponseWriter, r *http.Request) {
	providerName := r.PathValue("provider")
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "failed to read body"})
		return
	}
	var req struct {
		Enabled        bool              `json:"enabled"`
		IsDefaultChat  bool              `json:"is_default_chat"`
		IsDefaultEmbed bool              `json:"is_default_embed"`
		Config         map[string]string `json:"config"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
		return
	}
	if err := h.svc.SaveProviderConfig(r.Context(), providerName, req.Enabled, req.IsDefaultChat, req.IsDefaultEmbed, req.Config); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	defChat, defEmbed := h.svc.Defaults()
	writeJSON(w, http.StatusOK, map[string]any{
		"saved":            true,
		"provider":         strings.ToLower(providerName),
		"active_providers": h.svc.ActiveProviders(),
		"default_chat":     defChat,
		"default_embed":    defEmbed,
	})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
