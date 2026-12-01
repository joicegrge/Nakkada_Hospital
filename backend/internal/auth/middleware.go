package auth

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"nakkada-hospital/backend/internal/users"
)

type contextKey string

const (
	claimsContextKey contextKey = "authClaims"
	userContextKey   contextKey = "authUser"
)

func RequireAuth(service *Service, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Fields(r.Header.Get("Authorization"))
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
			writeAuthError(w, http.StatusUnauthorized, "Authentication required")
			return
		}
		claims, err := service.ParseToken(parts[1])
		if err != nil {
			writeAuthError(w, http.StatusUnauthorized, "Invalid or expired access token")
			return
		}
		revoked, err := service.IsRevoked(r.Context(), claims)
		if err != nil {
			writeAuthError(w, http.StatusServiceUnavailable, "Authentication service unavailable")
			return
		}
		if revoked {
			writeAuthError(w, http.StatusUnauthorized, "Invalid or expired access token")
			return
		}
		id, err := bson.ObjectIDFromHex(claims.Subject)
		if err != nil {
			writeAuthError(w, http.StatusUnauthorized, "Invalid or expired access token")
			return
		}
		user, err := service.UserByID(r.Context(), id)
		if err != nil {
			if errors.Is(err, mongo.ErrNoDocuments) {
				writeAuthError(w, http.StatusUnauthorized, "Invalid or expired access token")
			} else {
				writeAuthError(w, http.StatusServiceUnavailable, "Authentication service unavailable")
			}
			return
		}
		if user.Status != users.StatusActive || user.TokenVersion != claims.TokenVersion {
			writeAuthError(w, http.StatusUnauthorized, "Invalid or expired access token")
			return
		}
		ctx := context.WithValue(r.Context(), claimsContextKey, claims)
		ctx = context.WithValue(ctx, userContextKey, user)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// RequireRole authorizes based on the active user loaded from MongoDB by
// RequireAuth, never on a client-provided role or an unchecked JWT role claim.
func RequireRole(role string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, ok := r.Context().Value(userContextKey).(users.User)
		if !ok {
			writeAuthError(w, http.StatusUnauthorized, "Authentication required")
			return
		}
		if user.Role != role {
			writeAuthError(w, http.StatusForbidden, "Access denied")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequirePermission evaluates the user's current MongoDB role permissions for
// every request, so role permission edits take effect immediately.
func RequirePermission(service *Service, permission string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, ok := r.Context().Value(userContextKey).(users.User)
		if !ok {
			writeAuthError(w, http.StatusUnauthorized, "Authentication required")
			return
		}
		allowed, err := service.HasPermission(r.Context(), user.Role, permission)
		if err != nil {
			writeAuthError(w, http.StatusServiceUnavailable, "Permission service unavailable")
			return
		}
		if !allowed {
			writeAuthError(w, http.StatusForbidden, "Permission denied")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func claimsFromContext(ctx context.Context) (*Claims, bool) {
	claims, ok := ctx.Value(claimsContextKey).(*Claims)
	return claims, ok
}

func userFromContext(ctx context.Context) (users.User, bool) {
	user, ok := ctx.Value(userContextKey).(users.User)
	return user, ok
}

// CurrentUser returns the active user that RequireAuth loaded from MongoDB.
// Handlers use this identity for audit attribution; request bodies are never
// trusted for creator or editor identity.
func CurrentUser(ctx context.Context) (users.User, bool) { return userFromContext(ctx) }
