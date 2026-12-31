package main

import (
	"log"
	"os"
	"strings"
	"time"
)

// OIDCConfig holds Authelia OIDC relying-party settings.
type OIDCConfig struct {
	Enabled      bool
	IssuerURL    string
	ClientID     string
	ClientSecret string
	RedirectURL  string
	Scopes       []string
	LogoutURL    string
}

// LoadOIDCConfig reads OIDC_* environment variables. A mounted secret file takes
// precedence over a plain environment value.
func LoadOIDCConfig() OIDCConfig {
	scopes := []string{"openid", "email", "profile", "groups"}
	if raw := strings.TrimSpace(os.Getenv("OIDC_SCOPES")); raw != "" {
		fields := strings.Fields(raw)
		if len(fields) > 0 {
			scopes = fields
		}
	}
	secret := os.Getenv("OIDC_CLIENT_SECRET")
	if file := strings.TrimSpace(os.Getenv("OIDC_CLIENT_SECRET_FILE")); file != "" {
		if b, err := os.ReadFile(file); err == nil {
			secret = strings.TrimSpace(string(b))
		} else {
			log.Printf("[CONFIG] could not read OIDC_CLIENT_SECRET_FILE: %v", err)
		}
	}
	return OIDCConfig{
		Enabled:      strings.EqualFold(strings.TrimSpace(os.Getenv("OIDC_ENABLED")), "true"),
		IssuerURL:    strings.TrimRight(strings.TrimSpace(os.Getenv("OIDC_ISSUER_URL")), "/"),
		ClientID:     strings.TrimSpace(os.Getenv("OIDC_CLIENT_ID")),
		ClientSecret: secret,
		RedirectURL:  strings.TrimSpace(os.Getenv("OIDC_REDIRECT_URL")),
		Scopes:       scopes,
		LogoutURL:    strings.TrimSpace(os.Getenv("OIDC_LOGOUT_URL")),
	}
}

const defaultSessionTTL = 90 * 24 * time.Hour

// LoadSessionTTL parses SESSION_TTL as a Go duration, falling back to 90 days.
func LoadSessionTTL() time.Duration {
	raw := strings.TrimSpace(os.Getenv("SESSION_TTL"))
	if raw == "" {
		return defaultSessionTTL
	}
	ttl, err := time.ParseDuration(raw)
	if err != nil || ttl <= 0 {
		log.Printf("[CONFIG] invalid SESSION_TTL=%q; using default %s", raw, defaultSessionTTL)
		return defaultSessionTTL
	}
	return ttl
}

// EnvSettings is the runtime configuration read from the environment.
type EnvSettings struct {
	Port          string
	DBPath        string
	PublicBaseURL string
	SecureCookies bool
	SessionTTL    time.Duration
	GoogleAPIKey  string
	OIDC          OIDCConfig
}

// LoadEnvSettings reads runtime environment variables.
func LoadEnvSettings() EnvSettings {
	port := strings.TrimSpace(os.Getenv("PORT"))
	if port == "" {
		port = "6270"
	}
	dbPath := strings.TrimSpace(os.Getenv("DB_PATH"))
	if dbPath == "" {
		if os.Getenv("DOCKER") == "true" {
			dbPath = "/db/traffiqueu.db"
		} else {
			dbPath = "./traffiqueu.db"
		}
	}
	publicURL := strings.TrimRight(strings.TrimSpace(os.Getenv("PUBLIC_BASE_URL")), "/")
	secureCookies := os.Getenv("DOCKER") == "true" || strings.HasPrefix(strings.ToLower(publicURL), "https://")
	return EnvSettings{
		Port:          port,
		DBPath:        dbPath,
		PublicBaseURL: publicURL,
		SecureCookies: secureCookies,
		SessionTTL:    LoadSessionTTL(),
		GoogleAPIKey:  strings.TrimSpace(os.Getenv("GOOGLE_API_KEY")),
		OIDC:          LoadOIDCConfig(),
	}
}
