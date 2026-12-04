// SPDX-License-Identifier: AGPL-3.0-or-later

// Package auth implements static bearer-token authentication with scopes and
// admin password hashing. It is shared by the REST API, the MCP server and the
// web UI.
package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Scope is a permission granted to an API token.
type Scope string

// Scopes.
const (
	ScopeIngest Scope = "ingest" // write data
	ScopeRead   Scope = "read"   // query data, MCP read tools
	ScopeAdmin  Scope = "admin"  // goals, mappings, settings
)

// AllScopes lists every valid scope.
var AllScopes = []Scope{ScopeIngest, ScopeRead, ScopeAdmin}

// MinTokenLength is the shortest accepted token secret.
const MinTokenLength = 32

var tokenNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)

// Principal is the authenticated caller of a request.
type Principal struct {
	Name   string
	Scopes []Scope
}

// Has reports whether p was granted scope s.
func (p Principal) Has(s Scope) bool { return slices.Contains(p.Scopes, s) }

type tokenEntry struct {
	principal Principal
	hash      [sha256.Size]byte
}

// TokenSet holds the configured tokens. Only SHA-256 digests of the secrets
// are kept in memory.
type TokenSet struct {
	entries []tokenEntry
}

// ParseTokens parses `name:scope1,scope2:token;...`. Whitespace and newlines
// around entries are ignored, and an empty string yields an empty set.
func ParseTokens(spec string) (*TokenSet, error) {
	ts := &TokenSet{}
	var errs []error
	seenNames := map[string]bool{}
	seenHashes := map[[sha256.Size]byte]bool{}

	for i, raw := range strings.Split(spec, ";") {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		parts := strings.SplitN(raw, ":", 3)
		if len(parts) != 3 {
			errs = append(errs, fmt.Errorf("entry %d: want name:scopes:token", i+1))
			continue
		}
		name, scopeList, secret := strings.TrimSpace(parts[0]), parts[1], strings.TrimSpace(parts[2])

		// Errors name the entry, never the secret.
		label := fmt.Sprintf("entry %d", i+1)
		if tokenNameRe.MatchString(name) {
			label = fmt.Sprintf("token %q", name)
		} else {
			errs = append(errs, fmt.Errorf("%s: name must match %s", label, tokenNameRe))
		}
		if seenNames[name] {
			errs = append(errs, fmt.Errorf("%s: duplicate name", label))
		}
		seenNames[name] = true

		scopes, err := parseScopes(scopeList)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", label, err))
		}

		if len(secret) < MinTokenLength {
			errs = append(errs, fmt.Errorf("%s: secret must be at least %d characters (try `openssl rand -hex 32`)", label, MinTokenLength))
		}
		h := sha256.Sum256([]byte(secret))
		if seenHashes[h] {
			errs = append(errs, fmt.Errorf("%s: secret is reused by another token", label))
		}
		seenHashes[h] = true

		ts.entries = append(ts.entries, tokenEntry{principal: Principal{Name: name, Scopes: scopes}, hash: h})
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return ts, nil
}

func parseScopes(list string) ([]Scope, error) {
	var scopes []Scope
	for _, s := range strings.Split(list, ",") {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		sc := Scope(s)
		if !slices.Contains(AllScopes, sc) {
			return nil, fmt.Errorf("unknown scope %q (want ingest, read or admin)", s)
		}
		if !slices.Contains(scopes, sc) {
			scopes = append(scopes, sc)
		}
	}
	if len(scopes) == 0 {
		return nil, errors.New("at least one scope is required")
	}
	return scopes, nil
}

// Len returns the number of configured tokens.
func (ts *TokenSet) Len() int { return len(ts.entries) }

// Principals lists the configured token names and scopes, without secrets.
func (ts *TokenSet) Principals() []Principal {
	out := make([]Principal, len(ts.entries))
	for i, e := range ts.entries {
		out[i] = Principal{Name: e.principal.Name, Scopes: slices.Clone(e.principal.Scopes)}
	}
	return out
}

// Authenticate returns the principal whose secret equals token. Secrets are
// compared as SHA-256 digests in constant time, and every entry is checked so
// timing does not depend on which entry matched.
func (ts *TokenSet) Authenticate(token string) (Principal, bool) {
	if token == "" {
		return Principal{}, false
	}
	h := sha256.Sum256([]byte(token))
	match := -1
	for i := range ts.entries {
		if subtle.ConstantTimeCompare(h[:], ts.entries[i].hash[:]) == 1 {
			match = i
		}
	}
	if match < 0 {
		return Principal{}, false
	}
	return ts.entries[match].principal, true
}

// BearerToken extracts the token from an Authorization header value.
func BearerToken(header string) (string, bool) {
	scheme, token, ok := strings.Cut(strings.TrimSpace(header), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	token = strings.TrimSpace(token)
	return token, token != ""
}

type principalKey struct{}

// WithPrincipal returns a context carrying p.
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

// PrincipalFrom returns the principal stored in ctx, if any.
func PrincipalFrom(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(Principal)
	return p, ok
}
