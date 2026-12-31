package main

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/gin-gonic/gin"
	"golang.org/x/oauth2"

	"traffiqueu/internal/store"
)

type oidcClaims struct {
	Sub               string   `json:"sub"`
	Email             string   `json:"email"`
	EmailVerified     bool     `json:"email_verified"`
	Groups            []string `json:"groups"`
	Name              string   `json:"name"`
	PreferredUsername string   `json:"preferred_username"`
}

func randomToken(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func (a *App) handleOIDCConfig(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"enabled": a.oidc.Enabled})
}

func (a *App) redirectURL(c *gin.Context) string {
	if a.oidc.RedirectURL != "" {
		return a.oidc.RedirectURL
	}
	if a.publicBaseURL != "" {
		return a.publicBaseURL + "/api/auth/oidc/callback"
	}
	scheme := "http"
	if c.Request.TLS != nil {
		scheme = "https"
	}
	if proto := c.GetHeader("X-Forwarded-Proto"); proto != "" {
		scheme = strings.TrimSpace(strings.Split(proto, ",")[0])
	}
	return scheme + "://" + c.Request.Host + "/api/auth/oidc/callback"
}

func (a *App) ensureOIDCProvider(c *gin.Context) (*oidc.Provider, *oidc.IDTokenVerifier, error) {
	cfg := a.oidc
	if cfg.IssuerURL == "" || cfg.ClientID == "" {
		return nil, nil, errors.New("OIDC is not configured")
	}
	a.oidcMu.Lock()
	defer a.oidcMu.Unlock()
	if a.oidcProvider != nil && a.oidcCacheIssuer == cfg.IssuerURL && a.oidcCacheClient == cfg.ClientID {
		return a.oidcProvider, a.oidcVerifier, nil
	}
	provider, err := oidc.NewProvider(c.Request.Context(), cfg.IssuerURL)
	if err != nil {
		return nil, nil, err
	}
	a.oidcProvider = provider
	a.oidcVerifier = provider.Verifier(&oidc.Config{ClientID: cfg.ClientID})
	a.oidcCacheIssuer = cfg.IssuerURL
	a.oidcCacheClient = cfg.ClientID
	return a.oidcProvider, a.oidcVerifier, nil
}

func (a *App) oauth2Config(c *gin.Context, provider *oidc.Provider) *oauth2.Config {
	return &oauth2.Config{
		ClientID:     a.oidc.ClientID,
		ClientSecret: a.oidc.ClientSecret,
		RedirectURL:  a.redirectURL(c),
		Endpoint:     provider.Endpoint(),
		Scopes:       a.oidc.Scopes,
	}
}

func (a *App) setTempCookie(c *gin.Context, name, value string) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		MaxAge:   600,
		HttpOnly: true,
		Secure:   a.secureCookies,
		SameSite: http.SameSiteLaxMode,
	})
}

func (a *App) clearTempCookie(c *gin.Context, name string) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     name,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   a.secureCookies,
		SameSite: http.SameSiteLaxMode,
	})
}

func (a *App) clearOIDCTempCookies(c *gin.Context) {
	for _, name := range []string{"oidc_state", "oidc_nonce", "oidc_pkce", "oidc_next"} {
		a.clearTempCookie(c, name)
	}
}

func (a *App) setSessionCookie(c *gin.Context, id string, expiry time.Time) {
	maxAge := int(time.Until(expiry).Seconds())
	if maxAge < 1 {
		maxAge = 1
	}
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     "session",
		Value:    id,
		Path:     "/",
		Expires:  expiry,
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   a.secureCookies,
		SameSite: http.SameSiteLaxMode,
	})
}

func (a *App) clearSessionCookie(c *gin.Context) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     "session",
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   a.secureCookies,
		SameSite: http.SameSiteLaxMode,
	})
}

func (a *App) handleOIDCLogin(c *gin.Context) {
	if !a.oidc.Enabled {
		writeError(c, http.StatusNotFound, "OIDC disabled")
		return
	}
	provider, _, err := a.ensureOIDCProvider(c)
	if err != nil {
		log.Printf("[OIDC] provider discovery failed: %v", err)
		writeError(c, http.StatusBadGateway, "OIDC provider unavailable")
		return
	}
	state, err := randomToken(32)
	if err != nil {
		writeError(c, http.StatusInternalServerError, "failed to generate OIDC state")
		return
	}
	nonce, err := randomToken(32)
	if err != nil {
		writeError(c, http.StatusInternalServerError, "failed to generate OIDC nonce")
		return
	}
	verifier := oauth2.GenerateVerifier()
	if verifier == "" {
		writeError(c, http.StatusInternalServerError, "failed to generate PKCE verifier")
		return
	}
	a.setTempCookie(c, "oidc_state", state)
	a.setTempCookie(c, "oidc_nonce", nonce)
	a.setTempCookie(c, "oidc_pkce", verifier)
	a.setTempCookie(c, "oidc_next", safeNextPath(c.Query("next")))
	oauthCfg := a.oauth2Config(c, provider)
	c.Redirect(http.StatusFound, oauthCfg.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier)))
}

