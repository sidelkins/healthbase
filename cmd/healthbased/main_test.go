// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sidelkins/healthbase/internal/auth"
)

func TestHealthcheckURL(t *testing.T) {
	tests := []struct{ listen, want string }{
		{":8080", "http://127.0.0.1:8080/healthz"},
		{"0.0.0.0:9000", "http://127.0.0.1:9000/healthz"},
		{"[::]:8080", "http://[::1]:8080/healthz"},
		{"10.0.0.5:8080", "http://10.0.0.5:8080/healthz"},
	}
	for _, tt := range tests {
		got, err := healthcheckURL(tt.listen)
		if err != nil || got != tt.want {
			t.Errorf("healthcheckURL(%q) = %q, %v; want %q", tt.listen, got, err, tt.want)
		}
	}
	if _, err := healthcheckURL("8080"); err == nil {
		t.Error("healthcheckURL(\"8080\") succeeded")
	}
}

func TestHashpwFromPipe(t *testing.T) {
	var out bytes.Buffer
	if err := run(context.Background(), []string{"hashpw"}, nil, strings.NewReader("correct horse\n"), &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	hash := strings.TrimSpace(out.String())
	if ok, err := auth.VerifyPassword(hash, "correct horse"); !ok || err != nil {
		t.Fatalf("hash %q does not verify: %v %v", hash, ok, err)
	}
	if err := run(context.Background(), []string{"hashpw"}, nil, strings.NewReader("short\n"), io.Discard, io.Discard); err == nil {
		t.Fatal("short password accepted")
	}
}

func TestUnknownCommand(t *testing.T) {
	if err := run(context.Background(), []string{"frobnicate"}, nil, nil, io.Discard, io.Discard); err == nil {
		t.Fatal("want error")
	}
}

// TestServeAndHealthcheck starts the real server on a free port, checks it
// with the healthcheck subcommand, then shuts it down via the context.
func TestServeAndHealthcheck(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()

	env := map[string]string{
		"HEALTHBASE_LISTEN":  addr,
		"HEALTHBASE_DB_PATH": filepath.Join(t.TempDir(), "h.db"),
		"HEALTHBASE_TOKENS":  "t:read:0123456789abcdef0123456789abcdef",
		"LOG_LEVEL":          "error",
	}
	getenv := func(k string) string { return env[k] }

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx, nil, getenv, nil, io.Discard, io.Discard) }()

	deadline := time.Now().Add(10 * time.Second)
	for {
		err := run(context.Background(), []string{"healthcheck"}, getenv, nil, io.Discard, io.Discard)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("server never became healthy: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}

	resp, err := http.Get("http://" + addr + "/v1/about")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/v1/about status %d", resp.StatusCode)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve returned %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("serve did not shut down")
	}
}
