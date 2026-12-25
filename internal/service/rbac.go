package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"rag-service/internal/domain"
)

const scopeTokenPrefix = "rscope_"

type signedScopeClaims struct {
	Namespace       string   `json:"ns"`
	Roles           []string `json:"roles"`
	AllowedPrefixes []string `json:"ap,omitempty"`
	DeniedPrefixes  []string `json:"dp,omitempty"`
	Exp             int64    `json:"exp"`
}

// NormalizeAllowedRoles cleans document allowed_roles, defaulting empty slices to ["*"].
func NormalizeAllowedRoles(roles []string) []string {
	if len(roles) == 0 {
		return []string{"*"}
	}
	seen := make(map[string]struct{}, len(roles))
	var out []string
	for _, r := range roles {
		norm := strings.ToLower(strings.TrimSpace(r))
		if norm == "" {
			continue
		}
		if _, ok := seen[norm]; ok {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	if len(out) == 0 {
		return []string{"*"}
	}
	sort.Strings(out)
	return out
}

// NormalizeCallerRoles cleans caller-supplied role names without injecting "*".
func NormalizeCallerRoles(roles []string) []string {
	if len(roles) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(roles))
	var out []string
	for _, r := range roles {
		norm := strings.ToLower(strings.TrimSpace(r))
		if norm == "" || norm == "*" {
			continue
		}
		if _, ok := seen[norm]; ok {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	sort.Strings(out)
	return out
}

// NamespaceAllowed verifies that a namespace-locked scope token cannot read documents across namespaces.
func NamespaceAllowed(scope domain.AccessScope, docNamespace string) bool {
	if scope.BypassRBAC || strings.TrimSpace(scope.LockedNamespace) == "" {
		return true
	}
	ns := strings.TrimSpace(docNamespace)
	if ns == "" {
		ns = "default"
	}
	return ns == strings.TrimSpace(scope.LockedNamespace)
}

// CanAccessDocument verifies whether `scope` may read a document given its allowed_roles and category_path/cross_paths.
func CanAccessDocument(scope domain.AccessScope, categoryPath string, crossPaths, docAllowedRoles []string) bool {
	if scope.BypassRBAC {
		return true
	}
	roles := docAllowedRoles
	if len(roles) == 0 {
		roles = []string{"*"}
	}

	roleOK := false
	for _, dr := range roles {
		if dr == "*" {
			roleOK = true
			break
		}
		for _, cr := range scope.CallerRoles {
			if strings.EqualFold(dr, cr) {
				roleOK = true
				break
			}
		}
		if roleOK {
			break
		}
	}
	if !roleOK {
		return false
	}

	if pathAllowedByPrefixes(categoryPath, scope.AllowedPrefixes, scope.DeniedPrefixes) {
		return true
	}
	for _, xp := range crossPaths {
		if pathAllowedByPrefixes(xp, scope.AllowedPrefixes, scope.DeniedPrefixes) {
			return true
		}
	}
	return false
}

func pathAllowedByPrefixes(catPath string, allowed, denied []string) bool {
	c := strings.Trim(strings.ToLower(strings.TrimSpace(catPath)), "/")
	if c == "" {
		c = "general"
	}
	for _, dp := range denied {
		d := strings.Trim(strings.ToLower(strings.TrimSpace(dp)), "/")
		if d != "" && (c == d || strings.HasPrefix(c, d+"/")) {
			return false
		}
	}
	if len(allowed) == 0 {
		return true
	}
	for _, ap := range allowed {
		a := strings.Trim(strings.ToLower(strings.TrimSpace(ap)), "/")
		if a == "*" || a == "" || c == a || strings.HasPrefix(c, a+"/") {
			return true
		}
	}
	return false
}

// ScopeCacheKey creates a deterministic hash of the effective AccessScope so cached answers never leak across roles.
func ScopeCacheKey(scope domain.AccessScope) string {
	if scope.BypassRBAC {
		return "admin_bypass"
	}
	allowWeb := "default"
	if scope.AllowWebSearch != nil {
		if *scope.AllowWebSearch {
			allowWeb = "web1"
		} else {
			allowWeb = "web0"
		}
	}
	raw := strings.Join(scope.CallerRoles, ",") + "|" +
		strings.Join(scope.AllowedPrefixes, ",") + "|" +
		strings.Join(scope.DeniedPrefixes, ",") + "|" +
		allowWeb + "|" + strconv.Itoa(scope.MaxContextTokens)
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:8])
}

// ResolveEffectiveScope merges caller roles with stored RolePolicy rules for the namespace.
func (s *RAGService) ResolveEffectiveScope(ctx context.Context, namespace string, reqRoles []string, base *domain.AccessScope) (domain.AccessScope, error) {
	var scope domain.AccessScope
	if base != nil {
		scope = *base
	}
	if len(scope.CallerRoles) == 0 && len(reqRoles) > 0 {
		scope.CallerRoles = NormalizeCallerRoles(reqRoles)
	} else {
		scope.CallerRoles = NormalizeCallerRoles(scope.CallerRoles)
	}
	if scope.BypassRBAC || len(scope.CallerRoles) == 0 {
		return scope, nil
	}

	policies, err := s.repo.ListRolePolicies(ctx, namespace)
	if err != nil || len(policies) == 0 {
		return scope, nil
	}
	byRole := make(map[string]domain.RolePolicy, len(policies))
	for _, p := range policies {
		byRole[strings.ToLower(p.Role)] = p
	}

	var matched []domain.RolePolicy
	for _, cr := range scope.CallerRoles {
		if p, ok := byRole[cr]; ok {
			matched = append(matched, p)
		}
	}
	if len(matched) == 0 {
		return scope, nil
	}

	// Union allowed prefixes, apply denies when all matched roles deny or explicitly denied,
	// and allow web search if any matched role permits it.
	allowWeb := false
	for _, p := range matched {
		scope.AllowedPrefixes = append(scope.AllowedPrefixes, p.AllowedPrefixes...)
		scope.DeniedPrefixes = append(scope.DeniedPrefixes, p.DeniedPrefixes...)
		if p.AllowWebSearch {
			allowWeb = true
		}
		if p.MaxContextTokens > 0 && (scope.MaxContextTokens == 0 || p.MaxContextTokens < scope.MaxContextTokens) {
			scope.MaxContextTokens = p.MaxContextTokens
		}
	}
	scope.AllowWebSearch = &allowWeb
	return scope, nil
}

// IssueScopeToken signs an HMAC-SHA256 rscope_ token so untrusted browser clients cannot spoof caller_roles.
func IssueScopeToken(req domain.ScopeTokenRequest, secret string) (*domain.ScopeTokenResponse, error) {
	if strings.TrimSpace(secret) == "" {
		return nil, fmt.Errorf("%w: signing secret not configured", domain.ErrInvalidInput)
	}
	ns := strings.TrimSpace(req.Namespace)
	if ns == "" {
		ns = "default"
	}
	roles := NormalizeCallerRoles(req.Roles)
	if len(roles) == 0 {
		return nil, fmt.Errorf("%w: at least one role is required", domain.ErrInvalidInput)
	}
	ttl := req.TTLSeconds
	if ttl <= 0 {
		ttl = 3600
	}
	if ttl > 86400 {
		ttl = 86400
	}
	exp := time.Now().UTC().Add(time.Duration(ttl) * time.Second)
	claims := signedScopeClaims{
		Namespace:       ns,
		Roles:           roles,
		AllowedPrefixes: req.AllowedPrefixes,
		DeniedPrefixes:  req.DeniedPrefixes,
		Exp:             exp.Unix(),
	}
	raw, _ := json.Marshal(claims)
	payloadB64 := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(payloadB64))
	sigB64 := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return &domain.ScopeTokenResponse{
		Token:     scopeTokenPrefix + payloadB64 + "." + sigB64,
		Namespace: ns,
		Roles:     roles,
		ExpiresAt: exp,
	}, nil
}

