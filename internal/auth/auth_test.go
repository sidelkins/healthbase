// SPDX-License-Identifier: AGPL-3.0-or-later

package auth

import (
	"context"
	"slices"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

const (
	secretA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	secretB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

func TestParseTokens(t *testing.T) {
	tests := []struct {
		name    string
		spec    string
		wantLen int
		wantErr string
	}{
		{name: "empty", spec: "", wantLen: 0},
		{name: "whitespace only", spec: " ; \n ;", wantLen: 0},
		{name: "one token", spec: "rakazo:read:" + secretA, wantLen: 1},
		{name: "two tokens with newline and trailing semicolon", spec: "rakazo:read,ingest:" + secretA + ";\n shortcut:ingest:" + secretB + ";", wantLen: 2},
		{name: "colon allowed in secret", spec: "x:read:" + secretA + ":extra", wantLen: 1},
		{name: "missing part", spec: "rakazo:" + secretA, wantErr: "want name:scopes:token"},
		{name: "bad name", spec: "bad name:read:" + secretA, wantErr: "name must match"},
		{name: "unknown scope", spec: "x:write:" + secretA, wantErr: `unknown scope "write"`},
		{name: "no scope", spec: "x::" + secretA, wantErr: "at least one scope"},
		{name: "short secret", spec: "x:read:short", wantErr: "at least 32 characters"},
		{name: "duplicate name", spec: "x:read:" + secretA + ";x:admin:" + secretB, wantErr: "duplicate name"},
		{name: "reused secret", spec: "x:read:" + secretA + ";y:admin:" + secretA, wantErr: "reused"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ts, err := ParseTokens(tt.spec)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want containing %q", err, tt.wantErr)
				}
				if strings.Contains(err.Error(), secretA) || strings.Contains(err.Error(), secretB) {
					t.Fatalf("error leaks secret: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if ts.Len() != tt.wantLen {
				t.Fatalf("Len() = %d, want %d", ts.Len(), tt.wantLen)
			}
		})
	}
}

func TestParseTokensErrorNeverContainsSecret(t *testing.T) {
	_, err := ParseTokens("x:bogus:" + secretA)
	if err == nil {
		t.Fatal("want error")
	}
	if strings.Contains(err.Error(), secretA) {
		t.Fatalf("error leaks secret: %v", err)
	}
}

func TestAuthenticate(t *testing.T) {
	ts, err := ParseTokens("rakazo:read,ingest:" + secretA + ";admin:admin:" + secretB)
	if err != nil {
		t.Fatal(err)
	}
	p, ok := ts.Authenticate(secretA)
	if !ok || p.Name != "rakazo" || !p.Has(ScopeRead) || !p.Has(ScopeIngest) || p.Has(ScopeAdmin) {
		t.Fatalf("Authenticate(secretA) = %+v, %v", p, ok)
	}
	p, ok = ts.Authenticate(secretB)
	if !ok || p.Name != "admin" || !p.Has(ScopeAdmin) || p.Has(ScopeRead) {
		t.Fatalf("Authenticate(secretB) = %+v, %v", p, ok)
	}
	for _, bad := range []string{"", secretA[:len(secretA)-1], secretA + "x", "nope"} {
		if _, ok := ts.Authenticate(bad); ok {
			t.Fatalf("Authenticate(%q) succeeded", bad)
		}
	}
}

func TestPrincipalsHasNoSecrets(t *testing.T) {
	ts, err := ParseTokens("rakazo:read:" + secretA)
	if err != nil {
		t.Fatal(err)
	}
	got := ts.Principals()
	if len(got) != 1 || got[0].Name != "rakazo" || !slices.Equal(got[0].Scopes, []Scope{ScopeRead}) {
		t.Fatalf("Principals() = %+v", got)
	}
}

func TestBearerToken(t *testing.T) {
	tests := []struct {
		header string
		want   string
		ok     bool
	}{
		{"Bearer abc", "abc", true},
		{"bearer  abc ", "abc", true},
		{"Basic abc", "", false},
		{"Bearer", "", false},
		{"Bearer ", "", false},
		{"", "", false},
	}
	for _, tt := range tests {
		got, ok := BearerToken(tt.header)
		if got != tt.want || ok != tt.ok {
			t.Errorf("BearerToken(%q) = %q, %v; want %q, %v", tt.header, got, ok, tt.want, tt.ok)
		}
	}
}

func TestPrincipalContext(t *testing.T) {
	if _, ok := PrincipalFrom(context.Background()); ok {
		t.Fatal("empty context has a principal")
	}
	ctx := WithPrincipal(context.Background(), Principal{Name: "x"})
	if p, ok := PrincipalFrom(ctx); !ok || p.Name != "x" {
		t.Fatalf("PrincipalFrom = %+v, %v", p, ok)
	}
}

func TestPasswordArgon2id(t *testing.T) {
	hash, err := HashPassword("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hash, "$argon2id$v=19$m=65536,t=3,p=4$") || !IsPasswordHash(hash) {
		t.Fatalf("unexpected hash %q", hash)
	}
	if ok, err := VerifyPassword(hash, "correct horse"); !ok || err != nil {
		t.Fatalf("Verify(correct) = %v, %v", ok, err)
	}
	if ok, err := VerifyPassword(hash, "wrong"); ok || err != nil {
		t.Fatalf("Verify(wrong) = %v, %v", ok, err)
	}
	other, _ := HashPassword("correct horse")
	if other == hash {
		t.Fatal("two hashes of the same password are equal; salt not random")
	}
}

func TestPasswordBcrypt(t *testing.T) {
	b, err := bcrypt.GenerateFromPassword([]byte("pw"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if !IsPasswordHash(string(b)) {
		t.Fatal("bcrypt hash not recognised")
	}
	if ok, err := VerifyPassword(string(b), "pw"); !ok || err != nil {
		t.Fatalf("Verify(correct) = %v, %v", ok, err)
	}
	if ok, err := VerifyPassword(string(b), "nope"); ok || err != nil {
		t.Fatalf("Verify(wrong) = %v, %v", ok, err)
	}
}

func TestPasswordRejectsGarbage(t *testing.T) {
	for _, s := range []string{"", "plaintext", "$argon2id$v=19$m=0,t=3,p=4$c2FsdA$a2V5", "$argon2id$v=18$m=1,t=1,p=1$c2FsdA$a2V5"} {
		if IsPasswordHash(s) {
			t.Errorf("IsPasswordHash(%q) = true", s)
		}
		if ok, err := VerifyPassword(s, "x"); ok || err == nil {
			t.Errorf("VerifyPassword(%q) = %v, %v; want false, error", s, ok, err)
		}
	}
	if _, err := HashPassword(""); err == nil {
		t.Error("HashPassword(\"\") succeeded")
	}
}
