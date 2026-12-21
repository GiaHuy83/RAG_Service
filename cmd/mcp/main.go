package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"

	"rag-service/internal/adapter/mcp"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	srv := mcp.NewServer(mcp.Config{
		BaseURL:   os.Getenv("RAG_SERVICE_URL"),
		APIKey:    os.Getenv("RAG_API_KEY"),
		GuidePath: os.Getenv("RAG_GUIDE_PATH"),
	}, nil)

	log.SetOutput(os.Stderr)
	if err := srv.ServeStdio(ctx, os.Stdin, os.Stdout); err != nil && err != context.Canceled {
		log.Fatalf("mcp stdio server error: %v", err)
	}
}