// VerifyScopeToken validates an rscope_ token and returns the locked AccessScope and namespace.
func VerifyScopeToken(token, secret string) (*domain.AccessScope, string, error) {
	if !strings.HasPrefix(token, scopeTokenPrefix) || strings.TrimSpace(secret) == "" {
		return nil, "", domain.ErrUnauthorized
	}
	trimmed := strings.TrimPrefix(token, scopeTokenPrefix)
	dot := strings.IndexByte(trimmed, '.')
	if dot <= 0 || dot >= len(trimmed)-1 {
		return nil, "", domain.ErrUnauthorized
	}
	payloadB64 := trimmed[:dot]
	sigB64 := trimmed[dot+1:]

	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(payloadB64))
	expected := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(sigB64), []byte(expected)) {
		return nil, "", domain.ErrUnauthorized
	}

	raw, err := base64.RawURLEncoding.DecodeString(payloadB64)
	if err != nil {
		return nil, "", domain.ErrUnauthorized
	}
	var claims signedScopeClaims
	if err := json.Unmarshal(raw, &claims); err != nil {
		return nil, "", domain.ErrUnauthorized
	}
	if time.Now().UTC().Unix() > claims.Exp {
		return nil, "", fmt.Errorf("%w: scope token expired", domain.ErrUnauthorized)
	}
	return &domain.AccessScope{
		CallerRoles:     NormalizeCallerRoles(claims.Roles),
		AllowedPrefixes: claims.AllowedPrefixes,
		DeniedPrefixes:  claims.DeniedPrefixes,
		LockedNamespace: claims.Namespace,
		BypassRBAC:      false,
	}, claims.Namespace, nil
}
