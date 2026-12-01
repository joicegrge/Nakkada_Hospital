package auth

import (
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"

	"nakkada-hospital/backend/internal/users"
)

const profileRequestLimit = maxProfilePhotoBytes + (64 << 10)

func (h *Handlers) UpdateProfile(w http.ResponseWriter, r *http.Request) {
	user, ok := userFromContext(r.Context())
	if !ok {
		writeAuthError(w, http.StatusUnauthorized, "Authentication required")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, profileRequestLimit)
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeAuthError(w, http.StatusRequestEntityTooLarge, "Profile photo exceeds the 5 MB limit")
		} else {
			writeAuthError(w, http.StatusBadRequest, "Invalid profile update")
		}
		return
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}
	for key := range r.MultipartForm.Value {
		if key != "name" && key != "phoneNumber" && key != "removePhoto" {
			writeAuthError(w, http.StatusBadRequest, "Only name, phone number, and profile photo can be updated")
			return
		}
	}
	for key := range r.MultipartForm.File {
		if key != "photo" || len(r.MultipartForm.File[key]) != 1 {
			writeAuthError(w, http.StatusBadRequest, "Invalid profile photo upload")
			return
		}
	}
	nameValues, nameOK := r.MultipartForm.Value["name"]
	phoneValues, phoneOK := r.MultipartForm.Value["phoneNumber"]
	if !nameOK || len(nameValues) != 1 || !phoneOK || len(phoneValues) != 1 {
		writeAuthError(w, http.StatusBadRequest, "Name and phone number are required")
		return
	}
	name, phoneNumber := strings.TrimSpace(nameValues[0]), strings.TrimSpace(phoneValues[0])
	if err := validateProfileDetails(name, phoneNumber); err != nil {
		writeAuthError(w, http.StatusBadRequest, "Name or phone number is invalid")
		return
	}

	removePhoto := false
	if values, exists := r.MultipartForm.Value["removePhoto"]; exists {
		if len(values) != 1 || (values[0] != "true" && values[0] != "false") {
			writeAuthError(w, http.StatusBadRequest, "Invalid photo removal value")
			return
		}
		removePhoto = values[0] == "true"
	}
	fileHeaders := r.MultipartForm.File["photo"]
	if removePhoto && len(fileHeaders) != 0 {
		writeAuthError(w, http.StatusBadRequest, "Upload a photo or remove the current photo, not both")
		return
	}
	var photo []byte
	replacePhoto := len(fileHeaders) == 1
	if replacePhoto {
		file, err := fileHeaders[0].Open()
		if err != nil {
			writeAuthError(w, http.StatusBadRequest, "Could not read the profile photo")
			return
		}
		photo, err = io.ReadAll(io.LimitReader(file, maxProfilePhotoBytes+1))
		_ = file.Close()
		if err != nil || len(photo) == 0 || len(photo) > maxProfilePhotoBytes {
			writeAuthError(w, http.StatusBadRequest, "Profile photo must be no larger than 5 MB")
			return
		}
		if profilePhotoExtension(photo) == "" {
			writeAuthError(w, http.StatusBadRequest, "Profile photo must be JPEG, PNG, or WebP")
			return
		}
	}

	updated, err := h.service.UpdateProfile(r.Context(), user.ID, name, phoneNumber, photo, replacePhoto, removePhoto)
	if err != nil {
		writeAuthError(w, http.StatusServiceUnavailable, "Profile update is unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": users.Public(updated)})
}

func (h *Handlers) ProfilePhoto(w http.ResponseWriter, r *http.Request) {
	user, ok := userFromContext(r.Context())
	if !ok {
		writeAuthError(w, http.StatusUnauthorized, "Authentication required")
		return
	}
	if user.ProfilePhotoKey == "" {
		http.NotFound(w, r)
		return
	}
	file, err := h.service.OpenProfilePhoto(user.ProfilePhotoKey)
	if err != nil {
		writeAuthError(w, http.StatusNotFound, "Profile photo not found")
		return
	}
	defer file.Close()
	extension := strings.ToLower(filepath.Ext(user.ProfilePhotoKey))
	contentTypes := map[string]string{".jpg": "image/jpeg", ".png": "image/png", ".webp": "image/webp"}
	contentType, ok := contentTypes[extension]
	if !ok {
		writeAuthError(w, http.StatusNotFound, "Profile photo not found")
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = io.Copy(w, file)
}
