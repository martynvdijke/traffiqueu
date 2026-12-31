package main

import (
	"crypto"
	cryptorand "crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

type mockOIDC struct {
	server *httptest.Server
	key    *rsa.PrivateKey
	kid    string

	mu            sync.Mutex
	nonce         string
	codeChallenge string
	tokenCalls    int
	lastVerifier  string
}

func newMockOIDC(t *testing.T) *mockOIDC {
	t.Helper()
	key, err := rsa.GenerateKey(cryptorand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate RSA key: %v", err)
	}
	m := &mockOIDC{key: key, kid: "test-key"}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		issuer := m.server.URL
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                                issuer,
			"authorization_endpoint":                issuer + "/authorize",
			"token_endpoint":                        issuer + "/token",
			"jwks_uri":                              issuer + "/jwks",
			"userinfo_endpoint":                     issuer + "/userinfo",
			"response_types_supported":              []string{"code"},
			"subject_types_supported":               []string{"public"},
			"id_token_signing_alg_values_supported": []string{"RS256"},
			"token_endpoint_auth_methods_supported": []string{"client_secret_basic", "client_secret_post"},
			"scopes_supported":                      []string{"openid", "email", "profile", "groups"},
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, r *http.Request) {
		pub := m.key.PublicKey
		n := base64.RawURLEncoding.EncodeToString(pub.N.Bytes())
		e := base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes())
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]any{{
				"kty": "RSA", "use": "sig", "kid": m.kid, "alg": "RS256", "n": n, "e": e,
			}},
		})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.FormValue("code") != "test-code" {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		verifier := r.FormValue("code_verifier")
		m.mu.Lock()
		m.tokenCalls++
		m.lastVerifier = verifier
		nonce := m.nonce
		challenge := m.codeChallenge
		m.mu.Unlock()
		if verifier == "" || challenge == "" {
			http.Error(w, `{"error":"missing pkce"}`, http.StatusBadRequest)
			return
		}
		sum := sha256.Sum256([]byte(verifier))
		if base64.RawURLEncoding.EncodeToString(sum[:]) != challenge {
			http.Error(w, `{"error":"invalid pkce"}`, http.StatusBadRequest)
			return
		}
		now := time.Now()
		claims := map[string]any{
			"iss":                m.server.URL,
			"sub":                "user-123",
			"aud":                "traffiqueu",
			"exp":                now.Add(time.Hour).Unix(),
			"iat":                now.Unix(),
			"nonce":              nonce,
			"email":              "alice@example.com",
			"email_verified":     true,
			"name":               "Alice Example",
			"preferred_username": "alice",
			"groups":             []string{"users", "family"},
		}
		idToken, err := m.signJWT(claims)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "access-token",
			"token_type":   "Bearer",
			"expires_in":   3600,
			"id_token":     idToken,
		})
	})
	m.server = httptest.NewServer(mux)
	t.Cleanup(m.server.Close)
	return m
}

