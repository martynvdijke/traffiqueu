package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/gin-gonic/gin"

	"traffiqueu/internal/googleapi"
	"traffiqueu/internal/store"
	"traffiqueu/internal/traffic"
)

// PageData is the template data contract shared with static/templates.
type PageData struct {
	Version     string
	Title       string
	ActiveNav   string
	User        *store.SessionUser
	OIDCEnabled bool
	VendorCSS   string
	VendorJS    string
	VendorFA    string
	Page        string
	ConfigID    int64
	Next        string
	Error       string
}

// AppConfig holds dependencies and runtime settings for the HTTP app.
type AppConfig struct {
	Store         *store.Store
	OIDC          OIDCConfig
	PublicBaseURL string
	SecureCookies bool
	SessionTTL    time.Duration
	GoogleAPIKey  string
	RoutesClient  googleapi.RoutesClient
	PlacesClient  googleapi.PlacesClient
	Traffic       *traffic.Service
	StaticFS      fs.FS
	Version       string
	Now           func() time.Time
}

// App owns the HTTP router, templates and OIDC provider cache.
type App struct {
	store               *store.Store
	oidc                OIDCConfig
	sessionTTL          time.Duration
	secureCookies       bool
	publicBaseURL       string
	version             string
	now                 func() time.Time
	routes              googleapi.RoutesClient
	places              googleapi.PlacesClient
	traffic             *traffic.Service
	googleKeyConfigured bool

	staticFS  fs.FS
	templates map[string]*template.Template
	vendorCSS string
	vendorJS  string
	vendorFA  string
	router    *gin.Engine

	oidcMu          sync.Mutex
	oidcProvider    *oidc.Provider
	oidcVerifier    *oidc.IDTokenVerifier
	oidcCacheIssuer string
	oidcCacheClient string
}

var pageTemplateFiles = []string{
	"dashboard.html",
	"configs.html",
	"config_form.html",
	"settings.html",
	"login.html",
	"error.html",
}

// NewApp builds the application router and parses embedded templates.
func NewApp(cfg AppConfig) (*App, error) {
	if cfg.Store == nil {
		return nil, fmt.Errorf("store is required")
	}
	a := &App{
		store:               cfg.Store,
		oidc:                cfg.OIDC,
		sessionTTL:          cfg.SessionTTL,
		secureCookies:       cfg.SecureCookies,
		publicBaseURL:       strings.TrimRight(cfg.PublicBaseURL, "/"),
		version:             cfg.Version,
		now:                 cfg.Now,
		routes:              cfg.RoutesClient,
		places:              cfg.PlacesClient,
		traffic:             cfg.Traffic,
		googleKeyConfigured: strings.TrimSpace(cfg.GoogleAPIKey) != "",
		staticFS:            cfg.StaticFS,
		templates:           map[string]*template.Template{},
	}
	if a.version == "" {
		a.version = Version
	}
	if a.sessionTTL <= 0 {
		a.sessionTTL = defaultSessionTTL
	}
	if a.now == nil {
		a.now = time.Now
	}
	if a.routes == nil {
		a.routes = googleapi.NewRoutesClient(cfg.GoogleAPIKey, googleapi.RoutesOptions{})
	}
	if a.places == nil {
		a.places = googleapi.NewPlacesClient(cfg.GoogleAPIKey, googleapi.PlacesOptions{})
	}
	if a.traffic == nil {
		a.traffic = traffic.NewService(a.store, a.routes, a.now)
	}
	if a.staticFS == nil {
		a.staticFS = embeddedStatic
	}
	if err := a.loadVendorManifest(); err != nil {
		log.Printf("[assets] vendor manifest unavailable: %v", err)
	}
	if err := a.parseTemplates(); err != nil {
		return nil, err
	}
	a.router = a.buildRouter()
	return a, nil
}

// Handler returns the root HTTP handler.
func (a *App) Handler() http.Handler { return a.router }

