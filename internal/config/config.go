// SPDX-License-Identifier: AGPL-3.0-or-later

// Package config parses and validates the service configuration from the
// environment.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"strings"
	"time"
	_ "time/tzdata" // embed zoneinfo so time zones never depend on the host or image

	"github.com/sidelkins/healthbase/internal/auth"
	"github.com/sidelkins/healthbase/internal/domain"
)

// Defaults.
const (
	DefaultListen          = ":8080"
	DefaultDBPath          = "/data/healthbase.db"
	DefaultTimezone        = domain.DefaultTimezone
	DefaultSourceURL       = "https://github.com/sidelkins/healthbase"
	DefaultOpenGymInterval = 15 * time.Minute

	minSessionSecretLen = 32
)

// Config is the validated runtime configuration.
type Config struct {
	Listen    string
	DBPath    string
	LogLevel  slog.Level
	SourceURL string

	// Timezone is the default IANA zone. The runtime value lives in the
	// settings table; this seeds it on first start.
	Timezone *time.Location

	Tokens *auth.TokenSet

	// AdminPasswordHash enables the web UI login when non-empty.
	AdminPasswordHash string
	SessionSecret     []byte

	OpenGym OpenGym
}

// OpenGym configures the openGym pull adapter. It is disabled when BaseURL is
// empty.
type OpenGym struct {
	BaseURL      string
	Token        string
	SyncInterval time.Duration
}

// Enabled reports whether the adapter is configured.
func (o OpenGym) Enabled() bool { return o.BaseURL != "" }

// Load reads configuration through getenv (os.Getenv in production) and
// returns every validation problem at once.
func Load(getenv func(string) string) (Config, error) {
	env := func(key, def string) string {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			return v
		}
		return def
	}

	var errs []error
	cfg := Config{
		Listen:            env("HEALTHBASE_LISTEN", DefaultListen),
		DBPath:            env("HEALTHBASE_DB_PATH", DefaultDBPath),
		SourceURL:         env("HEALTHBASE_SOURCE_URL", DefaultSourceURL),
		AdminPasswordHash: env("HEALTHBASE_ADMIN_PASSWORD_HASH", ""),
		OpenGym: OpenGym{
			BaseURL: strings.TrimRight(env("OPENGYM_BASE_URL", ""), "/"),
			Token:   env("OPENGYM_TOKEN", ""),
		},
	}

	level, err := ParseLogLevel(env("LOG_LEVEL", "info"))
	if err != nil {
		errs = append(errs, err)
	}
	cfg.LogLevel = level

	tzName := env("TZ", DefaultTimezone)
	if loc, err := time.LoadLocation(tzName); err != nil || tzName == "Local" {
		errs = append(errs, fmt.Errorf("TZ: %q is not an IANA time zone name", tzName))
	} else {
		cfg.Timezone = loc
	}

	tokens, err := auth.ParseTokens(getenv("HEALTHBASE_TOKENS"))
	if err != nil {
		errs = append(errs, fmt.Errorf("HEALTHBASE_TOKENS: %w", err))
	}
	cfg.Tokens = tokens

	if secret := getenv("HEALTHBASE_SESSION_SECRET"); secret != "" {
		if len(secret) < minSessionSecretLen {
			errs = append(errs, fmt.Errorf("HEALTHBASE_SESSION_SECRET: must be at least %d bytes", minSessionSecretLen))
		}
		cfg.SessionSecret = []byte(secret)
	}
	if cfg.AdminPasswordHash != "" {
		if !auth.IsPasswordHash(cfg.AdminPasswordHash) {
			errs = append(errs, errors.New("HEALTHBASE_ADMIN_PASSWORD_HASH: not an argon2id or bcrypt hash (generate one with `healthbased hashpw`)"))
		}
		if len(cfg.SessionSecret) == 0 {
			errs = append(errs, errors.New("HEALTHBASE_SESSION_SECRET: required when HEALTHBASE_ADMIN_PASSWORD_HASH is set"))
		}
	}

	interval := DefaultOpenGymInterval
	if v := env("OPENGYM_SYNC_INTERVAL", ""); v != "" {
		d, err := time.ParseDuration(v)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("OPENGYM_SYNC_INTERVAL: %w", err))
		case d < time.Minute:
			errs = append(errs, errors.New("OPENGYM_SYNC_INTERVAL: must be at least 1m"))
		default:
			interval = d
		}
	}
	cfg.OpenGym.SyncInterval = interval
	if cfg.OpenGym.BaseURL != "" {
		if err := checkOpenGymURL(cfg.OpenGym.BaseURL); err != nil {
			errs = append(errs, fmt.Errorf("OPENGYM_BASE_URL: %w", err))
		}
		switch tok := cfg.OpenGym.Token; {
		case tok == "":
			errs = append(errs, errors.New("OPENGYM_TOKEN: required when OPENGYM_BASE_URL is set (make one in openGym under Settings > Integrations > API tokens, with Workouts set to See)"))
		case !strings.HasPrefix(tok, "ogt_") || strings.ContainsAny(tok, " \t\r\n"):
			errs = append(errs, errors.New("OPENGYM_TOKEN: must be an openGym API token, starting with ogt_, on one line"))
		}
	}

	if err := errors.Join(errs...); err != nil {
		return Config{}, fmt.Errorf("invalid configuration:\n%w", err)
	}
	return cfg, nil
}

// ParseLogLevel accepts debug, info, warn or error (case-insensitive).
func ParseLogLevel(s string) (slog.Level, error) {
	var l slog.Level
	if err := l.UnmarshalText([]byte(s)); err != nil {
		return slog.LevelInfo, fmt.Errorf("LOG_LEVEL: %q is not one of debug, info, warn, error", s)
	}
	return l, nil
}

// checkOpenGymURL accepts https, or plain http to this machine or to a
// container on the same Docker network (a host name without dots): the token
// sent with every request reads the profile's workouts.
func checkOpenGymURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return errors.New("must be the address openGym is served at, such as https://gym.example.com")
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		host := u.Hostname()
		if ip := net.ParseIP(host); (ip != nil && ip.IsLoopback()) || host == "localhost" || (ip == nil && !strings.Contains(host, ".")) {
			return nil
		}
		return errors.New("must use https:// (plain http only for localhost or a container name on the same Docker network): the token sent with it can read your workouts")
	default:
		return errors.New("must start with https://")
	}
}
