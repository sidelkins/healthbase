// SPDX-License-Identifier: AGPL-3.0-or-later

package opengym

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// maxDocumentBytes caps the profile document read from openGym.
const maxDocumentBytes = 64 << 20

// Client reads a profile through openGym's token API (api/openapi.yaml,
// tag "tokens"). The token needs the Workouts category at See.
type Client struct {
	base  string
	token string
	http  *http.Client
}

// NewClient returns a client for the openGym server at baseURL (the address
// the app is opened at; a subpath install keeps its path).
func NewClient(baseURL, token string, hc *http.Client) *Client {
	if hc == nil {
		hc = &http.Client{Timeout: 60 * time.Second}
	}
	// Never follow a redirect: it could replay the token to another host or
	// over plain http.
	c := *hc
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{base: strings.TrimRight(baseURL, "/"), token: token, http: &c}
}

// Rev returns the profile's revision (GET /api/token/data/rev), which moves
// on every change, to skip reading a document that hasn't changed.
func (c *Client) Rev(ctx context.Context) (int64, error) {
	var out struct {
		Rev int64 `json:"rev"`
	}
	if err := c.get(ctx, "/api/token/data/rev", &out); err != nil {
		return 0, err
	}
	return out.Rev, nil
}

// Document is GET /api/token/data: the categories the token may see.
type Document struct {
	State *State `json:"state"` // null before the profile first synced
	Rev   int64  `json:"rev"`
}

// Data returns the profile document.
func (c *Client) Data(ctx context.Context) (Document, error) {
	var out Document
	err := c.get(ctx, "/api/token/data", &out)
	return out, err
}

func (c *Client) get(ctx context.Context, path string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return fmt.Errorf("openGym request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		// The error names the URL, never the token.
		return fmt.Errorf("could not reach openGym: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	switch {
	case res.StatusCode == http.StatusOK:
	case res.StatusCode == http.StatusUnauthorized:
		return errors.New("openGym refused OPENGYM_TOKEN: it was revoked or expired, or the profile signed out everywhere; make a new one in Settings > Integrations > API tokens with Workouts set to See")
	case res.StatusCode == http.StatusTooManyRequests:
		return errors.New("openGym says this token made too many reads this minute; the next sync will retry")
	case res.StatusCode >= 300 && res.StatusCode < 400:
		return fmt.Errorf("openGym redirects %s (%d): set OPENGYM_BASE_URL to the https address openGym is served at", path, res.StatusCode)
	default:
		return fmt.Errorf("openGym answered %s with %d", path, res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxDocumentBytes+1))
	if err != nil {
		return fmt.Errorf("read openGym response: %w", err)
	}
	if len(body) > maxDocumentBytes {
		return fmt.Errorf("openGym's %s response is larger than %d MiB", path, maxDocumentBytes>>20)
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return fmt.Errorf("openGym's %s response is not the expected JSON: %w", path, err)
	}
	return nil
}