func (a *App) handleOIDCCallback(c *gin.Context) {
	if !a.oidc.Enabled {
		writeError(c, http.StatusNotFound, "OIDC disabled")
		return
	}
	fail := func(status int, message string) {
		a.clearOIDCTempCookies(c)
		writeError(c, status, message)
	}
	if e := c.Query("error"); e != "" {
		desc := c.Query("error_description")
		if desc != "" {
			fail(http.StatusBadRequest, e+": "+desc)
		} else {
			fail(http.StatusBadRequest, e)
		}
		return
	}
	stateCookie, err := c.Request.Cookie("oidc_state")
	if err != nil || c.Query("state") == "" || subtle.ConstantTimeCompare([]byte(c.Query("state")), []byte(stateCookie.Value)) != 1 {
		fail(http.StatusBadRequest, "state mismatch")
		return
	}
	nonceCookie, err := c.Request.Cookie("oidc_nonce")
	if err != nil || nonceCookie.Value == "" {
		fail(http.StatusBadRequest, "nonce missing")
		return
	}
	pkceCookie, err := c.Request.Cookie("oidc_pkce")
	if err != nil || pkceCookie.Value == "" {
		fail(http.StatusBadRequest, "PKCE verifier missing")
		return
	}
	code := c.Query("code")
	if code == "" {
		fail(http.StatusBadRequest, "authorization code missing")
		return
	}
	provider, verifier, err := a.ensureOIDCProvider(c)
	if err != nil {
		log.Printf("[OIDC] provider discovery failed: %v", err)
		fail(http.StatusBadGateway, "OIDC provider unavailable")
		return
	}
	oauthCfg := a.oauth2Config(c, provider)
	token, err := oauthCfg.Exchange(c.Request.Context(), code, oauth2.VerifierOption(pkceCookie.Value))
	if err != nil {
		log.Printf("[OIDC] code exchange failed: %v", err)
		fail(http.StatusBadRequest, "code exchange failed")
		return
	}
	rawIDToken, ok := token.Extra("id_token").(string)
	if !ok || rawIDToken == "" {
		fail(http.StatusInternalServerError, "no id_token in response")
		return
	}
	idToken, err := verifier.Verify(c.Request.Context(), rawIDToken)
	if err != nil {
		log.Printf("[OIDC] token verify failed: %v", err)
		fail(http.StatusUnauthorized, "invalid ID token")
		return
	}
	if subtle.ConstantTimeCompare([]byte(idToken.Nonce), []byte(nonceCookie.Value)) != 1 {
		fail(http.StatusUnauthorized, "nonce mismatch")
		return
	}
	var claims oidcClaims
	if err := idToken.Claims(&claims); err != nil {
		fail(http.StatusInternalServerError, "invalid ID token claims")
		return
	}
	if strings.TrimSpace(claims.Sub) == "" {
		fail(http.StatusUnauthorized, "ID token has no subject")
		return
	}
	displayName := strings.TrimSpace(claims.Name)
	if displayName == "" {
		displayName = strings.TrimSpace(claims.PreferredUsername)
	}
	if displayName == "" {
		displayName = strings.TrimSpace(claims.Email)
	}
	if displayName == "" {
		displayName = claims.Sub
	}
	username := strings.TrimSpace(claims.PreferredUsername)
	if username == "" {
		if local, _, found := strings.Cut(claims.Email, "@"); found {
			username = local
		}
	}
	if username == "" {
		username = "oidc-user"
	}
	user := store.SessionUser{
		Subject:  a.oidc.IssuerURL + "|" + claims.Sub,
		Email:    strings.TrimSpace(claims.Email),
		Name:     displayName,
		Username: username,
	}
	sessionID, err := randomToken(32)
	if err != nil {
		fail(http.StatusInternalServerError, "failed to generate session")
		return
	}
	expiry := a.now().Add(a.sessionTTL)
	if err := a.store.PutSession(c.Request.Context(), sessionID, expiry, user); err != nil {
		log.Printf("[OIDC] store session failed: %v", err)
		fail(http.StatusInternalServerError, "failed to store session")
		return
	}
	next := "/"
	if cookie, err := c.Request.Cookie("oidc_next"); err == nil {
		next = safeNextPath(cookie.Value)
	}
	a.clearOIDCTempCookies(c)
	a.setSessionCookie(c, sessionID, expiry)
	c.Redirect(http.StatusFound, next)
}

func (a *App) handleOIDCLogout(c *gin.Context) {
	if cookie, err := c.Request.Cookie("session"); err == nil && cookie.Value != "" {
		_ = a.store.DeleteSession(c.Request.Context(), cookie.Value)
	}
	a.clearSessionCookie(c)
	if !a.oidc.Enabled {
		c.Redirect(http.StatusFound, "/")
		return
	}
	logoutURL := a.oidc.LogoutURL
	if logoutURL == "" && a.oidc.IssuerURL != "" {
		logoutURL = a.oidc.IssuerURL + "/logout"
	}
	if logoutURL == "" {
		c.Redirect(http.StatusFound, "/")
		return
	}
	u, err := url.Parse(logoutURL)
	if err != nil {
		c.Redirect(http.StatusFound, "/")
		return
	}
	q := u.Query()
	q.Set("rd", "/")
	u.RawQuery = q.Encode()
	c.Redirect(http.StatusFound, u.String())
}

func debugOIDCConfig(cfg OIDCConfig) string {
	return fmt.Sprintf("enabled=%t issuer=%s client_id=%s redirect=%s", cfg.Enabled, cfg.IssuerURL, cfg.ClientID, cfg.RedirectURL)
}
