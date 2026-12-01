package patientdata

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"nakkada-hospital/backend/internal/auth"
	"nakkada-hospital/backend/internal/users"
)

const maxPatientDocument = 15 << 20

type documentHandler struct {
	db  *mongo.Database
	dir string
}
type documentMeta struct {
	ID               bson.ObjectID   `bson:"_id,omitempty" json:"id"`
	Name             string          `bson:"name" json:"name"`
	ContentType      string          `bson:"contentType" json:"contentType"`
	Size             int64           `bson:"size" json:"size"`
	OwnerType        string          `bson:"ownerType" json:"ownerType"`
	OwnerID          string          `bson:"ownerId" json:"ownerId"`
	PatientID        string          `bson:"patientId,omitempty" json:"patientId,omitempty"`
	AssessmentID     string          `bson:"assessmentId,omitempty" json:"assessmentId,omitempty"`
	Category         string          `bson:"category,omitempty" json:"category,omitempty"`
	StorageName      string          `bson:"storageName" json:"-"`
	CreatedAt        time.Time       `bson:"createdAt" json:"createdAt"`
	CreatedByUserID  bson.ObjectID   `bson:"createdByUserId,omitempty" json:"createdByUserId,omitempty"`
	CreatedByName    string          `bson:"createdByName,omitempty" json:"createdByName,omitempty"`
	CreatedByRole    string          `bson:"createdByRole" json:"createdByRole"`
	UpdatedAt        time.Time       `bson:"updatedAt" json:"updatedAt"`
	UpdatedByUserID  bson.ObjectID   `bson:"updatedByUserId,omitempty" json:"updatedByUserId,omitempty"`
	UpdatedByName    string          `bson:"updatedByName,omitempty" json:"updatedByName,omitempty"`
	UpdatedByRole    string          `bson:"updatedByRole" json:"updatedByRole"`
	EditorUserIDs    []bson.ObjectID `bson:"editorUserIds" json:"editorUserIds"`
	ActivityLog      []bson.M        `bson:"activityLog,omitempty" json:"-"`
	LegacyFileID     string          `bson:"legacyFileId,omitempty" json:"-"`
	HistoricalImport bool            `bson:"historicalImport,omitempty" json:"-"`
}

