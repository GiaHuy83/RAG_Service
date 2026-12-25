package config

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
)

var validSchemaRe = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

type Config struct {
	Port      string
	AppURL    string
	LogLevel  string
	LogFormat string

	APIKeys []string

	DatabaseURL   string
	DBSchema      string
	DBMaxOpen     int
	DBMaxIdle     int
	DBAutoMigrate bool

	DefaultChunkSize       int
	DefaultChunkOverlap    int
	DefaultTopK            int
	DefaultRouterModel     string
	DefaultMaxCtxTokens    int
	ScopeSigningSecret     string
	WebSearchProvider      string
	TavilyAPIKey           string
	BraveSearchAPIKey      string
	ClassifierProvider     string
	LayaBaseURL            string
	LayaAPIKey             string

	// Core Platform File Service integration (strictly via Single API Gateway)
	APIGatewayBaseURL     string
	FileServicePathPrefix string
	FileServiceAPIKey     string

	Gemini       ProviderEnv
	OpenAI       ProviderEnv
	Claude       ProviderEnv
	OpenAICompat ProviderEnv
}

type ProviderEnv struct {
	Enabled    bool
	BaseURL    string
	APIKey     string
	ChatModel  string
	EmbedModel string
}

func Load() (*Config, error) {
	cfg := &Config{
		Port:                getEnv("PORT", "8083"),
		AppURL:              strings.TrimRight(getEnv("APP_URL", "http://localhost:8083"), "/"),
		LogLevel:            getEnv("LOG_LEVEL", "info"),
		LogFormat:           getEnv("LOG_FORMAT", "json"),
		APIKeys:             splitCSV(os.Getenv("API_KEYS")),
		DatabaseURL:         os.Getenv("DATABASE_URL"),
		DBSchema:            getEnv("DB_SCHEMA", "rag"),
		DBMaxOpen:           getEnvInt("DB_MAX_OPEN_CONNS", 15),
		DBMaxIdle:           getEnvInt("DB_MAX_IDLE_CONNS", 5),
		DBAutoMigrate:       getEnvBool("DB_AUTO_MIGRATE", true),
		DefaultChunkSize:    getEnvInt("DEFAULT_CHUNK_SIZE", 800),
		DefaultChunkOverlap: getEnvInt("DEFAULT_CHUNK_OVERLAP", 150),
		DefaultTopK:         getEnvInt("DEFAULT_TOP_K", 5),
		DefaultRouterModel:  os.Getenv("DEFAULT_ROUTER_MODEL"),
		DefaultMaxCtxTokens: getEnvInt("DEFAULT_MAX_CONTEXT_TOKENS", 2200),
		ScopeSigningSecret:  os.Getenv("SCOPE_SIGNING_SECRET"),
		WebSearchProvider:   getEnv("WEB_SEARCH_PROVIDER", "auto"),
		TavilyAPIKey:        os.Getenv("TAVILY_API_KEY"),
		BraveSearchAPIKey:   os.Getenv("BRAVE_SEARCH_API_KEY"),
		ClassifierProvider:    os.Getenv("CLASSIFIER_PROVIDER"),
		LayaBaseURL:           os.Getenv("LAYA_BASE_URL"),
		LayaAPIKey:            os.Getenv("LAYA_API_KEY"),
		APIGatewayBaseURL:     strings.TrimRight(os.Getenv("API_GATEWAY_BASE_URL"), "/"),
		FileServicePathPrefix: getEnv("FILE_SERVICE_PATH_PREFIX", "/api/files"),
		FileServiceAPIKey:     os.Getenv("FILE_SERVICE_API_KEY"),

		Gemini: ProviderEnv{
			Enabled:    getEnvBool("GEMINI_ENABLED", false),
			BaseURL:    getEnv("GEMINI_BASE_URL", "https://generativelanguage.googleapis.com"),
			APIKey:     os.Getenv("GEMINI_API_KEY"),
			ChatModel:  getEnv("GEMINI_CHAT_MODEL", "gemini-3.5-flash-lite"),
			EmbedModel: getEnv("GEMINI_EMBED_MODEL", "gemini-embedding-001"),
		},
		OpenAI: ProviderEnv{
			Enabled:    getEnvBool("OPENAI_ENABLED", false),
			BaseURL:    getEnv("OPENAI_BASE_URL", "https://api.openai.com/v1"),
			APIKey:     os.Getenv("OPENAI_API_KEY"),
			ChatModel:  getEnv("OPENAI_CHAT_MODEL", "gpt-4o-mini"),
			EmbedModel: getEnv("OPENAI_EMBED_MODEL", "text-embedding-3-small"),
		},
		Claude: ProviderEnv{
			Enabled:   getEnvBool("CLAUDE_ENABLED", false),
			BaseURL:   getEnv("CLAUDE_BASE_URL", "https://api.anthropic.com"),
			APIKey:    os.Getenv("CLAUDE_API_KEY"),
			ChatModel: getEnv("CLAUDE_CHAT_MODEL", "claude-3-5-sonnet-latest"),
		},
		OpenAICompat: ProviderEnv{
			Enabled:    getEnvBool("OPENAI_COMPAT_ENABLED", false),
			BaseURL:    getEnv("OPENAI_COMPAT_BASE_URL", "https://openrouter.ai/api/v1"),
			APIKey:     os.Getenv("OPENAI_COMPAT_API_KEY"),
			ChatModel:  getEnv("OPENAI_COMPAT_CHAT_MODEL", "openai/gpt-4o-mini"),
			EmbedModel: os.Getenv("OPENAI_COMPAT_EMBED_MODEL"),
		},
	}

	if !validSchemaRe.MatchString(cfg.DBSchema) {
		return nil, fmt.Errorf("invalid DB_SCHEMA %q", cfg.DBSchema)
	}
	if len(cfg.APIKeys) == 0 {
		return nil, fmt.Errorf("API_KEYS must be set")
	}
	return cfg, nil
}

func getEnv(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func getEnvInt(k string, def int) int {
	v := strings.TrimSpace(os.Getenv(k))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

func getEnvBool(k string, def bool) bool {
	v := strings.TrimSpace(strings.ToLower(os.Getenv(k)))
	if v == "" {
		return def
	}
	return v == "true" || v == "1" || v == "yes"
}

func splitCSV(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	var out []string
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}
