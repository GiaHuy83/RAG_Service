package postgres

import (
	"strings"
	"testing"
)

func TestSecretboxEncryptsWithAPIKeysFallback(t *testing.T) {
	t.Setenv("CONFIG_ENCRYPTION_KEY", "")
	t.Setenv("ENCRYPTION_KEY", "")
	t.Setenv("API_KEY", "")
	t.Setenv("API_KEYS", "rag-master-key-1,rag-secondary-key")

	plain := map[string]string{
		"api_key":    "AIzaSySuperSecretKey1234567890",
		"chat_model": "gemini-2.5-flash",
	}
	encBytes, err := encryptConfigJSON(plain)
	if err != nil {
		t.Fatalf("encryptConfigJSON failed: %v", err)
	}
	encStr := string(encBytes)
	if !strings.Contains(encStr, "__enc_v1") {
		t.Fatalf("expected encrypted envelope __enc_v1, got: %s", encStr)
	}
	if strings.Contains(encStr, "AIzaSySuperSecretKey") {
		t.Fatalf("plaintext API key leaked into encrypted payload: %s", encStr)
	}

	dec := decryptConfigJSON(encBytes)
	if dec["api_key"] != plain["api_key"] || dec["chat_model"] != plain["chat_model"] {
		t.Fatalf("decrypted config mismatch: got %+v, want %+v", dec, plain)
	}
}