func (a *App) loadVendorManifest() error {
	data, err := fs.ReadFile(a.staticFS, "static/vendor/manifest.json")
	if err != nil {
		return err
	}
	var m struct {
		BootstrapCSS   string `json:"bootstrapCss"`
		BootstrapJS    string `json:"bootstrapJs"`
		FontawesomeCSS string `json:"fontawesomeCss"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return err
	}
	a.vendorCSS = m.BootstrapCSS
	a.vendorJS = m.BootstrapJS
	a.vendorFA = m.FontawesomeCSS
	return nil
}

func (a *App) parseTemplates() error {
	shared := []string{"static/templates/base.html"}
	if _, err := fs.Stat(a.staticFS, "static/templates/partials.html"); err == nil {
		shared = append(shared, "static/templates/partials.html")
	}
	for _, pageFile := range pageTemplateFiles {
		files := append(append([]string{}, shared...), "static/templates/"+pageFile)
		tmpl, err := template.New("base").ParseFS(a.staticFS, files...)
		if err != nil {
			return fmt.Errorf("parse templates (%s): %w", pageFile, err)
		}
		a.templates[pageFile] = tmpl
	}
	return nil
}

func (a *App) buildRouter() *gin.Engine {
	r := gin.New()
	r.Use(gin.Logger(), gin.Recovery(), securityHeadersMiddleware())

	r.GET("/healthz", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})

	sub, err := fs.Sub(a.staticFS, "static")
	if err == nil {
		r.StaticFS("/static", http.FS(sub))
	}

	// Public auth endpoints.
	r.GET("/api/auth/oidc/config", a.handleOIDCConfig)
	r.GET("/api/auth/oidc/login", a.handleOIDCLogin)
	r.GET("/api/auth/oidc/callback", a.handleOIDCCallback)
	r.GET("/api/auth/oidc/logout", a.handleOIDCLogout)
	r.POST("/api/auth/oidc/logout", a.handleOIDCLogout)

	// Login page is public so the auth middleware cannot loop.
	r.GET("/login", a.handleLoginPage)

	auth := a.authMiddleware()
	r.GET("/", auth, a.handleDashboardPage)
	r.GET("/configs", auth, a.handleConfigsPage)
	r.GET("/configs/new", auth, a.handleConfigFormPage)
	r.GET("/configs/:id/edit", auth, a.handleConfigFormPage)
	r.GET("/settings", auth, a.handleSettingsPage)

	api := r.Group("/api")
	api.Use(auth, a.sameOriginMiddleware())
	api.GET("/me", a.handleMe)
	api.GET("/configs", a.handleListConfigs)
	api.POST("/configs", a.handleCreateConfig)
	api.GET("/configs/:id", a.handleGetConfig)
	api.PUT("/configs/:id", a.handleUpdateConfig)
	api.DELETE("/configs/:id", a.handleDeleteConfig)
	api.POST("/configs/:id/duplicate", a.handleDuplicateConfig)
	api.POST("/configs/:id/run", a.handleRunConfigNow)
	api.GET("/settings", a.handleGetSettings)
	api.PUT("/settings", a.handleUpdateSettings)
	api.GET("/dashboard", a.handleDashboard)
	api.GET("/places/autocomplete", a.handlePlacesAutocomplete)
	api.GET("/places/details", a.handlePlacesDetails)
	api.GET("/export/raw.csv", a.handleExportRaw)
	api.GET("/export/summary.csv", a.handleExportSummary)

	r.NoRoute(a.handleNoRoute)
	return r
}

func templateFileForPage(page string) string {
	switch page {
	case "dashboard":
		return "dashboard.html"
	case "configs":
		return "configs.html"
	case "config-form":
		return "config_form.html"
	case "settings":
		return "settings.html"
	case "login":
		return "login.html"
	case "error":
		return "error.html"
	default:
		return "error.html"
	}
}

func (a *App) pageData(c *gin.Context, page, title, activeNav string) PageData {
	return PageData{
		Version:     a.version,
		Title:       title,
		ActiveNav:   activeNav,
		User:        currentUser(c),
		OIDCEnabled: a.oidc.Enabled,
		VendorCSS:   a.vendorCSS,
		VendorJS:    a.vendorJS,
		VendorFA:    a.vendorFA,
		Page:        page,
	}
}

func (a *App) renderPage(c *gin.Context, status int, page string, data PageData) {
	file := templateFileForPage(page)
	tmpl, ok := a.templates[file]
	if !ok {
		c.String(http.StatusInternalServerError, "template not loaded")
		return
	}
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "base", data); err != nil {
		log.Printf("[templates] render %s: %v", file, err)
		c.String(http.StatusInternalServerError, "template render failed")
		return
	}
	c.Data(status, "text/html; charset=utf-8", buf.Bytes())
}

func (a *App) renderError(c *gin.Context, status int, message string) {
	if message == "" {
		message = http.StatusText(status)
	}
	data := a.pageData(c, "error", "Error", "")
	data.Error = message
	a.renderPage(c, status, "error", data)
}

func (a *App) handleNoRoute(c *gin.Context) {
	if strings.HasPrefix(c.Request.URL.Path, "/api/") {
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		return
	}
	a.renderError(c, http.StatusNotFound, "Page not found")
}

func (a *App) handleDashboardPage(c *gin.Context) {
	a.renderPage(c, http.StatusOK, "dashboard", a.pageData(c, "dashboard", "Dashboard", "dashboard"))
}

func (a *App) handleConfigsPage(c *gin.Context) {
	a.renderPage(c, http.StatusOK, "configs", a.pageData(c, "configs", "Configs", "configs"))
}

func (a *App) handleConfigFormPage(c *gin.Context) {
	data := a.pageData(c, "config-form", "New config", "configs")
	if raw := c.Param("id"); raw != "" {
		id, parseErr := strconv.ParseInt(raw, 10, 64)
		if parseErr != nil || id <= 0 {
			a.renderError(c, http.StatusNotFound, "Config not found")
			return
		}
		// Verify the config exists before rendering the edit shell.
		if _, err := a.store.GetConfig(c.Request.Context(), id); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				a.renderError(c, http.StatusNotFound, "Config not found")
				return
			}
			a.renderError(c, http.StatusInternalServerError, "Could not load config")
			return
		}
		data.ConfigID = id
		data.Title = "Edit config"
	}
	a.renderPage(c, http.StatusOK, "config-form", data)
}

func (a *App) handleSettingsPage(c *gin.Context) {
	a.renderPage(c, http.StatusOK, "settings", a.pageData(c, "settings", "Settings", "settings"))
}

func (a *App) handleLoginPage(c *gin.Context) {
	if a.oidc.Enabled {
		if cookie, err := c.Request.Cookie("session"); err == nil && cookie.Value != "" {
			if _, _, ok, err := a.store.GetSession(c.Request.Context(), cookie.Value); err == nil && ok {
				c.Redirect(http.StatusFound, "/")
				return
			}
		}
		data := PageData{
			Version:     a.version,
			Title:       "Sign in",
			OIDCEnabled: true,
			VendorCSS:   a.vendorCSS,
			VendorJS:    a.vendorJS,
			VendorFA:    a.vendorFA,
			Page:        "login",
			Next:        safeNextPath(c.Query("next")),
		}
		a.renderPage(c, http.StatusOK, "login", data)
		return
	}
	data := PageData{
		Version:     a.version,
		Title:       "Sign in",
		User:        &store.SessionUser{Name: "Local user", Username: "local"},
		OIDCEnabled: false,
		VendorCSS:   a.vendorCSS,
		VendorJS:    a.vendorJS,
		VendorFA:    a.vendorFA,
		Page:        "login",
		Next:        "/",
	}
	a.renderPage(c, http.StatusOK, "login", data)
}