func (h *Handler) RegisterDocuments(mux *http.ServeMux, protect func(string, http.Handler) http.Handler, dir string) {
	d := &documentHandler{db: h.db, dir: dir}
	mux.Handle("POST /api/patient-documents", protect("documents.upload", http.HandlerFunc(d.upload)))
	mux.Handle("GET /api/patient-documents", protect("documents.view", http.HandlerFunc(d.list)))
	mux.Handle("GET /api/patient-documents/{id}", protect("documents.view", http.HandlerFunc(d.download)))
	mux.Handle("PATCH /api/patient-documents/{id}", protect("documents.edit", http.HandlerFunc(d.updateMetadata)))
	mux.Handle("DELETE /api/patient-documents/{id}", protect("documents.delete", http.HandlerFunc(d.remove)))
}
func (d *documentHandler) upload(w http.ResponseWriter, r *http.Request) {
	u, ok := auth.CurrentUser(r.Context())
	if !ok {
		writeError(w, 401, "Authentication required")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxPatientDocument+(1<<20))
	if err := r.ParseMultipartForm(maxPatientDocument); err != nil {
		writeError(w, 400, "Upload exceeds the allowed size or is invalid")
		return
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()
	f, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, 400, "Choose a file to upload")
		return
	}
	defer f.Close()
	if header.Size <= 0 || header.Size > maxPatientDocument {
		writeError(w, 400, "File must be smaller than 15 MB")
		return
	}
	data, err := io.ReadAll(io.LimitReader(f, maxPatientDocument+1))
	if err != nil || len(data) > maxPatientDocument {
		writeError(w, 400, "File must be smaller than 15 MB")
		return
	}
	contentType := http.DetectContentType(data)
	if len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
		contentType = "image/webp"
	}
	ext := map[string]string{"application/pdf": ".pdf", "image/jpeg": ".jpg", "image/png": ".png", "image/webp": ".webp"}[contentType]
	if ext == "" {
		writeError(w, 400, "Supported documents are PDF, JPG, PNG or WEBP")
		return
	}
	ownerType := strings.TrimSpace(r.FormValue("ownerType"))
	ownerID := strings.TrimSpace(r.FormValue("ownerId"))
	patientID := strings.TrimSpace(r.FormValue("patientId"))
	category := strings.TrimSpace(r.FormValue("category"))
	legacyID := strings.TrimSpace(r.FormValue("legacyFileId"))
	historical := r.FormValue("historicalImport") == "true"
	if historical && u.Role != users.RoleAdmin {
		writeError(w, http.StatusForbidden, "Only an administrator can import historical files")
		return
	}
	if (ownerType != "patient" && ownerType != "assessment") || ownerID == "" || len(ownerID) > 128 {
		writeError(w, 400, "Document must be linked to a patient or assessment")
		return
	}
	if category != "" && category != "LAB_REPORT" && category != "MEDICINE_PRESCRIPTION" {
		writeError(w, http.StatusBadRequest, "Invalid medical document category")
		return
	}
	assessmentID := ""
	if ownerType == "patient" {
		patientID = ownerID
		if !historical {
			exists, lookupErr := d.db.Collection("patients").CountDocuments(r.Context(), bson.M{"patientId": ownerID})
			if lookupErr != nil || exists == 0 {
				writeError(w, http.StatusBadRequest, "Linked patient record was not found")
				return
			}
		}
	} else {
		assessmentID = ownerID
		var assessment struct {
			PatientID string `bson:"patientId"`
		}
		lookupErr := d.db.Collection("initial_assessments").FindOne(r.Context(), bson.M{"assessmentId": ownerID}).Decode(&assessment)
		if !historical && lookupErr != nil {
			writeError(w, http.StatusBadRequest, "Linked assessment record was not found")
			return
		}
		if lookupErr == nil {
			if patientID != "" && patientID != assessment.PatientID {
				writeError(w, http.StatusBadRequest, "Assessment does not belong to the selected patient")
				return
			}
			patientID = assessment.PatientID
		}
		if !historical && patientID == "" {
			writeError(w, http.StatusBadRequest, "Assessment must be linked to a patient")
			return
		}
	}
	if historical && legacyID == "" {
		writeError(w, http.StatusBadRequest, "Legacy file identifier is required")
		return
	}
	if historical {
		var previous documentMeta
		if err := d.db.Collection("patient_documents").FindOne(r.Context(), bson.M{"legacyFileId": legacyID}).Decode(&previous); err == nil {
			writeJSON(w, http.StatusOK, previous)
			return
		} else if !errors.Is(err, mongo.ErrNoDocuments) {
			writeError(w, http.StatusServiceUnavailable, "Could not check existing imported file")
			return
		}
	}
	if err := os.MkdirAll(d.dir, 0700); err != nil {
		writeError(w, 500, "Document storage is unavailable")
		return
	}
	random := make([]byte, 24)
	if _, err := rand.Read(random); err != nil {
		writeError(w, 500, "Could not create document")
		return
	}
	storage := hex.EncodeToString(random) + ext
	path := filepath.Join(d.dir, storage)
	if err := os.WriteFile(path, data, 0600); err != nil {
		writeError(w, 500, "Could not store document")
		return
	}
	name := filepath.Base(strings.ReplaceAll(header.Filename, "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return -1
		}
		return r
	}, name)
	if len(name) > 180 {
		name = name[len(name)-180:]
	}
	now := time.Now().UTC()
	meta := documentMeta{Name: name, ContentType: contentType, Size: int64(len(data)), OwnerType: ownerType, OwnerID: ownerID, PatientID: patientID, AssessmentID: assessmentID, Category: category, StorageName: storage, CreatedAt: now, CreatedByUserID: u.ID, CreatedByName: u.Name, CreatedByRole: u.Role, UpdatedAt: now, UpdatedByUserID: u.ID, UpdatedByName: u.Name, UpdatedByRole: u.Role, EditorUserIDs: []bson.ObjectID{u.ID}, ActivityLog: []bson.M{{"userId": u.ID, "name": u.Name, "role": u.Role, "at": now, "action": "created"}}, LegacyFileID: legacyID, HistoricalImport: historical}
	if historical {
		meta.CreatedByUserID = bson.ObjectID{}
		meta.CreatedByName = ""
		meta.CreatedByRole = "HISTORICAL_IMPORT"
		meta.UpdatedByUserID = bson.ObjectID{}
		meta.UpdatedByName = ""
		meta.UpdatedByRole = "HISTORICAL_IMPORT"
		meta.EditorUserIDs = nil
		meta.ActivityLog = nil
		if oldTime, parseErr := time.Parse(time.RFC3339Nano, r.FormValue("savedAt")); parseErr == nil {
			meta.CreatedAt = oldTime.UTC()
			meta.UpdatedAt = meta.CreatedAt
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	res, err := d.db.Collection("patient_documents").InsertOne(ctx, meta)
	if err != nil {
		_ = os.Remove(path)
		writeError(w, 500, "Could not save document metadata")
		return
	}
	meta.ID = res.InsertedID.(bson.ObjectID)
	writeJSON(w, 201, meta)
}
func (d *documentHandler) list(w http.ResponseWriter, r *http.Request) {
	filter := bson.M{}
	if owner := strings.TrimSpace(r.URL.Query().Get("ownerId")); owner != "" {
		filter["ownerId"] = owner
	}
	if ownerType := strings.TrimSpace(r.URL.Query().Get("ownerType")); ownerType != "" {
		if ownerType != "patient" && ownerType != "assessment" {
			writeError(w, http.StatusBadRequest, "Invalid document owner type")
			return
		}
		filter["ownerType"] = ownerType
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	cur, err := d.db.Collection("patient_documents").Find(ctx, filter)
	if err != nil {
		writeError(w, 500, "Could not retrieve documents")
		return
	}
	defer cur.Close(ctx)
	rows := []documentMeta{}
	if err := cur.All(ctx, &rows); err != nil {
		writeError(w, 500, "Could not retrieve documents")
		return
	}
	writeJSON(w, 200, bson.M{"items": rows})
}
func (d *documentHandler) updateMetadata(w http.ResponseWriter, r *http.Request) {
	u, ok := auth.CurrentUser(r.Context())
	if !ok {
		writeError(w, 401, "Authentication required")
		return
	}
	var input struct {
		Name string `json:"name"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		writeError(w, 400, "Invalid document metadata")
		return
	}
	input.Name = strings.TrimSpace(filepath.Base(strings.ReplaceAll(input.Name, "\\", "/")))
	if input.Name == "" || len(input.Name) > 180 || strings.ContainsAny(input.Name, "\r\n\x00") {
		writeError(w, 400, "Document name must be 1 to 180 characters")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	var current bson.M
	if err := d.db.Collection("patient_documents").FindOne(ctx, documentIDFilter(r.PathValue("id"))).Decode(&current); err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			writeError(w, 404, "Document not found")
		} else {
			writeError(w, 500, "Could not load document metadata")
		}
		return
	}
	if current["name"] == input.Name {
		writeJSON(w, 200, bson.M{"updated": false, "name": input.Name})
		return
	}
	now := time.Now().UTC()
	activity := bson.M{"userId": u.ID, "name": u.Name, "role": u.Role, "at": now, "action": "updated", "changedFields": bson.A{"name"}}
	res, err := d.db.Collection("patient_documents").UpdateOne(ctx, documentIDFilter(r.PathValue("id")), bson.M{"$set": bson.M{"name": input.Name, "updatedAt": now, "updatedByUserId": u.ID, "updatedByName": u.Name, "updatedByRole": u.Role}, "$addToSet": bson.M{"editorUserIds": u.ID}, "$push": bson.M{"activityLog": bson.M{"$each": bson.A{activity}, "$slice": -200}}})
	if err != nil {
		writeError(w, 500, "Could not update document metadata")
		return
	}
	if res.MatchedCount == 0 {
		writeError(w, 404, "Document not found")
		return
	}
	writeJSON(w, 200, bson.M{"updated": true, "name": input.Name})
}
func (d *documentHandler) download(w http.ResponseWriter, r *http.Request) {
	filter := documentIDFilter(r.PathValue("id"))
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	var meta documentMeta
	if err := d.db.Collection("patient_documents").FindOne(ctx, filter).Decode(&meta); err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			writeError(w, 404, "Document not found")
		} else {
			writeError(w, 500, "Could not retrieve document")
		}
		return
	}
	if filepath.Base(meta.StorageName) != meta.StorageName {
		writeError(w, 404, "Document not found")
		return
	}
	path := filepath.Join(d.dir, meta.StorageName)
	f, err := os.Open(path)
	if err != nil {
		writeError(w, 404, "Document file is unavailable")
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", meta.ContentType)
	contentDisposition := mime.FormatMediaType("inline", map[string]string{"filename": filepath.Base(meta.Name)})
	w.Header().Set("Content-Disposition", contentDisposition)
	w.Header().Set("X-File-Name", meta.Name)
	w.Header().Set("Access-Control-Expose-Headers", "X-File-Name")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = io.Copy(w, f)
}
func (d *documentHandler) remove(w http.ResponseWriter, r *http.Request) {
	filter := documentIDFilter(r.PathValue("id"))
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	var meta documentMeta
	if err := d.db.Collection("patient_documents").FindOne(ctx, filter).Decode(&meta); err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			writeError(w, 404, "Document not found")
		} else {
			writeError(w, 500, "Could not delete document")
		}
		return
	}
	res, err := d.db.Collection("patient_documents").DeleteOne(ctx, filter)
	if err != nil || res.DeletedCount != 1 {
		writeError(w, 500, "Could not delete document")
		return
	}
	if filepath.Base(meta.StorageName) == meta.StorageName {
		_ = os.Remove(filepath.Join(d.dir, meta.StorageName))
	}
	w.WriteHeader(http.StatusNoContent)
}

func documentIDFilter(value string) bson.M {
	if id, err := bson.ObjectIDFromHex(value); err == nil {
		return bson.M{"_id": id}
	}
	return bson.M{"legacyFileId": value}
}
