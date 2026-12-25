package ai

import (
	"fmt"
	"sort"
	"strings"
	"sync"

	"rag-service/internal/domain"
)

// Registry manages configured AI providers (Gemini, OpenAI, Claude, OpenAI-Compatible)
// with independent Default Chat and Default Embedding provider selection.
type Registry struct {
	mu           sync.RWMutex
	providers    map[string]domain.AIProvider
	defaultChat  string
	defaultEmbed string
}

func NewRegistry() *Registry {
	return &Registry{
		providers: make(map[string]domain.AIProvider),
	}
}

func (r *Registry) Register(p domain.AIProvider, setDefaultChat, setDefaultEmbed bool) {
	if p == nil {
		return
	}
	name := strings.ToLower(strings.TrimSpace(p.Name()))
	r.mu.Lock()
	defer r.mu.Unlock()
	r.providers[name] = p
	if setDefaultChat || r.defaultChat == "" {
		r.defaultChat = name
	}
	if p.SupportsEmbed() && (setDefaultEmbed || r.defaultEmbed == "") {
		r.defaultEmbed = name
	}
}

func (r *Registry) Unregister(name string) {
	key := strings.ToLower(strings.TrimSpace(name))
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.providers, key)
	if r.defaultChat == key {
		r.defaultChat = ""
		for k := range r.providers {
			r.defaultChat = k
			break
		}
	}
	if r.defaultEmbed == key {
		r.defaultEmbed = ""
		for k, p := range r.providers {
			if p.SupportsEmbed() {
				r.defaultEmbed = k
				break
			}
		}
	}
}

func (r *Registry) GetChat(name string) (domain.AIProvider, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" {
		key = r.defaultChat
	}
	if p, ok := r.providers[key]; ok {
		return p, nil
	}
	return nil, fmt.Errorf("%w: %q (configure an AI key in /console)", domain.ErrProviderNotFound, name)
}

func (r *Registry) GetEmbed(name string) (domain.AIProvider, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" {
		key = r.defaultEmbed
	}
	if p, ok := r.providers[key]; ok && p.SupportsEmbed() {
		return p, nil
	}
	// Fall back to any enabled embedding-capable provider
	for _, p := range r.providers {
		if p.SupportsEmbed() {
			return p, nil
		}
	}
	return nil, domain.ErrEmbeddingNotReady
}

func (r *Registry) List() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.providers))
	for k := range r.providers {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (r *Registry) Defaults() (chat string, embed string) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.defaultChat, r.defaultEmbed
}

// GetOCR resolves an OCR-capable multimodal provider.
// When name is empty, it prefers gemini (native PDF+image support), then defaultChat, then any OCR-capable provider.
func (r *Registry) GetOCR(name string) (domain.AIProvider, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	key := strings.ToLower(strings.TrimSpace(name))
	if key != "" {
		if p, ok := r.providers[key]; ok && p.SupportsOCR() {
			return p, nil
		}
		return nil, fmt.Errorf("%w: %q is not configured for Vision OCR", domain.ErrProviderNotFound, name)
	}
	if p, ok := r.providers["gemini"]; ok && p.SupportsOCR() {
		return p, nil
	}
	if p, ok := r.providers[r.defaultChat]; ok && p.SupportsOCR() {
		return p, nil
	}
	for _, p := range r.providers {
		if p.SupportsOCR() {
			return p, nil
		}
	}
	return nil, fmt.Errorf("%w: no AI provider configured for Vision OCR (configure Gemini, OpenAI, or Claude key in /console)", domain.ErrProviderNotFound)
}
