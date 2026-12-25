package main

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	_ "github.com/lib/pq"

	"rag-service/internal/adapter/ai"
	"rag-service/internal/adapter/ai/claude"
	"rag-service/internal/adapter/ai/gemini"
	"rag-service/internal/adapter/ai/openai"
	"rag-service/internal/adapter/classifier/laya"
	"rag-service/internal/adapter/console"
	"rag-service/internal/adapter/filesvc"
	httpserver "rag-service/internal/adapter/http"
	"rag-service/internal/adapter/mcp"
	"rag-service/internal/adapter/storage/memory"
	"rag-service/internal/adapter/storage/postgres"
	"rag-service/internal/adapter/websearch"
	"rag-service/internal/config"
	"rag-service/internal/domain"
	"rag-service/internal/service"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		slog.Error("configuration error", "err", err)
		os.Exit(1)
	}

	logger := newLogger(cfg.LogLevel, cfg.LogFormat)
	slog.SetDefault(logger)

	// 1. Storage (Shared Supabase PostgreSQL + pgvector in isolated `rag` schema)
	var repo domain.RAGRepository
	var db *sql.DB

	if cfg.DatabaseURL != "" {
		db, err = sql.Open("postgres", cfg.DatabaseURL)
		if err != nil {
			logger.Error("failed to open postgres", "err", err)
			os.Exit(1)
		}
		db.SetMaxOpenConns(cfg.DBMaxOpen)
		db.SetMaxIdleConns(cfg.DBMaxIdle)
		db.SetConnMaxLifetime(30 * time.Minute)
		defer db.Close()

		pgStore, err := postgres.New(db, cfg.DBSchema)
		if err != nil {
			logger.Error("failed to init postgres store", "err", err)
			os.Exit(1)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		if err := pgStore.Ping(ctx); err != nil {
			cancel()
			logger.Error("failed to ping postgres", "err", err)
			os.Exit(1)
		}
		if cfg.DBAutoMigrate {
			if err := pgStore.Migrate(ctx); err != nil {
				cancel()
				logger.Error("failed to migrate rag schema", "schema", cfg.DBSchema, "err", err)
				os.Exit(1)
			}
			logger.Info("database schema ready", "schema", cfg.DBSchema)
		}
		cancel()
		repo = pgStore
	} else {
		logger.Warn("DATABASE_URL not set; using in-memory vector store")
		repo = memory.New()
	}

	// 2. Register Env-Configured AI Providers
	registry := ai.NewRegistry()
	httpClient := &http.Client{Timeout: 120 * time.Second}

	if cfg.Gemini.Enabled {
		registry.Register(gemini.New(gemini.Config{
			BaseURL:    cfg.Gemini.BaseURL,
			APIKey:     cfg.Gemini.APIKey,
			ChatModel:  cfg.Gemini.ChatModel,
			EmbedModel: cfg.Gemini.EmbedModel,
		}, httpClient), true, true)
	}
	if cfg.OpenAI.Enabled {
		registry.Register(openai.New(openai.Config{
			ProviderName: "openai",
			BaseURL:      cfg.OpenAI.BaseURL,
			APIKey:       cfg.OpenAI.APIKey,
			ChatModel:    cfg.OpenAI.ChatModel,
			EmbedModel:   cfg.OpenAI.EmbedModel,
		}, httpClient), false, false)
	}
	if cfg.Claude.Enabled {
		registry.Register(claude.New(claude.Config{
			BaseURL:   cfg.Claude.BaseURL,
			APIKey:    cfg.Claude.APIKey,
			ChatModel: cfg.Claude.ChatModel,
		}, httpClient), false, false)
	}
	if cfg.OpenAICompat.Enabled {
		registry.Register(openai.New(openai.Config{
			ProviderName: "openai_compat",
			BaseURL:      cfg.OpenAICompat.BaseURL,
			APIKey:       cfg.OpenAICompat.APIKey,
			ChatModel:    cfg.OpenAICompat.ChatModel,
			EmbedModel:   cfg.OpenAICompat.EmbedModel,
		}, httpClient), false, false)
	}

	// 3. Core Service + Web Search + Optional Laya Classifier + Hot-Reload DB AI Keys
	wsMgr := websearch.NewManager(nil)
	if cfg.TavilyAPIKey != "" {
		wsMgr.Configure(cfg.WebSearchProvider, cfg.TavilyAPIKey)
	} else if cfg.BraveSearchAPIKey != "" {
		wsMgr.Configure("brave", cfg.BraveSearchAPIKey)
	} else {
		wsMgr.Configure(cfg.WebSearchProvider, "")
	}

	ragSvc := service.NewRAGService(repo, registry, cfg.DefaultChunkSize, cfg.DefaultChunkOverlap, cfg.DefaultTopK, logger).
		WithWebSearch(wsMgr).
		WithDefaults(cfg.DefaultRouterModel, cfg.DefaultMaxCtxTokens)

	if strings.EqualFold(strings.TrimSpace(cfg.ClassifierProvider), "laya") && strings.TrimSpace(cfg.LayaBaseURL) != "" {
		ragSvc.WithClassifier(laya.New(cfg.LayaBaseURL, cfg.LayaAPIKey, nil))
	}
	if fc := filesvc.New(cfg.APIGatewayBaseURL, cfg.FileServicePathPrefix, cfg.FileServiceAPIKey, nil); fc.Enabled() {
		ragSvc.WithFileClient(fc)
		logger.Info("file-service integration enabled via API Gateway", "gateway", cfg.APIGatewayBaseURL)
	}

	loadCtx, loadCancel := context.WithTimeout(context.Background(), 10*time.Second)
	if err := ragSvc.LoadProvidersFromDB(loadCtx); err != nil {
		logger.Warn("failed to load AI provider configs from DB", "err", err)
	}
	loadCancel()

	// 4. Mount REST API + Embedded Console (/console) + Streamable HTTP MCP (/mcp)
	apiServer := httpserver.New(ragSvc, cfg.APIKeys, logger)
	if cfg.ScopeSigningSecret != "" {
		apiServer.SetScopeSecret(cfg.ScopeSigningSecret)
	}
	apiServer.MountConsole(console.NewHandler(ragSvc, cfg.APIKeys, cfg.AppURL, cfg.DBSchema))
	apiServer.MountMCP(mcp.NewServer(mcp.Config{
		BaseURL:      cfg.AppURL,
		APIKey:       cfg.APIKeys[0],
		APIKeys:      cfg.APIKeys,
		GuidePath:    "AI_GUIDE.md",
		MCPGuidePath: "MCP_GUIDE.md",
		SchemaPath:   "migrations/001_init_rag_schema.sql",
	}, mcp.NewInProcessClient(apiServer)))

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           apiServer,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       150 * time.Second,
		WriteTimeout:      150 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	go func() {
		defChat, defEmbed := registry.Defaults()
		logger.Info("rag service listening",
			"addr", srv.Addr,
			"schema", cfg.DBSchema,
			"providers", registry.List(),
			"default_chat", defChat,
			"default_embed", defEmbed,
		)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("HTTP server error", "err", err)
			os.Exit(1)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
}

func newLogger(level, format string) *slog.Logger {
	var lvl slog.Level
	switch strings.ToLower(level) {
	case "debug":
		lvl = slog.LevelDebug
	case "warn":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	opts := &slog.HandlerOptions{Level: lvl}
	if strings.EqualFold(format, "text") {
		return slog.New(slog.NewTextHandler(os.Stdout, opts))
	}
	return slog.New(slog.NewJSONHandler(os.Stdout, opts))
}
