package httpapi

import (
	"net/http"
	"strings"
)

// WithCORS allows only explicitly configured browser origins. Bearer-token
// requests do not need cookies, so credentialed CORS is intentionally off.
func WithCORS(origins []string, next http.Handler) http.Handler {
	allowed := make(map[string]struct{}, len(origins))
	for _, origin := range origins {
		allowed[origin] = struct{}{}
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin == "" {
			next.ServeHTTP(w, r)
			return
		}
		if _, ok := allowed[origin]; !ok {
			http.Error(w, "Origin not allowed", http.StatusForbidden)
			return
		}

		w.Header().Add("Vary", "Origin")
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Accept")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PATCH, PUT, DELETE, OPTIONS")
		if r.Method == http.MethodOptions {
			requestedMethod := r.Header.Get("Access-Control-Request-Method")
			if requestedMethod != "" && requestedMethod != http.MethodGet && requestedMethod != http.MethodPost && requestedMethod != http.MethodPatch && requestedMethod != http.MethodPut && requestedMethod != http.MethodDelete {
				http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
				return
			}
			requestedHeaders := strings.Split(r.Header.Get("Access-Control-Request-Headers"), ",")
			for _, header := range requestedHeaders {
				header = strings.TrimSpace(strings.ToLower(header))
				if header != "" && header != "authorization" && header != "content-type" && header != "accept" {
					http.Error(w, "Header not allowed", http.StatusForbidden)
					return
				}
			}
			w.Header().Set("Access-Control-Max-Age", "600")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}
