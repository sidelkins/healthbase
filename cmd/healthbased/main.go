// SPDX-License-Identifier: AGPL-3.0-or-later

// Command healthbased is the Healthbase daemon.
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/sidelkins/healthbase/internal/adapters"
	"github.com/sidelkins/healthbase/internal/adapters/opengym"
	"github.com/sidelkins/healthbase/internal/auth"
	"github.com/sidelkins/healthbase/internal/clock"
	"github.com/sidelkins/healthbase/internal/config"
	"github.com/sidelkins/healthbase/internal/db"
	"github.com/sidelkins/healthbase/internal/httpapi"
	"github.com/sidelkins/healthbase/internal/mcpserver"
	"github.com/sidelkins/healthbase/internal/service"
	"github.com/sidelkins/healthbase/internal/webui"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

const usage = `Usage: healthbased [command]

Commands:
  serve        run the server (default)
  healthcheck  exit 0 if the local server answers /healthz (for Docker HEALTHCHECK)
  hashpw       read a password and print its argon2id hash for HEALTHBASE_ADMIN_PASSWORD_HASH
  version      print the version
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Getenv, os.Stdin, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "healthbased:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, getenv func(string) string, stdin io.Reader, stdout, stderr io.Writer) error {
	cmd := "serve"
	if len(args) > 0 {
		cmd = args[0]
	}
	switch cmd {
	case "serve":
		return serve(ctx, getenv, stdout)
	case "healthcheck":
		return healthcheck(ctx, getenv)
	case "hashpw":
		return hashpw(stdin, stdout, stderr)
	case "version":
		_, err := fmt.Fprintln(stdout, version)
		return err
	case "help", "-h", "--help":
		_, err := fmt.Fprint(stdout, usage)
		return err
	default:
		fmt.Fprint(stderr, usage)
		return fmt.Errorf("unknown command %q", cmd)
	}
}

func serve(ctx context.Context, getenv func(string) string, logOut io.Writer) error {
	cfg, err := config.Load(getenv)
	if err != nil {
		return err
	}
	logger := slog.New(slog.NewJSONHandler(logOut, &slog.HandlerOptions{Level: cfg.LogLevel}))

	tokenNames := make([]string, 0, cfg.Tokens.Len())
	for _, p := range cfg.Tokens.Principals() {
		tokenNames = append(tokenNames, p.Name)
	}
	logger.Info("starting healthbased",
		slog.String("version", version),
		slog.String("listen", cfg.Listen),
		slog.String("db_path", cfg.DBPath),
		slog.String("default_timezone", cfg.Timezone.String()),
		slog.Any("tokens", tokenNames),
		slog.Bool("web_ui_login", cfg.AdminPasswordHash != ""),
		slog.Bool("opengym", cfg.OpenGym.Enabled()),
		slog.String("opengym_sync_interval", cfg.OpenGym.SyncInterval.String()))
	if cfg.Tokens.Len() == 0 {
		logger.Warn("HEALTHBASE_TOKENS is empty: every authenticated API call will be rejected")
	}

	sqlDB, err := db.Open(ctx, cfg.DBPath, logger)
	if err != nil {
		return err
	}
	defer func() {
		if err := sqlDB.Close(); err != nil {
			logger.Error("close database", slog.Any("error", err))
		}
	}()

	svc := service.New(sqlDB, clock.Real{}, logger)
	if err := svc.EnsureDefaultSettings(ctx, cfg.Timezone); err != nil {
		return err
	}
	if err := svc.EnsureSeedExercises(ctx); err != nil {
		return err
	}
	go svc.RunMaintenance(ctx, time.Hour)

	// Pull adapters stop when ctx is cancelled; wait for them before the
	// database closes.
	var background sync.WaitGroup
	defer background.Wait()
	if cfg.OpenGym.Enabled() {
		client := opengym.NewClient(cfg.OpenGym.BaseURL, cfg.OpenGym.Token, nil)
		sched := adapters.NewScheduler(svc, logger, adapters.Job{
			Adapter: opengym.New(client, svc, logger), Interval: cfg.OpenGym.SyncInterval,
		})
		background.Go(func() { sched.Run(ctx) })
	}

	srv := &http.Server{
		Addr: cfg.Listen,
		Handler: httpapi.New(httpapi.Deps{
			Logger:    logger,
			Tokens:    cfg.Tokens,
			Service:   svc,
			Health:    svc,
			Version:   version,
			SourceURL: cfg.SourceURL,
			MCP: mcpserver.Handler(mcpserver.Deps{
				Service: svc, Tokens: cfg.Tokens, Logger: logger, Version: version,
			}),
			UI: webui.Handler(webui.Deps{
				Service: svc, Tokens: cfg.Tokens, PasswordHash: cfg.AdminPasswordHash, SessionSecret: cfg.SessionSecret,
				Clock: clock.Real{}, Logger: logger, Version: version, SourceURL: cfg.SourceURL,
			}),
		}),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       time.Minute,
		// No WriteTimeout: MCP Streamable HTTP responses may stay open.
		IdleTimeout: 2 * time.Minute,
		ErrorLog:    slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
	}

	errc := make(chan error, 1)
	go func() {
		logger.Info("listening", slog.String("addr", cfg.Listen))
		errc <- srv.ListenAndServe()
	}()

	select {
	case err := <-errc:
		return fmt.Errorf("http server: %w", err)
	case <-ctx.Done():
	}

	logger.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	if err := <-errc; !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("http server: %w", err)
	}
	return nil
}

func healthcheck(ctx context.Context, getenv func(string) string) error {
	listen := getenv("HEALTHBASE_LISTEN")
	if listen == "" {
		listen = config.DefaultListen
	}
	url, err := healthcheckURL(listen)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("healthcheck: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthcheck: %s returned %s", url, resp.Status)
	}
	return nil
}

// healthcheckURL turns a listen address into a loopback URL for /healthz.
func healthcheckURL(listen string) (string, error) {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "", fmt.Errorf("parse HEALTHBASE_LISTEN %q: %w", listen, err)
	}
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	return "http://" + net.JoinHostPort(host, port) + "/healthz", nil
}

func hashpw(stdin io.Reader, stdout, stderr io.Writer) error {
	var password string
	if f, ok := stdin.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		fmt.Fprint(stderr, "Password: ")
		first, err := term.ReadPassword(int(f.Fd()))
		fmt.Fprintln(stderr)
		if err != nil {
			return fmt.Errorf("read password: %w", err)
		}
		fmt.Fprint(stderr, "Again: ")
		second, err := term.ReadPassword(int(f.Fd()))
		fmt.Fprintln(stderr)
		if err != nil {
			return fmt.Errorf("read password: %w", err)
		}
		if string(first) != string(second) {
			return errors.New("passwords do not match")
		}
		password = string(first)
	} else {
		line, err := bufio.NewReader(stdin).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return fmt.Errorf("read password: %w", err)
		}
		password = strings.TrimRight(line, "\r\n")
	}
	if len(password) < 8 {
		return errors.New("password must be at least 8 characters")
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, hash)
	return err
}
