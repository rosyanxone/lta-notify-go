package http

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"go-chat/internal/app"
	"go-chat/internal/domain"
)

// SecurityHeaders adds all HTTP security headers required to achieve an A+ grade
// on securityheaders.com. It targets the missing headers identified in the scan:
// Strict-Transport-Security, Content-Security-Policy, X-Frame-Options,
// X-Content-Type-Options, Referrer-Policy, Permissions-Policy.
func SecurityHeaders() gin.HandlerFunc {
	return func(c *gin.Context) {
		h := c.Writer.Header()

		// Force HTTPS for 1 year; include all subdomains; allow preload list submission.
		h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains; preload")

		// Content-Security-Policy — locked down for a pure JSON API (no HTML served).
		// Adjust script-src / connect-src if you ever serve a web UI from this origin.
		h.Set("Content-Security-Policy",
			"default-src 'none'; "+
				"script-src 'none'; "+
				"style-src 'none'; "+
				"img-src 'none'; "+
				"font-src 'none'; "+
				"connect-src 'self'; "+
				"frame-ancestors 'none'; "+
				"form-action 'none'; "+
				"base-uri 'none'",
		)

		// Prevent the browser from rendering this page inside a frame/iframe.
		h.Set("X-Frame-Options", "DENY")

		// Prevent MIME-type sniffing — browser must honour the declared Content-Type.
		h.Set("X-Content-Type-Options", "nosniff")

		// Do not send the Referer header when navigating away from this origin.
		h.Set("Referrer-Policy", "no-referrer")

		// Explicitly disable all browser features that an API server does not need.
		h.Set("Permissions-Policy",
			"accelerometer=(), "+
				"camera=(), "+
				"geolocation=(), "+
				"gyroscope=(), "+
				"magnetometer=(), "+
				"microphone=(), "+
				"payment=(), "+
				"usb=()",
		)

		// Prevent cross-origin windows from gaining a reference to this page.
		h.Set("Cross-Origin-Opener-Policy", "same-origin")

		// Prevent other origins from loading resources from this server.
		h.Set("Cross-Origin-Resource-Policy", "same-origin")

		// Prevent browsers from sending credentials cross-origin unexpectedly.
		h.Set("Cross-Origin-Embedder-Policy", "require-corp")

		// Remove the "X-Powered-By" header that Gin does not set, but hide any
		// intermediary hints (Nginx, etc.) — redundant here but explicit is better.
		h.Del("X-Powered-By")
		h.Del("Server")

		c.Next()
	}
}

func AuthMiddleware(authService *app.AuthService) gin.HandlerFunc {
	return func(c *gin.Context) {
		// Get the Authorization header
		authHeader := c.GetHeader("Authorization")
		if authHeader == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"status":  "failed",
				"message": "Unauthenticated: Missing token",
				"data":    nil,
			})
			return
		}

		// Validate the Bearer prefix
		if !strings.HasPrefix(authHeader, "Bearer ") {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"status":  "failed",
				"message": "Unauthenticated: Invalid token format",
				"data":    nil,
			})
			return
		}

		// Extract the token
		rawToken := strings.TrimPrefix(authHeader, "Bearer ")

		tokenID, tokenHash := authService.GetTokenByBearer(c, rawToken)

		user, err := authService.GetUserByToken(c.Request.Context(), tokenID, tokenHash)

		if err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"status":  "failed",
				"message": "Unauthenticated: " + err.Error(),
				"data":    nil,
			})
			return
		}

		err = authService.UpdateLastUsedToken(c, tokenID)

		if err != nil {
			c.Error(err)

			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{
				"status":  "failed",
				"message": "Terjadi kesalahan",
				"data":    nil,
			})
			return
		}

		// Store the user object securely inside the Gin context
		c.Set("currentUser", user)

		// Continue to the next handler
		c.Next()
	}
}

func RequireRole(allowedRoles ...string) gin.HandlerFunc {
	return func(c *gin.Context) {
		// Get the user from the context (set previously by AuthMiddleware)
		userData, exists := c.Get("currentUser")
		if !exists {
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{
				"status":  "failed",
				"message": "Unauthenticated",
				"data":    nil,
			})
			return
		}

		user := userData.(*domain.User)

		// Check if the user has any of the allowed roles
		hasAccess := false
		for _, requiredRole := range allowedRoles {
			if user.HasRole(requiredRole) {
				hasAccess = true
				break
			}
		}

		// If they don't have the role, block the request with a 403 Forbidden
		if !hasAccess {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"status":  "failed",
				"message": "Forbidden: You do not have permission to access this resource",
				"data":    nil,
			})
			return
		}

		// Success! Let them through
		c.Next()
	}
}
