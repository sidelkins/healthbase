// SPDX-License-Identifier: AGPL-3.0-or-later

// Package webui is the admin web UI under /ui: server-rendered html/template
// pages, enhanced by htmx but usable without JavaScript. Handlers parse forms
// and call the same service functions as the REST API and MCP tools.
package webui

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"html/template"
	"io/fs"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/sidelkins/healthbase/internal/auth"
	"github.com/sidelkins/healthbase/internal/clock"
	"github.com/sidelkins/healthbase/internal/domain"
	"github.com/sidelkins/healthbase/internal/service"
)

//go:embed templates static zones.txt
var assets embed.FS

// Deps are the UI's dependencies.
type Deps struct {
	Service *service.Service
	Tokens  *auth.TokenSet
	// PasswordHash is the admin password hash; the UI is disabled without it.
	PasswordHash  string
	SessionSecret []byte
	Clock         clock.Clock
	Logger        *slog.Logger
	Version       string
	SourceURL     string
}

type ui struct {
	Deps
	sessions *sessions
	limiter  *limiter
	verify   chan struct{}
	pages    map[string]*template.Template
	zones    []string
}

// Handler returns the UI, to be mounted at /ui.
func Handler(d Deps) http.Handler {
	pages, err := parseTemplates()
	if err != nil {
		panic(err) // embedded templates: a bug, caught by tests
	}
	u := &ui{Deps: d, pages: pages, zones: zoneNames()}
	r := chi.NewRouter()
	r.Use(securityHeaders)
	static, _ := fs.Sub(assets, "static")
	r.Handle("/static/*", http.StripPrefix("/ui/static/", staticFiles(http.FileServerFS(static))))
	if d.PasswordHash == "" {
		r.NotFound(u.disabled)
		return r
	}
	u.sessions = newSessions(d.SessionSecret, d.PasswordHash, d.Clock)
	u.limiter = newLimiter(d.Clock)
	u.verify = make(chan struct{}, maxConcurrentVerify)

	r.Group(func(r chi.Router) {
		r.Use(http.NewCrossOriginProtection().Handler, u.loadSession)
		r.Get("/login", u.loginPage)
		r.With(u.requireCSRF).Post("/login", u.login)

		r.Group(func(r chi.Router) {
			r.Use(u.requireLogin, u.requireCSRF)
			r.Post("/logout", u.logout)
			r.Get("/", u.dashboard)
			r.Get("/goals", u.goalsPage)
			r.Post("/goals", u.setGoal)
			r.Post("/goals/clear", u.clearGoal)
			r.Get("/settings", u.settingsPage)
			r.Post("/settings", u.saveSettings)
			r.Get("/exercises", u.exercisesPage)
			r.Get("/exercises/{id}", u.exercisePage)
			r.Post("/exercises/{id}/muscles", u.saveMuscles)
			r.Post("/exercises/{id}/aliases", u.addAlias)
			r.Post("/exercises/{id}/aliases/remove", u.removeAlias)
			r.Get("/tokens", u.tokensPage)
		})
	})
	r.NotFound(u.notFound)
	return r
}

// securityHeaders forbids inline scripts and styles, framing and sniffing,
// and keeps health data out of caches.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; "+
			"connect-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func staticFiles(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/") || r.URL.Path == "" {
			http.NotFound(w, r) // no directory listings
			return
		}
		w.Header().Set("Cache-Control", "public, max-age=3600")
		next.ServeHTTP(w, r)
	})
}

type sessionKey struct{}

func sessionFrom(ctx context.Context) *session {
	s, _ := ctx.Value(sessionKey{}).(*session)
	return s
}

// loadSession attaches the visitor's session, starting an anonymous one if
// there is none so the login form has a CSRF token.
func (u *ui) loadSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := u.sessions.read(r)
		if s == nil && r.Method == http.MethodGet {
			s = u.sessions.newSession(false)
			u.sessions.write(w, r, s)
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), sessionKey{}, s)))
	})
}

func (u *ui) requireLogin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s := sessionFrom(r.Context()); s == nil || !s.Auth {
			target := "/ui/login"
			if r.Method == http.MethodGet && r.URL.Path != "/ui/" {
				target += "?next=" + r.URL.EscapedPath()
			}
			http.Redirect(w, r, target, http.StatusSeeOther) //nolint:gosec // a path on this server
			return
		}
		next.ServeHTTP(w, r)
	})
}