func (m *mockOIDC) signJWT(claims map[string]any) (string, error) {
	header := map[string]any{"alg": "RS256", "typ": "JWT", "kid": m.kid}
	hb, err := json.Marshal(header)
	if err != nil {
		return "", err
	}
	pb, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	input := base64.RawURLEncoding.EncodeToString(hb) + "." + base64.RawURLEncoding.EncodeToString(pb)
	digest := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(cryptorand.Reader, m.key, crypto.SHA256, digest[:])
	if err != nil {
		return "", err
	}
	return input + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func TestOIDCFullAuthorizationCodeFlow(t *testing.T) {
	mock := newMockOIDC(t)
	app, st := newTestApp(t, OIDCConfig{
		Enabled:      true,
		IssuerURL:    mock.server.URL,
		ClientID:     "traffiqueu",
		ClientSecret: "client-secret",
		RedirectURL:  "https://traffiqueu.example.com/api/auth/oidc/callback",
		Scopes:       []string{"openid", "email", "profile", "groups"},
		LogoutURL:    mock.server.URL + "/logout",
	}, nil)

	// Start the login flow.
	w := request(t, app, http.MethodGet, "/api/auth/oidc/login?next=/settings", "", nil)
	if w.Code != http.StatusFound {
		t.Fatalf("login = %d %s", w.Code, w.Body.String())
	}
	authLoc, err := url.Parse(w.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse authorization redirect: %v", err)
	}
	if !strings.HasPrefix(authLoc.String(), mock.server.URL+"/authorize?") {
		t.Fatalf("authorization redirect = %q", authLoc.String())
	}
	q := authLoc.Query()
	if q.Get("client_id") != "traffiqueu" || q.Get("response_type") != "code" ||
		q.Get("redirect_uri") != "https://traffiqueu.example.com/api/auth/oidc/callback" ||
		q.Get("code_challenge_method") != "S256" || q.Get("state") == "" || q.Get("nonce") == "" || q.Get("code_challenge") == "" {
		t.Fatalf("authorization query = %v", q)
	}
	loginCookies := w.Result().Cookies()
	if len(loginCookies) < 4 {
		t.Fatalf("expected OIDC temp cookies, got %d", len(loginCookies))
	}
	mock.mu.Lock()
	mock.nonce = q.Get("nonce")
	mock.codeChallenge = q.Get("code_challenge")
	mock.mu.Unlock()

	// Complete callback with the state cookie.
	cbURL := "/api/auth/oidc/callback?state=" + url.QueryEscape(q.Get("state")) + "&code=test-code"
	w = request(t, app, http.MethodGet, cbURL, "", nil, loginCookies...)
	if w.Code != http.StatusFound {
		t.Fatalf("callback = %d %s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Location"); got != "/settings" {
		t.Fatalf("callback redirect = %q, want /settings", got)
	}
	mock.mu.Lock()
	if mock.tokenCalls != 1 || mock.lastVerifier == "" {
		t.Fatalf("token calls=%d verifier=%q", mock.tokenCalls, mock.lastVerifier)
	}
	mock.mu.Unlock()

	var sessionCookie *http.Cookie
	for _, ck := range w.Result().Cookies() {
		if ck.Name == "session" && ck.Value != "" {
			sessionCookie = ck
		}
	}
	if sessionCookie == nil || !sessionCookie.HttpOnly {
		t.Fatalf("session cookie = %+v", sessionCookie)
	}
	if _, _, ok, err := st.GetSession(t.Context(), sessionCookie.Value); err != nil || !ok {
		t.Fatalf("stored session ok=%v err=%v", ok, err)
	}

	// Authenticated requests work for this user (no allowlist/groups).
	w = request(t, app, http.MethodGet, "/api/me", "", nil, sessionCookie)
	if w.Code != 200 {
		t.Fatalf("me = %d %s", w.Code, w.Body.String())
	}
	var me struct {
		Authenticated bool `json:"authenticated"`
		OIDCEnabled   bool `json:"oidc_enabled"`
		User          struct {
			Email    string `json:"email"`
			Name     string `json:"name"`
			Username string `json:"username"`
		} `json:"user"`
	}
	decodeJSONBody(t, w, &me)
	if !me.Authenticated || !me.OIDCEnabled || me.User.Email != "alice@example.com" || me.User.Name != "Alice Example" || me.User.Username != "alice" {
		t.Fatalf("me = %+v", me)
	}
	w = request(t, app, http.MethodGet, "/api/configs", "", nil, sessionCookie)
	if w.Code != 200 {
		t.Fatalf("configs with OIDC session = %d %s", w.Code, w.Body.String())
	}
	// A user without the admins group is still allowed (any Authelia user).
	var count int
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM web_sessions WHERE subject = ?`, mock.server.URL+"|user-123").Scan(&count); err != nil || count != 1 {
		t.Fatalf("session row count=%d err=%v", count, err)
	}
}
