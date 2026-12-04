// SPDX-License-Identifier: AGPL-3.0-or-later

package httpapi

import (
	"fmt"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/sidelkins/healthbase/internal/auth"
)

const securityScheme = "bearer"

// protect makes op require scope s and documents the 401 and 403 responses
// the auth middleware can return.
func protect(s auth.Scope, op huma.Operation) huma.Operation {
	op.Security = []map[string][]string{{securityScheme: {string(s)}}}
	op.Errors = append([]int{http.StatusUnauthorized, http.StatusForbidden}, op.Errors...)
	return op
}

// requiredScopes returns the scopes an operation declares in its Security
// requirement. Operations without one are public.
func requiredScopes(op *huma.Operation) ([]auth.Scope, bool) {
	if op == nil {
		return nil, false
	}
	for _, req := range op.Security {
		if scopes, ok := req[securityScheme]; ok {
			out := make([]auth.Scope, len(scopes))
			for i, s := range scopes {
				out[i] = auth.Scope(s)
			}
			return out, true
		}
	}
	return nil, false
}

// authMiddleware enforces each operation's declared scopes: 401 for a missing
// or unknown token, 403 for a valid token without the scope. On success the
// principal is stored in the request context for audit logging.
func authMiddleware(api huma.API, tokens *auth.TokenSet) func(huma.Context, func(huma.Context)) {
	return func(ctx huma.Context, next func(huma.Context)) {
		required, secured := requiredScopes(ctx.Operation())
		if !secured {
			next(ctx)
			return
		}

		token, ok := auth.BearerToken(ctx.Header("Authorization"))
		if !ok {
			ctx.SetHeader("WWW-Authenticate", `Bearer realm="healthbase"`)
			_ = huma.WriteErr(api, ctx, http.StatusUnauthorized, "missing bearer token")
			return
		}
		p, ok := tokens.Authenticate(token)
		if !ok {
			ctx.SetHeader("WWW-Authenticate", `Bearer realm="healthbase", error="invalid_token"`)
			_ = huma.WriteErr(api, ctx, http.StatusUnauthorized, "invalid bearer token")
			return
		}
		for _, s := range required {
			if !p.Has(s) {
				_ = huma.WriteErr(api, ctx, http.StatusForbidden, fmt.Sprintf("token %q lacks the %q scope", p.Name, s))
				return
			}
		}
		next(huma.WithContext(ctx, auth.WithPrincipal(ctx.Context(), p)))
	}
}
