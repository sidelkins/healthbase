// SPDX-License-Identifier: AGPL-3.0-or-later

package webui

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/sidelkins/healthbase/internal/clock"
)

const (
	cookieName = "healthbase_session"
	cookiePath = "/ui"
	// authTTL is how long a login lasts; anonTTL how long a login form stays
	// valid.
	authTTL = 7 * 24 * time.Hour
	anonTTL = 24 * time.Hour
)

var b64 = base64.RawURLEncoding

// session is the content of the signed session cookie. Every visitor gets
// one, so the login form has a CSRF token too; Auth marks a logged-in admin.
type session struct {
	ID   string `json:"sid"`
	Auth bool   `json:"auth,omitempty"`
	Exp  int64  `json:"exp"`
	// PW ties a login to the admin password hash in force when it was made,
	// so changing the password ends every session.
	PW string `json:"pw,omitempty"`
}

// sessions signs and checks session cookies. Cookies hold no secrets: the
// HMAC only stops them being forged or altered.
type sessions struct {
	signKey []byte
	csrfKey []byte
	pwFP    string
	clock   clock.Clock

	mu sync.Mutex
	// revoked holds logged-out session ids until they expire anyway.
	revoked map[string]int64
}

func newSessions(secret []byte, passwordHash string, clk clock.Clock) *sessions {
	derive := func(label string) []byte {
		m := hmac.New(sha256.New, secret)
		m.Write([]byte("healthbase webui " + label))
		return m.Sum(nil)
	}
	s := &sessions{signKey: derive("session"), csrfKey: derive("csrf"), clock: clk, revoked: map[string]int64{}}
	m := hmac.New(sha256.New, derive("password"))
	m.Write([]byte(passwordHash))
	s.pwFP = b64.EncodeToString(m.Sum(nil)[:12])
	return s
}

func (m *sessions) sign(payload []byte) []byte {
	h := hmac.New(sha256.New, m.signKey)
	h.Write(payload)
	return h.Sum(nil)
}

// read returns the request's valid session, or nil.
func (m *sessions) read(r *http.Request) *session {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return nil
	}
	payloadB64, sigB64, ok := strings.Cut(c.Value, ".")
	if !ok {
		return nil
	}
	payload, err1 := b64.DecodeString(payloadB64)
	sig, err2 := b64.DecodeString(sigB64)
	if err1 != nil || err2 != nil || !hmac.Equal(sig, m.sign(payload)) {
		return nil
	}
	var s session
	if json.Unmarshal(payload, &s) != nil || s.ID == "" || m.clock.Now().Unix() >= s.Exp {
		return nil
	}
	if s.Auth {
		if subtle.ConstantTimeCompare([]byte(s.PW), []byte(m.pwFP)) != 1 {
			return nil
		}
		m.mu.Lock()
		_, gone := m.revoked[s.ID]
		m.mu.Unlock()
		if gone {
			return nil
		}
	}
	return &s
}

// newSession returns a fresh session with a new random id.
func (m *sessions) newSession(auth bool) *session {
	id := make([]byte, 18)
	_, _ = rand.Read(id) // never fails
	ttl := anonTTL
	s := &session{ID: b64.EncodeToString(id), Auth: auth}
	if auth {
		ttl = authTTL
		s.PW = m.pwFP
	}
	s.Exp = m.clock.Now().Add(ttl).Unix()
	return s
}

func (m *sessions) write(w http.ResponseWriter, r *http.Request, s *session) {
	payload, _ := json.Marshal(s) // plain struct: never fails
	value := b64.EncodeToString(payload) + "." + b64.EncodeToString(m.sign(payload))
	// Secure only over HTTPS, so the UI still works over plain HTTP on a LAN.
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // Secure is set whenever the request came over HTTPS
		Name: cookieName, Value: value, Path: cookiePath, Expires: time.Unix(s.Exp, 0),
		HttpOnly: true, Secure: isHTTPS(r), SameSite: http.SameSiteLaxMode,
	})
}

// revoke ends a session and clears its cookie.
func (m *sessions) revoke(w http.ResponseWriter, r *http.Request, s *session) {
	now := m.clock.Now().Unix()
	m.mu.Lock()
	for id, exp := range m.revoked {
		if exp <= now {
			delete(m.revoked, id)
		}
	}
	m.revoked[s.ID] = s.Exp
	m.mu.Unlock()
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // see write
		Name: cookieName, Value: "", Path: cookiePath, MaxAge: -1,
		HttpOnly: true, Secure: isHTTPS(r), SameSite: http.SameSiteLaxMode,
	})
}

// csrfToken is the token forms of session s must carry.
func (m *sessions) csrfToken(s *session) string {
	h := hmac.New(sha256.New, m.csrfKey)
	h.Write([]byte(s.ID))
	return b64.EncodeToString(h.Sum(nil))
}

func (m *sessions) validCSRF(s *session, token string) bool {
	return s != nil && token != "" && subtle.ConstantTimeCompare([]byte(token), []byte(m.csrfToken(s))) == 1
}

// isHTTPS reports whether the browser reached us over HTTPS, directly or
// through a reverse proxy that says so.
func isHTTPS(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}
