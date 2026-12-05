// SPDX-License-Identifier: AGPL-3.0-or-later

// Package mcpserver exposes the service layer as MCP tools over Streamable
// HTTP. Tools are thin: they translate arguments, call the same service
// functions as the REST handlers, and return the same result types.
package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"

	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/sidelkins/healthbase/internal/auth"
	"github.com/sidelkins/healthbase/internal/domain"
	"github.com/sidelkins/healthbase/internal/service"
)

// Deps are the server's dependencies.
type Deps struct {
	Service *service.Service
	Tokens  *auth.TokenSet
	Logger  *slog.Logger
	Version string
}

const instructions = `Healthbase holds the user's steps, nutrition and lifting data and their goals, and does all the math.
Use get_status_today for today's progress (steps, calories, protein: current, goal, remaining, pace needed) and
get_lifting_week_delta for this week's lifting volume per muscle group against last week. Report the computed numbers
rather than recomputing them. Dates are local days (YYYY-MM-DD) in the user's time zone, which responses include.
Energy is in kcal, macros in grams, weights and lifting volume in lb.`

// Handler returns the /mcp endpoint: Streamable HTTP behind bearer-token
// auth. It is stateless, so each request stands alone and needs no session.
func Handler(d Deps) http.Handler {
	servers := &serverCache{deps: d, byScopes: map[string]*mcp.Server{}}
	h := mcp.NewStreamableHTTPHandler(servers.get, &mcp.StreamableHTTPOptions{
		Stateless:    true,
		JSONResponse: true,
		Logger:       d.Logger,
		// The SDK's DNS-rebinding guard rejects a non-localhost Host header on a
		// loopback connection, which is what a reverse proxy on the same host
		// sends. Rebinding gains nothing here: every request needs a token.
		DisableLocalhostProtection: true,
	})
	verify := func(_ context.Context, token string, _ *http.Request) (*mcpauth.TokenInfo, error) {
		p, ok := d.Tokens.Authenticate(token)
		if !ok {
			return nil, mcpauth.ErrInvalidToken
		}
		scopes := make([]string, len(p.Scopes))
		for i, s := range p.Scopes {
			scopes[i] = string(s)
		}
		return &mcpauth.TokenInfo{Scopes: scopes, UserID: p.Name}, nil
	}
	return mcpauth.RequireBearerToken(verify, &mcpauth.RequireBearerTokenOptions{AllowMissingExpiration: true})(h)
}

// serverCache holds one MCP server per combination of scopes, each listing
// only the tools those scopes may call.
type serverCache struct {
	deps     Deps
	mu       sync.Mutex
	byScopes map[string]*mcp.Server
}

func (c *serverCache) get(r *http.Request) *mcp.Server {
	ti := mcpauth.TokenInfoFromContext(r.Context())
	if ti == nil {
		return nil
	}
	scopes := slices.Sorted(slices.Values(ti.Scopes))
	key := strings.Join(scopes, ",")
	c.mu.Lock()
	defer c.mu.Unlock()
	if s, ok := c.byScopes[key]; ok {
		return s
	}
	granted := map[auth.Scope]bool{}
	for _, s := range scopes {
		granted[auth.Scope(s)] = true
	}
	s := newServer(c.deps, granted)
	c.byScopes[key] = s
	return s
}

func newServer(d Deps, granted map[auth.Scope]bool) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "healthbase", Title: "Healthbase", Version: d.Version},
		&mcp.ServerOptions{Instructions: instructions, Logger: d.Logger})
	t := tools{svc: d.Service, logger: d.Logger, granted: granted}
	t.register(s)
	return s
}

// principal returns the token behind a tool call, checking it has scope.
func principal(req *mcp.CallToolRequest, scope auth.Scope) (service.Actor, error) {
	if req == nil || req.Extra == nil || req.Extra.TokenInfo == nil {
		return "", errors.New("not authenticated")
	}
	ti := req.Extra.TokenInfo
	if !slices.Contains(ti.Scopes, string(scope)) {
		return "", fmt.Errorf("this token lacks the %s scope this tool needs", scope)
	}
	return service.MCPActor(ti.UserID), nil
}

// toolError turns a service error into a message the model can act on.
// Validation and not-found errors say what to fix; anything else is logged
// and reported without detail.
func toolError(ctx context.Context, logger *slog.Logger, tool string, err error) error {
	var ve *domain.ValidationError
	switch {
	case errors.As(err, &ve):
		parts := make([]string, len(ve.Fields))
		for i, f := range ve.Fields {
			parts[i] = f.Field + ": " + f.Message
		}
		return fmt.Errorf("invalid arguments (%s)", strings.Join(parts, "; "))
	case errors.Is(err, service.ErrNotFound):
		return err
	default:
		logger.ErrorContext(ctx, "mcp tool failed", slog.String("tool", tool), slog.Any("error", err))
		return errors.New("internal error; the Healthbase logs have the details")
	}
}
