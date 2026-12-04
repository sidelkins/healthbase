// SPDX-License-Identifier: AGPL-3.0-or-later

package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5/middleware"

	"github.com/sidelkins/healthbase/internal/service"
)

// IngestLogger stores raw ingest requests.
type IngestLogger interface {
	LogIngest(ctx context.Context, rec service.IngestRecord) error
}

// ingestPathPrefixes are the endpoints whose raw requests are logged.
var ingestPathPrefixes = []string{"/v1/ingest/", "/v1/import/", "/v1/nutrition/quick"}

const (
	maxLoggedPayload  = 1 << 20
	maxLoggedResponse = 2 << 10
)

// ingestLog stores the raw body of every authenticated ingest request with
// the response status and body, including requests that fail validation, so
// unfamiliar webhook formats can be inspected later. It runs outside the API
// layer because the API rejects malformed bodies before any handler sees them.
func ingestLog(store IngestLogger, logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || !isIngestPath(r.URL.Path) || r.Body == nil {
				next.ServeHTTP(w, r)
				return
			}
			payload, err := io.ReadAll(io.LimitReader(r.Body, maxLoggedPayload+1))
			if err != nil {
				logger.WarnContext(r.Context(), "read ingest body", slog.Any("error", err))
			}
			r.Body = readCloser{io.MultiReader(bytes.NewReader(payload), r.Body), r.Body}

			ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
			resp := &capBuffer{max: maxLoggedResponse}
			ww.Tee(resp)
			next.ServeHTTP(ww, r)

			status := ww.Status()
			if status == http.StatusUnauthorized || status == http.StatusForbidden {
				return // never let unauthenticated callers write to the database
			}
			result := fmt.Sprintf("%d %s", status, strings.TrimSpace(resp.buf.String()))
			if len(payload) > maxLoggedPayload {
				payload = payload[:maxLoggedPayload]
				result = "payload truncated; " + result
			}
			rec := service.IngestRecord{
				Source:      sniffSource(r.URL.Path, payload),
				Endpoint:    r.URL.Path,
				ContentType: r.Header.Get("Content-Type"),
				Payload:     payload,
				Result:      result,
			}
			if err := store.LogIngest(context.WithoutCancel(r.Context()), rec); err != nil {
				logger.ErrorContext(r.Context(), "store ingest log", slog.Any("error", err))
			}
		})
	}
}

func isIngestPath(path string) bool {
	for _, p := range ingestPathPrefixes {
		if strings.HasPrefix(path, p) {
			return true
		}
	}
	return false
}

// sniffSource guesses the data source: the "source" member of a JSON object
// body, else the importer name for /v1/import/<name>, else "unknown".
func sniffSource(path string, payload []byte) string {
	var body struct {
		Source string `json:"source"`
	}
	if json.Unmarshal(payload, &body) == nil && body.Source != "" {
		return strings.ToLower(strings.TrimSpace(body.Source))
	}
	if name, ok := strings.CutPrefix(path, "/v1/import/"); ok && name != "" {
		return name
	}
	return "unknown"
}

type readCloser struct {
	io.Reader
	io.Closer
}

// capBuffer keeps the first max bytes written to it and discards the rest
// without error, so it never disturbs the response it is copying.
type capBuffer struct {
	buf bytes.Buffer
	max int
}

func (c *capBuffer) Write(p []byte) (int, error) {
	if room := c.max - c.buf.Len(); room > 0 {
		c.buf.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}
