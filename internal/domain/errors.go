package domain

import "errors"

var (
	ErrInvalidInput      = errors.New("invalid input")
	ErrUnauthorized      = errors.New("unauthorized")
	ErrForbiddenScope    = errors.New("access denied for caller role scope")
	ErrDocumentNotFound  = errors.New("document not found")
	ErrProviderNotFound = errors.New("ai provider not configured or enabled")
	ErrEmbeddingNotReady = errors.New("no embedding provider configured")
	ErrProviderFailure  = errors.New("upstream ai provider error")
)
