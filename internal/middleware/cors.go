package middleware

import (
	"net/http"
	"strings"

	"github.com/kerynex/kerynex-x/kxconfig"
)

const (
	corsAllowHeaders = "Content-Type, Connect-Protocol-Version, Connect-Timeout-Ms, Authorization"
	corsAllowMethods = "GET, POST, OPTIONS"
	corsMaxAge       = "86400"
)

// NewCORSMiddleware returns an http.Handler that wraps next with CORS
// headers based on cfg.AllowedOrigins. If no origins are configured,
// next is returned unwrapped.
func NewCORSMiddleware(cfg kxconfig.CORSConfig, next http.Handler) http.Handler {
	if len(cfg.AllowedOrigins) == 0 {
		return next
	}

	allowed := make(map[string]bool, len(cfg.AllowedOrigins))
	allowAll := false
	for _, o := range cfg.AllowedOrigins {
		if o == "*" {
			allowAll = true
			break
		}
		allowed[strings.ToLower(o)] = true
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin == "" {
			next.ServeHTTP(w, r)
			return
		}

		if allowAll || allowed[strings.ToLower(origin)] {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Methods", corsAllowMethods)
			w.Header().Set("Access-Control-Allow-Headers", corsAllowHeaders)
			w.Header().Set("Access-Control-Max-Age", corsMaxAge)
			w.Header().Set("Vary", "Origin")
		}

		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		next.ServeHTTP(w, r)
	})
}
