package auth

import (
	"errors"
	"net/http"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"nakkada-hospital/backend/internal/users"
)

func (h *Handlers) ListDoctors(w http.ResponseWriter, r *http.Request) {
	doctors, err := h.service.ListActiveDoctors(r.Context())
	if err != nil {
		writeAuthError(w, http.StatusServiceUnavailable, "Doctor list is unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"doctors": doctors})
}

func (h *Handlers) ListUsers(w http.ResponseWriter, r *http.Request) {
	result, err := h.service.ListManagedUsers(r.Context(), r.URL.Query().Get("q"), r.URL.Query().Get("role"), r.URL.Query().Get("status"))
	if err != nil {
		if strings.Contains(err.Error(), "unsupported") {
			writeAuthError(w, http.StatusBadRequest, "Invalid user filter")
		} else {
			writeAuthError(w, http.StatusServiceUnavailable, "User list is unavailable")
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": result})
}

func (h *Handlers) CreateUser(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Name        string `json:"name"`
		Email       string `json:"email"`
		EmployeeID  string `json:"employeeId"`
		PhoneNumber string `json:"phoneNumber"`
		Designation string `json:"designation"`
		Department  string `json:"department"`
		Role        string `json:"role"`
		Status      string `json:"status"`
		Password    string `json:"password"`
	}
	if !decodeJSON(w, r, &request) {
		return
	}
	if request.Status == "" {
		request.Status = users.StatusActive
	}
	email, err := normalizeEmail(request.Email)
	if err != nil {
		writeAuthError(w, http.StatusBadRequest, "A valid email address is required")
		return
	}
	user := users.User{
		Name: request.Name, Email: email, EmployeeID: request.EmployeeID,
		PhoneNumber: request.PhoneNumber, Designation: request.Designation,
		Department: request.Department, Role: request.Role, Status: request.Status,
	}
	if err := validateManagedUser(user, request.Password); err != nil {
		writeAuthError(w, http.StatusBadRequest, "User details, role, status, or password are invalid")
		return
	}
	created, err := h.service.CreateManagedUser(r.Context(), user, request.Password)
	if err != nil {
		if mongo.IsDuplicateKeyError(err) {
			writeAuthError(w, http.StatusConflict, "Email address or employee ID is already in use")
		} else {
			writeAuthError(w, http.StatusServiceUnavailable, "Could not create user")
		}
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"user": users.Public(created)})
}

func (h *Handlers) GetUser(w http.ResponseWriter, r *http.Request) {
	id, ok := parseManagedUserID(w, r)
	if !ok {
		return
	}
	user, err := h.service.ManagedUser(r.Context(), id)
	if errors.Is(err, mongo.ErrNoDocuments) {
		writeAuthError(w, http.StatusNotFound, "User not found")
		return
	}
	if err != nil {
		writeAuthError(w, http.StatusServiceUnavailable, "User details are unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": users.Public(user)})
}

func (h *Handlers) UpdateUser(w http.ResponseWriter, r *http.Request) {
	id, ok := parseManagedUserID(w, r)
	if !ok {
		return
	}
	actor, ok := userFromContext(r.Context())
	if !ok {
		writeAuthError(w, http.StatusUnauthorized, "Authentication required")
		return
	}
	var patch ManagedUserUpdate
	if !decodeJSON(w, r, &patch) {
		return
	}
	updated, err := h.service.UpdateManagedUser(r.Context(), id, actor.ID, patch)
	if errors.Is(err, mongo.ErrNoDocuments) {
		writeAuthError(w, http.StatusNotFound, "User not found")
		return
	}
	if err != nil {
		if mongo.IsDuplicateKeyError(err) {
			writeAuthError(w, http.StatusConflict, "Email address or employee ID is already in use")
		} else if strings.Contains(err.Error(), "cannot change your own role") {
			writeAuthError(w, http.StatusConflict, "You cannot change your own role")
		} else if strings.Contains(err.Error(), "invalid") || strings.Contains(err.Error(), "unsupported") {
			writeAuthError(w, http.StatusBadRequest, "One or more user fields are invalid")
		} else {
			writeAuthError(w, http.StatusServiceUnavailable, "User update is unavailable")
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": users.Public(updated)})
}

func (h *Handlers) SetUserStatus(w http.ResponseWriter, r *http.Request) {
	id, ok := parseManagedUserID(w, r)
	if !ok {
		return
	}
	actor, ok := userFromContext(r.Context())
	if !ok {
		writeAuthError(w, http.StatusUnauthorized, "Authentication required")
		return
	}
	var request struct {
		Status string `json:"status"`
	}
	if !decodeJSON(w, r, &request) {
		return
	}
	updated, err := h.service.SetManagedUserStatus(r.Context(), id, actor.ID, request.Status)
	if errors.Is(err, mongo.ErrNoDocuments) {
		writeAuthError(w, http.StatusNotFound, "User not found")
		return
	}
	if err != nil {
		if strings.Contains(err.Error(), "cannot deactivate") {
			writeAuthError(w, http.StatusConflict, "You cannot deactivate your own account")
		} else if strings.Contains(err.Error(), "unsupported") {
			writeAuthError(w, http.StatusBadRequest, "Invalid account status")
		} else {
			writeAuthError(w, http.StatusServiceUnavailable, "Account status could not be changed")
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": users.Public(updated)})
}

func (h *Handlers) ResetUserPassword(w http.ResponseWriter, r *http.Request) {
	id, ok := parseManagedUserID(w, r)
	if !ok {
		return
	}
	err := h.service.RequestManagedUserPasswordReset(r.Context(), id)
	switch {
	case errors.Is(err, mongo.ErrNoDocuments):
		writeAuthError(w, http.StatusNotFound, "User not found")
	case errors.Is(err, ErrPasswordRecoveryDisabled):
		writeAuthError(w, http.StatusServiceUnavailable, "Password reset email is not configured")
	case err != nil && strings.Contains(err.Error(), "inactive"):
		writeAuthError(w, http.StatusConflict, "Activate this account before sending a reset link")
	case err != nil:
		writeAuthError(w, http.StatusServiceUnavailable, "Password reset could not be initiated")
	default:
		writeJSON(w, http.StatusAccepted, map[string]string{"message": "Password reset instructions have been sent to the user."})
	}
}

func (h *Handlers) ListRoles(w http.ResponseWriter, r *http.Request) {
	roles, err := h.service.ListRoleInfo(r.Context())
	if err != nil {
		writeAuthError(w, http.StatusServiceUnavailable, "Role permissions are unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"roles": roles, "permissionKeys": SupportedPermissionKeys()})
}

func (h *Handlers) GetRolePermissions(w http.ResponseWriter, r *http.Request) {
	role := r.PathValue("role")
	if !SupportedRole(role) {
		writeAuthError(w, http.StatusNotFound, "Role not found")
		return
	}
	info, err := h.service.RoleInfo(r.Context(), role)
	if err != nil {
		writeAuthError(w, http.StatusServiceUnavailable, "Role permissions are unavailable")
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (h *Handlers) UpdateRolePermissions(w http.ResponseWriter, r *http.Request) {
	role := r.PathValue("role")
	if role != RoleDoctor && role != RoleClinicalDocumentationAssistant {
		if role == RoleAdmin {
			writeAuthError(w, http.StatusForbidden, "Administrator permissions are fixed")
		} else {
			writeAuthError(w, http.StatusNotFound, "Role not found")
		}
		return
	}
	var request struct {
		Permissions []string `json:"permissions"`
	}
	if !decodeJSON(w, r, &request) {
		return
	}
	if err := h.service.SaveRolePermissions(r.Context(), role, request.Permissions); err != nil {
		if strings.Contains(err.Error(), "unsupported") || strings.Contains(err.Error(), "duplicate") || strings.Contains(err.Error(), "reserved") || strings.Contains(err.Error(), "fixed") {
			writeAuthError(w, http.StatusBadRequest, "Unsupported permission selection")
		} else {
			writeAuthError(w, http.StatusServiceUnavailable, "Permissions could not be saved")
		}
		return
	}
	info, err := h.service.RoleInfo(r.Context(), role)
	if err != nil {
		writeAuthError(w, http.StatusServiceUnavailable, "Role permissions could not be reloaded")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"message": "Permissions saved", "role": info})
}

func parseManagedUserID(w http.ResponseWriter, r *http.Request) (bson.ObjectID, bool) {
	id, err := bson.ObjectIDFromHex(r.PathValue("id"))
	if err != nil {
		writeAuthError(w, http.StatusBadRequest, "Invalid user ID")
		return bson.NilObjectID, false
	}
	return id, true
}
