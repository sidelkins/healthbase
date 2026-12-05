// SPDX-License-Identifier: AGPL-3.0-or-later

package config

import (
	"log/slog"
	"strings"
	"testing"
	"time"
)

const (
	validToken = "rakazo:read,ingest:0123456789abcdef0123456789abcdef"
	// argon2id hash of "pw".
	validHash = "$argon2id$v=19$m=65536,t=3,p=4$c2FsdHNhbHRzYWx0c2FsdA$9Lr3Q0h7Ewk0j2K5kQ2tC2x9v9f6m0y7mF0p5JmC8sE"
	validSess = "0123456789abcdef0123456789abcdef"
)

func envMap(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := Load(envMap(nil))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Listen != DefaultListen || cfg.DBPath != DefaultDBPath || cfg.SourceURL != DefaultSourceURL {
		t.Errorf("unexpected defaults: %+v", cfg)
	}
	if cfg.Timezone.String() != DefaultTimezone {
		t.Errorf("Timezone = %v, want %v", cfg.Timezone, DefaultTimezone)
	}
	if cfg.LogLevel != slog.LevelInfo {
		t.Errorf("LogLevel = %v", cfg.LogLevel)
	}
	if cfg.Tokens.Len() != 0 {
		t.Errorf("Tokens.Len() = %d", cfg.Tokens.Len())
	}
	if cfg.OpenGym.Enabled() || cfg.OpenGym.SyncInterval != DefaultOpenGymInterval {
		t.Errorf("OpenGym = %+v", cfg.OpenGym)
	}
}

func TestLoadValues(t *testing.T) {
	cfg, err := Load(envMap(map[string]string{
		"HEALTHBASE_LISTEN":              "127.0.0.1:9000",
		"HEALTHBASE_DB_PATH":             "/tmp/x.db",
		"HEALTHBASE_TOKENS":              validToken,
		"HEALTHBASE_ADMIN_PASSWORD_HASH": validHash,
		"HEALTHBASE_SESSION_SECRET":      validSess,
		"HEALTHBASE_SOURCE_URL":          "https://example.com/src",
		"TZ":                             "Europe/Berlin",
		"LOG_LEVEL":                      "DEBUG",
		"OPENGYM_BASE_URL":               "http://opengym:8000/",
		"OPENGYM_TOKEN":                  "ogt_test",
		"OPENGYM_SYNC_INTERVAL":          "1h",
	}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Listen != "127.0.0.1:9000" || cfg.DBPath != "/tmp/x.db" || cfg.SourceURL != "https://example.com/src" {
		t.Errorf("unexpected: %+v", cfg)
	}
	if cfg.Timezone.String() != "Europe/Berlin" || cfg.LogLevel != slog.LevelDebug {
		t.Errorf("tz=%v level=%v", cfg.Timezone, cfg.LogLevel)
	}
	if cfg.Tokens.Len() != 1 || cfg.AdminPasswordHash != validHash || string(cfg.SessionSecret) != validSess {
		t.Errorf("auth config not loaded: %+v", cfg)
	}
	if !cfg.OpenGym.Enabled() || cfg.OpenGym.BaseURL != "http://opengym:8000" || cfg.OpenGym.SyncInterval != time.Hour {
		t.Errorf("OpenGym = %+v", cfg.OpenGym)
	}
}

func TestOpenGymURL(t *testing.T) {
	for raw, ok := range map[string]bool{
		"https://gym.example.com":     true,
		"https://gym.example.com/gym": true,
		"http://localhost:3000":       true,
		"http://127.0.0.1:3000":       true,
		"http://[::1]:3000":           true,
		"http://opengym-api-1:3000":   true,
		"http://192.168.1.20:3000":    false,
		"http://gym.example.com":      false,
		"ftp://gym.example.com":       false,
		"https://":                    false,
	} {
		if err := checkOpenGymURL(raw); (err == nil) != ok {
			t.Errorf("checkOpenGymURL(%q) = %v", raw, err)
		}
	}
}

func TestLoadErrors(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		wantErr []string
	}{
		{name: "bad tz", env: map[string]string{"TZ": "Mars/Olympus"}, wantErr: []string{"TZ"}},
		{name: "Local tz rejected", env: map[string]string{"TZ": "Local"}, wantErr: []string{"TZ"}},
		{name: "bad level", env: map[string]string{"LOG_LEVEL": "loud"}, wantErr: []string{"LOG_LEVEL"}},
		{name: "bad tokens", env: map[string]string{"HEALTHBASE_TOKENS": "x:read:short"}, wantErr: []string{"HEALTHBASE_TOKENS"}},
		{name: "hash without secret", env: map[string]string{"HEALTHBASE_ADMIN_PASSWORD_HASH": validHash}, wantErr: []string{"HEALTHBASE_SESSION_SECRET: required"}},
		{name: "garbage hash", env: map[string]string{"HEALTHBASE_ADMIN_PASSWORD_HASH": "hunter2", "HEALTHBASE_SESSION_SECRET": validSess}, wantErr: []string{"HEALTHBASE_ADMIN_PASSWORD_HASH"}},
		{name: "short session secret", env: map[string]string{"HEALTHBASE_SESSION_SECRET": "short"}, wantErr: []string{"HEALTHBASE_SESSION_SECRET: must be at least"}},
		{name: "bad interval", env: map[string]string{"OPENGYM_SYNC_INTERVAL": "soon"}, wantErr: []string{"OPENGYM_SYNC_INTERVAL"}},
		{name: "interval too short", env: map[string]string{"OPENGYM_SYNC_INTERVAL": "5s"}, wantErr: []string{"at least 1m"}},
		{name: "bad opengym url", env: map[string]string{"OPENGYM_BASE_URL": "opengym:8000", "OPENGYM_TOKEN": "ogt_x"}, wantErr: []string{"OPENGYM_BASE_URL"}},
		{name: "opengym over plain http to a public host", env: map[string]string{"OPENGYM_BASE_URL": "http://gym.example.com", "OPENGYM_TOKEN": "ogt_x"}, wantErr: []string{"must use https://"}},
		{name: "opengym without token", env: map[string]string{"OPENGYM_BASE_URL": "https://gym.example.com"}, wantErr: []string{"OPENGYM_TOKEN: required"}},
		{name: "opengym session token", env: map[string]string{"OPENGYM_BASE_URL": "https://gym.example.com", "OPENGYM_TOKEN": "eyJhbGciOi"}, wantErr: []string{"starting with ogt_"}},
		{name: "all errors reported together", env: map[string]string{"TZ": "Nope", "LOG_LEVEL": "loud"}, wantErr: []string{"TZ", "LOG_LEVEL"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(envMap(tt.env))
			if err == nil {
				t.Fatal("want error")
			}
			for _, want := range tt.wantErr {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("err = %v, want containing %q", err, want)
				}
			}
		})
	}
}
