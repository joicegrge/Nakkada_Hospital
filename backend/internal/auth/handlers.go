package auth

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"nakkada-hospital/backend/internal/users"
)

type Handlers struct {
	service      *Service
	loginLimiter *LoginRateLimiter
}

func NewHandlers(service *Service, loginLimiter ...*LoginRateLimiter) *Handlers {
	var limiter *LoginRateLimiter
	if len(loginLimiter) > 0 {
		limiter = loginLimiter[0]
	}
	if limiter == nil {
		limiter = NewLoginRateLimiter(5, 15*time.Minute, nil)
	}
	return &Handlers{service: service, loginLimiter: limiter}
}

func (h *Handlers) Login(w http.ResponseWriter, r *http.Request) {
	ip, retryAfter, allowed := h.loginLimiter.Begin(r)
	if !allowed {
		seconds := int(retryAfter.Seconds())
		if retryAfter%time.Second != 0 {
			seconds++
		}
		if seconds < 1 {
			seconds = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(seconds))
		writeAuthError(w, http.StatusTooManyRequests, "Too many login attempts. Please try again later.")
		return
	}
	failed, succeeded := false, false
	defer func() { h.loginLimiter.Finish(ip, failed, succeeded) }()

	var request struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &request) {
		return
	}
	if strings.TrimSpace(request.Email) == "" || request.Password == "" {
		writeAuthError(w, http.StatusBadRequest, "Email and password are required")
		return
	}
	user, token, err := h.service.Login(r.Context(), request.Email, request.Password)
	if errors.Is(err, ErrInvalidCredentials) {
		failed = true
		writeAuthError(w, http.StatusUnauthorized, "Invalid email or password")
		return
	}
	if err != nil {
		writeAuthError(w, http.StatusServiceUnavailable, "Authentication service unavailable")
		return
	}
	succeeded = true
	writeJSON(w, http.StatusOK, map[string]any{
		"accessToken": token,
		"tokenType":   "Bearer",
		"expiresIn":   int(accessTokenTTL.Seconds()),
		"user":        users.Public(user),
	})
}

func (h *Handlers) Logout(w http.ResponseWriter, r *http.Request) {
	claims, ok := claimsFromContext(r.Context())
	if !ok {
		writeAuthError(w, http.StatusUnauthorized, "Authentication required")
		return
	}
	if err := h.service.Revoke(r.Context(), claims); err != nil {
		writeAuthError(w, http.StatusServiceUnavailable, "Authentication service unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"message": "Signed out"})
}

func (h *Handlers) Me(w http.ResponseWriter, r *http.Request) {
	user, ok := userFromContext(r.Context())
	if !ok {
		writeAuthError(w, http.StatusUnauthorized, "Authentication required")
		return
	}
	permissions, err := h.service.PermissionsForRole(r.Context(), user.Role)
	if err != nil {
		writeAuthError(w, http.StatusServiceUnavailable, "Permissions are unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": users.Public(user), "permissions": permissions})
}

func (h *Handlers) ForgotPassword(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Email string `json:"email"`
	}
	if !decodeJSON(w, r, &request) {
		return
	}
	if strings.TrimSpace(request.Email) == "" {
		writeAuthError(w, http.StatusBadRequest, "A valid email address is required")
		return
	}
	err := h.service.RequestPasswordReset(r.Context(), request.Email)
	if errors.Is(err, ErrPasswordRecoveryDisabled) {
		writeAuthError(w, http.StatusServiceUnavailable, "Password recovery is not configured")
		return
	} else if err != nil {
		// Keep the response identical for existing and unknown accounts.
		log.Printf("password reset request could not be completed")
	}
	writeJSON(w, http.StatusAccepted, map[string]string{
		"message": "If an active account matches that email, password reset instructions will be sent.",
	})
}

func (h *Handlers) ResetPassword(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Token       string `json:"token"`
		NewPassword string `json:"newPassword"`
	}
	if !decodeJSON(w, r, &request) {
		return
	}
	if err := validatePassword(request.NewPassword); err != nil {
		writeAuthError(w, http.StatusBadRequest, "New password must be 12 to 72 bytes")
		return
	}
	if err := h.service.ResetPassword(r.Context(), request.Token, request.NewPassword); err != nil {
		if errors.Is(err, ErrInvalidResetToken) {
			writeAuthError(w, http.StatusBadRequest, "Reset token is invalid or expired")
			return
		}
		writeAuthError(w, http.StatusServiceUnavailable, "Password reset is unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"message": "Password updated"})
}

func decodeJSON(w http.ResponseWriter, r *http.Request, destination any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		writeAuthError(w, http.StatusBadRequest, "Invalid request body")
		return false
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		writeAuthError(w, http.StatusBadRequest, "Invalid request body")
		return false
	}
	return true
}

func writeAuthError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		log.Printf("write authentication response failed")
	}
}
