package main

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"

	"traffiqueu/internal/store"
)

const userContextKey = "traffiqueu.user"

func (a *App) authMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !a.oidc.Enabled {
			// Local mode: OIDC disabled means a trusted single shared workspace.
			c.Set(userContextKey, &store.SessionUser{Name: "Local user", Username: "local"})
			c.Next()
			return
		}
		cookie, err := c.Request.Cookie("session")
		if err == nil && cookie.Value != "" {
			user, _, ok, lookupErr := a.store.GetSession(c.Request.Context(), cookie.Value)
			if lookupErr == nil && ok {
				c.Set(userContextKey, &user)
				c.Next()
				return
			}
		}
		if strings.HasPrefix(c.Request.URL.Path, "/api/") {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
			return
		}
		next := c.Request.URL.RequestURI()
		c.Redirect(http.StatusFound, "/login?next="+url.QueryEscape(next))
		c.Abort()
	}
}

func currentUser(c *gin.Context) *store.SessionUser {
	v, ok := c.Get(userContextKey)
	if !ok {
		return nil
	}
	user, _ := v.(*store.SessionUser)
	return user
}

func (a *App) sameOriginMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		switch c.Request.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			c.Next()
			return
		}
		origin := strings.TrimSpace(c.GetHeader("Origin"))
		if origin != "" {
			u, err := url.Parse(origin)
			if err != nil || !a.originAllowed(u, c.Request.Host) {
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "cross-origin request rejected"})
				return
			}
		} else if strings.EqualFold(c.GetHeader("Sec-Fetch-Site"), "cross-site") {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "cross-site request rejected"})
			return
		}
		c.Next()
	}
}

func (a *App) originAllowed(u *url.URL, requestHost string) bool {
	if u == nil || u.Host == "" {
		return false
	}
	if strings.EqualFold(u.Host, requestHost) {
		return true
	}
	if a.publicBaseURL != "" {
		if base, err := url.Parse(a.publicBaseURL); err == nil && strings.EqualFold(u.Host, base.Host) {
			return true
		}
	}
	return false
}

func securityHeadersMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("X-Frame-Options", "DENY")
		c.Header("Referrer-Policy", "same-origin")
		c.Next()
	}
}

func safeNextPath(next string) string {
	next = strings.TrimSpace(next)
	if next == "" || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.Contains(next, "\\") {
		return "/"
	}
	if strings.ContainsAny(next, "\r\n") {
		return "/"
	}
	if u, err := url.Parse(next); err != nil || u.IsAbs() || u.Host != "" {
		return "/"
	}
	return next
}