// requireCSRF checks the csrf_token field of every POST.
func (u *ui) requireCSRF(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
			if !u.sessions.validCSRF(sessionFrom(r.Context()), r.PostFormValue("csrf_token")) {
				u.renderError(w, r, http.StatusForbidden, "This form has expired or didn't come from Healthbase. Reload the page and try again.")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// page is the data every template gets.
type page struct {
	Title     string
	Nav       string
	CSRF      string
	LoggedIn  bool
	Version   string
	SourceURL string
	Notice    string
	Error     string
	Data      any
}

func (u *ui) newPage(r *http.Request, title, nav string, data any) *page {
	p := &page{Title: title, Nav: nav, Version: u.Version, SourceURL: u.SourceURL, Data: data}
	if s := sessionFrom(r.Context()); s != nil {
		p.CSRF = u.sessions.csrfToken(s)
		p.LoggedIn = s.Auth
	}
	p.Notice = notices[r.URL.Query().Get("ok")]
	return p
}

// notices are confirmation messages shown after a redirect.
var notices = map[string]string{
	"goal":     "Goal saved.",
	"cleared":  "Goal removed.",
	"settings": "Settings saved.",
	"muscles":  "Muscles saved.",
	"alias":    "Alias added.",
	"unalias":  "Alias removed.",
}

func (u *ui) render(w http.ResponseWriter, status int, name string, p *page) {
	t, ok := u.pages[name]
	if !ok {
		panic("webui: no template " + name)
	}
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, "layout", p); err != nil {
		u.Logger.Error("render page", slog.String("page", name), slog.Any("error", err))
		http.Error(w, "Internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = buf.WriteTo(w)
}

func (u *ui) renderError(w http.ResponseWriter, r *http.Request, status int, msg string) {
	p := u.newPage(r, http.StatusText(status), "", nil)
	p.Error = msg
	u.render(w, status, "error", p)
}

// fail renders a service error: not found as 404, anything else as 500
// without detail (it is logged).
func (u *ui) fail(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, service.ErrNotFound) {
		u.renderError(w, r, http.StatusNotFound, "Not found: "+strings.TrimPrefix(err.Error(), service.ErrNotFound.Error()+": "))
		return
	}
	u.Logger.ErrorContext(r.Context(), "web ui request failed", slog.String("path", r.URL.Path), slog.Any("error", err))
	u.renderError(w, r, http.StatusInternalServerError, "Something went wrong. The Healthbase logs have the details.")
}

func (u *ui) notFound(w http.ResponseWriter, r *http.Request) {
	u.renderError(w, r, http.StatusNotFound, "There is no such page.")
}

func (u *ui) disabled(w http.ResponseWriter, r *http.Request) {
	p := u.newPage(r, "Web UI disabled", "", nil)
	u.render(w, http.StatusNotFound, "disabled", p)
}

// fieldErrors maps form fields to messages. Validation errors from the
// service name the same fields as the forms.
type fieldErrors map[string]string

func (fe fieldErrors) add(field, msg string) {
	if _, dup := fe[field]; !dup {
		fe[field] = msg
	}
}

// asFieldErrors extracts field messages from a validation error.
func asFieldErrors(err error) (fieldErrors, bool) {
	var ve *domain.ValidationError
	if !errors.As(err, &ve) {
		return nil, false
	}
	fe := fieldErrors{}
	for _, f := range ve.Fields {
		fe.add(f.Field, f.Message)
	}
	return fe, true
}

// redirect sends the browser to a UI path: a constant, or one checked by
// safeNext.
func redirect(w http.ResponseWriter, r *http.Request, target string) {
	http.Redirect(w, r, target, http.StatusSeeOther) //nolint:gosec // callers pass UI paths only
}

// safeNext returns next if it is a path inside the UI, else the dashboard.
func safeNext(next string) string {
	if strings.HasPrefix(next, "/ui/") && !strings.HasPrefix(next, "//") && !strings.Contains(next, "\\") {
		return next
	}
	return "/ui/"
}

// login handles the password form.
func (u *ui) loginPage(w http.ResponseWriter, r *http.Request) {
	if s := sessionFrom(r.Context()); s != nil && s.Auth {
		redirect(w, r, safeNext(r.URL.Query().Get("next")))
		return
	}
	u.render(w, http.StatusOK, "login", u.newPage(r, "Log in", "", loginData{Next: r.URL.Query().Get("next")}))
}

type loginData struct {
	Next string
}

func (u *ui) login(w http.ResponseWriter, r *http.Request) {
	data := loginData{Next: r.PostFormValue("next")}
	p := u.newPage(r, "Log in", "", data)
	key := clientKey(r)
	if wait, ok := u.limiter.allow(key); !ok {
		w.Header().Set("Retry-After", retryAfter(wait))
		p.Error = "Too many failed attempts. Try again in " + humanWait(wait) + "."
		u.render(w, http.StatusTooManyRequests, "login", p)
		return
	}
	u.verify <- struct{}{}
	ok, err := auth.VerifyPassword(u.PasswordHash, r.PostFormValue("password"))
	<-u.verify
	if err != nil {
		u.fail(w, r, err)
		return
	}
	if !ok {
		u.limiter.fail(key)
		u.Logger.WarnContext(r.Context(), "web ui login failed", slog.String("client", key))
		p.Error = "Wrong password."
		u.render(w, http.StatusUnauthorized, "login", p)
		return
	}
	u.limiter.reset(key)
	// A new session id on login, so an id planted before it is worthless.
	u.sessions.write(w, r, u.sessions.newSession(true))
	u.Logger.InfoContext(r.Context(), "web ui login", slog.String("client", key))
	redirect(w, r, safeNext(data.Next))
}

func (u *ui) logout(w http.ResponseWriter, r *http.Request) {
	u.sessions.revoke(w, r, sessionFrom(r.Context()))
	redirect(w, r, "/ui/login")
}

func retryAfter(d time.Duration) string {
	return strconv.Itoa(int(math.Ceil(d.Seconds())))
}

func humanWait(d time.Duration) string {
	m := int(math.Ceil(d.Minutes()))
	if m <= 1 {
		return "a minute"
	}
	return strconv.Itoa(m) + " minutes"
}
