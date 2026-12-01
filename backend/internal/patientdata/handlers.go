// Package patientdata provides authenticated MongoDB persistence for clinical
// records. The frontend's legacy identifiers are retained as stable keys.
package patientdata

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"nakkada-hospital/backend/internal/auth"
	"nakkada-hospital/backend/internal/users"
)

type Handler struct {
	db              *mongo.Database
	documentDir     string
	loadPermissions func(context.Context, string) ([]string, error)
}

type entity struct{ collection, idField string }

var entities = map[string]entity{
	"patients": {"patients", "patientId"}, "covers": {"file_covers", "coverId"},
	"assessments": {"initial_assessments", "assessmentId"}, "mse": {"mse_records", "mseId"},
	"admissions": {"inpatient_records", "id"}, "reports": {"reports", "reportId"},
	"tickets": {"op_tickets", "id"}, "beds": {"ward_beds", "id"}, "bed-log": {"bed_log", "id"},
}
var permissions = map[string]string{
	"patients": "op_registration", "covers": "op_registration", "tickets": "op_registration",
	"assessments": "initial_assessment", "mse": "mse", "admissions": "inpatient_care",
	"beds": "inpatient_care", "bed-log": "inpatient_care", "reports": "reports",
}
var systemFields = map[string]bool{
	"_id": true, "createdAt": true, "updatedAt": true, "createdByUserId": true, "createdByName": true,
	"createdByRole": true, "updatedByUserId": true, "updatedByName": true, "updatedByRole": true,
	"editorUserIds": true, "historicalImport": true,
	"createdBy": true, "updatedBy": true,
	"activityLog": true, "editLog": true,
}

func New(db *mongo.Database, documentDir string) *Handler {
	return &Handler{db: db, documentDir: documentDir}
}

func (h *Handler) SetPermissionLoader(load func(context.Context, string) ([]string, error)) {
	h.loadPermissions = load
}

// Initialize installs unique identifiers and patient search indexes without
// modifying or removing any existing records.
func (h *Handler) Initialize(ctx context.Context) error {
	if _, err := h.db.Collection("patient_documents").Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "ownerId", Value: 1}, {Key: "createdAt", Value: -1}}},
		{Keys: bson.D{{Key: "createdByUserId", Value: 1}}},
		{Keys: bson.D{{Key: "legacyFileId", Value: 1}}, Options: options.Index().SetUnique(true).SetSparse(true)},
	}); err != nil {
		return fmt.Errorf("initialize document indexes: %w", err)
	}
	for key, def := range entities {
		indexes := []mongo.IndexModel{
			{Keys: bson.D{{Key: def.idField, Value: 1}}, Options: options.Index().SetUnique(true).SetSparse(true)},
			{Keys: bson.D{{Key: "createdByUserId", Value: 1}}},
			{Keys: bson.D{{Key: "editorUserIds", Value: 1}}},
			{Keys: bson.D{{Key: "activityLog.userId", Value: 1}, {Key: "activityLog.at", Value: -1}}},
		}
		if _, err := h.db.Collection(def.collection).Indexes().CreateMany(ctx, indexes); err != nil {
			return fmt.Errorf("initialize %s indexes: %w", key, err)
		}
	}
	for _, collection := range []string{"file_covers", "initial_assessments", "mse_records", "op_tickets"} {
		if _, err := h.db.Collection(collection).Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{Key: "patientId", Value: 1}, {Key: "createdAt", Value: -1}}}); err != nil {
			return fmt.Errorf("initialize %s report lookup index: %w", collection, err)
		}
	}
	if _, err := h.db.Collection("inpatient_records").Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "patientId", Value: 1}, {Key: "createdAt", Value: -1}}},
		{Keys: bson.D{{Key: "dischargedAt", Value: 1}, {Key: "patientId", Value: 1}}},
	}); err != nil {
		return fmt.Errorf("initialize inpatient report lookup indexes: %w", err)
	}
	if _, err := h.db.Collection("patients").Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{Key: "savedAt", Value: -1}, {Key: "createdAt", Value: -1}, {Key: "_id", Value: -1}}}); err != nil {
		return fmt.Errorf("initialize patient report sort index: %w", err)
	}
	_, err := h.db.Collection("patients").Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{Key: "patientName", Value: "text"}, {Key: "fileNumber", Value: 1}}})
	if err != nil {
		return err
	}
	_, err = h.db.Collection("patients").Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{Key: "fileNumber", Value: 1}}, Options: options.Index().SetUnique(true).SetPartialFilterExpression(bson.M{"fileNumber": bson.M{"$type": "string", "$gt": ""}}),
	})
	return err
}

func (h *Handler) Register(mux *http.ServeMux, protect func(string, http.Handler) http.Handler) {
	mux.Handle("GET /api/dashboard/stats", protect("dashboard.statistics", http.HandlerFunc(h.dashboardStats)))
	for key := range entities {
		name := key
		mux.Handle("GET /api/data/"+name, protect(permissions[name]+".view", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.list(w, r, name) })))
		mux.Handle("POST /api/data/"+name, protect(permissions[name]+".create", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.create(w, r, name) })))
		mux.Handle("GET /api/data/"+name+"/{id}", protect(permissions[name]+".view", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.get(w, r, name) })))
		mux.Handle("PATCH /api/data/"+name+"/{id}", protect(permissions[name]+".edit", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.update(w, r, name) })))
		if name == "patients" {
			mux.Handle("DELETE /api/data/patients/{id}", protect("op_registration.delete", http.HandlerFunc(h.deletePatient)))
		} else {
			mux.Handle("DELETE /api/data/"+name+"/{id}", protect(permissions[name]+".delete", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.remove(w, r, name) })))
		}
	}
	// The batch import is explicitly administrator-only and marks imported rows
	// as historical; it never credits the importing administrator as creator.
	mux.Handle("POST /api/admin/patient-data/import", protect("administration.manage_users", http.HandlerFunc(h.importHistorical)))
}

func (h *Handler) deletePatient(w http.ResponseWriter, r *http.Request) {
	patientID := r.PathValue("id")
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	var patient bson.M
	if err := h.db.Collection("patients").FindOne(ctx, bson.M{"patientId": patientID}).Decode(&patient); err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			writeError(w, 404, "Patient not found")
		} else {
			writeError(w, 500, "Could not load patient record")
		}
		return
	}
	fileNumber := asString(patient["fileNumber"])
	session, err := h.db.Client().StartSession()
	if err != nil {
		writeError(w, 503, "Could not start safe patient deletion")
		return
	}
	defer session.EndSession(ctx)
	files := make([]string, 0)
	_, err = session.WithTransaction(ctx, func(tx context.Context) (any, error) {
		var assessments []bson.M
		cur, e := h.db.Collection("initial_assessments").Find(tx, bson.M{"patientId": patientID}, options.Find().SetProjection(bson.M{"assessmentId": 1}))
		if e != nil {
			return nil, e
		}
		if e = cur.All(tx, &assessments); e != nil {
			cur.Close(tx)
			return nil, e
		}
		cur.Close(tx)
		owners := bson.A{bson.M{"ownerType": "patient", "ownerId": patientID}}
		assessmentIDs := make([]string, 0, len(assessments))
		for _, a := range assessments {
			if id := asString(a["assessmentId"]); id != "" {
				assessmentIDs = append(assessmentIDs, id)
			}
		}
		if len(assessmentIDs) > 0 {
			owners = append(owners, bson.M{"ownerType": "assessment", "ownerId": bson.M{"$in": assessmentIDs}})
		}
		docs, e := h.db.Collection("patient_documents").Find(tx, bson.M{"$or": owners}, options.Find().SetProjection(bson.M{"storageName": 1}))
		if e != nil {
			return nil, e
		}
		var docRows []bson.M
		if e = docs.All(tx, &docRows); e != nil {
			docs.Close(tx)
			return nil, e
		}
		docs.Close(tx)
		for _, row := range docRows {
			if name := asString(row["storageName"]); name != "" && filepath.Base(name) == name {
				files = append(files, name)
			}
		}
		coverFilter := bson.M{"patientId": patientID}
		if fileNumber != "" {
			coverFilter = bson.M{"$or": bson.A{bson.M{"patientId": patientID}, bson.M{"patientId": bson.M{"$exists": false}, "fileNumber": fileNumber}}}
		}
		deletes := []struct {
			collection string
			filter     bson.M
		}{{"file_covers", coverFilter}, {"initial_assessments", bson.M{"patientId": patientID}}, {"mse_records", bson.M{"patientId": patientID}}, {"reports", bson.M{"patientId": patientID}}, {"op_tickets", bson.M{"patientId": patientID}}, {"inpatient_records", bson.M{"patientId": patientID}}, {"ward_beds", bson.M{"patientId": patientID}}, {"bed_log", bson.M{"patientId": patientID}}, {"patient_documents", bson.M{"$or": owners}}}
		for _, item := range deletes {
			if _, e = h.db.Collection(item.collection).DeleteMany(tx, item.filter); e != nil {
				return nil, e
			}
		}
		_, e = h.db.Collection("patients").DeleteOne(tx, bson.M{"patientId": patientID})
		return nil, e
	})
	if err != nil {
		writeError(w, 500, "Patient and linked records were not deleted")
		return
	}
	for _, name := range files {
		_ = os.Remove(filepath.Join(h.documentDir, name))
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) dashboardStats(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.CurrentUser(r.Context())
	if !ok {
		writeError(w, 401, "Authentication required")
		return
	}
	from, fromErr := time.Parse(time.RFC3339, r.URL.Query().Get("from"))
	to, toErr := time.Parse(time.RFC3339, r.URL.Query().Get("to"))
	period := fromErr == nil && toErr == nil && to.After(from)
	filter := bson.M{}
	if period {
		bounds := bson.M{"$gte": from, "$lt": to}
		choices := bson.A{bson.M{"createdAt": bounds}, bson.M{"activityLog.at": bounds}}
		if user.Role != users.RoleAdmin {
			choices = bson.A{bson.M{"createdByUserId": user.ID, "createdAt": bounds}, bson.M{"updatedByUserId": user.ID, "updatedAt": bounds}, bson.M{"activityLog": bson.M{"$elemMatch": bson.M{"userId": user.ID, "at": bounds}}}}
		}
		filter["$or"] = choices
	} else if user.Role != users.RoleAdmin {
		filter["$or"] = bson.A{bson.M{"createdByUserId": user.ID}, bson.M{"editorUserIds": user.ID}}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	categories := []struct{ key, collection string }{{"patients", "patients"}, {"opRegistrations", "op_tickets"}, {"initialAssessments", "initial_assessments"}, {"mseRecords", "mse_records"}, {"inpatientRecords", "inpatient_records"}, {"reports", "reports"}}
	counts := bson.M{}
	patientIDs := map[string]struct{}{}
	recent := make([]bson.M, 0, 30)
	for _, category := range categories {
		count, err := h.db.Collection(category.collection).CountDocuments(ctx, filter)
		if err != nil {
			writeError(w, 503, "Dashboard data is unavailable")
			return
		}
		counts[category.key] = count
		cur, err := h.db.Collection(category.collection).Find(ctx, filter, options.Find().SetProjection(bson.M{"patientId": 1, "patientName": 1, "updatedAt": 1, "createdAt": 1, "assessmentId": 1, "id": 1}).SetSort(bson.D{{Key: "updatedAt", Value: -1}, {Key: "createdAt", Value: -1}}).SetLimit(5))
		if err != nil {
			writeError(w, 503, "Dashboard data is unavailable")
			return
		}
		var rows []bson.M
		if err = cur.All(ctx, &rows); err != nil {
			cur.Close(ctx)
			writeError(w, 503, "Dashboard data is unavailable")
			return
		}
		cur.Close(ctx)
		for _, row := range rows {
			if p := asString(row["patientId"]); p != "" {
				patientIDs[p] = struct{}{}
			}
			row["category"] = category.key
			recent = append(recent, row)
		}
	}
	sort.Slice(recent, func(i, j int) bool { return recordTimestamp(recent[i]) > recordTimestamp(recent[j]) })
	if len(recent) > 12 {
		recent = recent[:12]
	}
	counts["uniquePatientsHandled"] = len(patientIDs)
	counts["recentlyHandled"] = recent
	counts["scope"] = map[bool]string{true: "hospital", false: "personal"}[user.Role == users.RoleAdmin]
	writeJSON(w, 200, counts)
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request, key string) {
	def := entities[key]
	filter := bson.M{}
	if patientID := strings.TrimSpace(r.URL.Query().Get("patientId")); patientID != "" {
		filter["patientId"] = patientID
	}
	if q := strings.TrimSpace(r.URL.Query().Get("q")); q != "" && key == "patients" {
		q = regexp.QuoteMeta(q)
		filter["$or"] = bson.A{bson.M{"patientName": bson.M{"$regex": q, "$options": "i"}}, bson.M{"patientId": bson.M{"$regex": q, "$options": "i"}}, bson.M{"fileNumber": bson.M{"$regex": q, "$options": "i"}}}
	}
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit < 1 || limit > 200 {
		limit = 100
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	total, err := h.db.Collection(def.collection).CountDocuments(ctx, filter)
	if err != nil {
		writeError(w, 500, "Could not count records")
		return
	}
	cur, err := h.db.Collection(def.collection).Find(ctx, filter, options.Find().SetSkip(int64((page-1)*limit)).SetLimit(int64(limit)).SetSort(bson.D{{Key: "createdAt", Value: -1}, {Key: "_id", Value: -1}}))
	if err != nil {
		writeError(w, 500, "Could not retrieve records")
		return
	}
	defer cur.Close(ctx)
	rows := make([]bson.M, 0)
	if err = cur.All(ctx, &rows); err != nil {
		writeError(w, 500, "Could not retrieve records")
		return
	}
	for _, row := range rows {
		if asString(row[def.idField]) == "" {
			if oid, ok := row["_id"].(bson.ObjectID); ok {
				row[def.idField] = "LEGACY-" + oid.Hex()
			}
		}
	}
	writeJSON(w, 200, bson.M{"items": rows, "page": page, "limit": limit, "total": total})
}
func (h *Handler) get(w http.ResponseWriter, r *http.Request, key string) {
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	var row bson.M
	if err := h.db.Collection(entities[key].collection).FindOne(ctx, recordFilter(entities[key], r.PathValue("id"))).Decode(&row); err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			writeError(w, 404, "Record not found")
		} else {
			writeError(w, 500, "Could not retrieve record")
		}
		return
	}
	writeJSON(w, 200, row)
}
func (h *Handler) create(w http.ResponseWriter, r *http.Request, key string) {
	user, ok := auth.CurrentUser(r.Context())
	if !ok {
		writeError(w, 401, "Authentication required")
		return
	}
	row, err := decodeRecord(w, r)
	if err != nil {
		writeError(w, 400, "Invalid record data")
		return
	}
	def := entities[key]
	if strings.TrimSpace(asString(row[def.idField])) == "" {
		writeError(w, 400, "Record identifier is required")
		return
	}
	stripSystem(row)
	if err := validateRow(key, row); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	now := time.Now().UTC()
	applyCreateAttribution(row, user, now)
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	if _, err := h.db.Collection(def.collection).InsertOne(ctx, row); err != nil {
		if mongo.IsDuplicateKeyError(err) {
			writeError(w, 409, "Record identifier already exists")
		} else {
			writeError(w, 500, "Could not save record")
		}
		return
	}
	writeJSON(w, 201, row)
}
func (h *Handler) update(w http.ResponseWriter, r *http.Request, key string) {
	user, ok := auth.CurrentUser(r.Context())
	if !ok {
		writeError(w, 401, "Authentication required")
		return
	}
	row, err := decodeRecord(w, r)
	if err != nil {
		writeError(w, 400, "Invalid record data")
		return
	}
	def := entities[key]
	stripSystem(row)
	delete(row, def.idField)
	if err := validateRow(key, row); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	now := time.Now().UTC()
	set := bson.M{}
	for k, v := range row {
		set[k] = v
	}
	set["updatedAt"] = now
	set["updatedByUserId"] = user.ID
	set["updatedByName"] = user.Name
	set["updatedByRole"] = user.Role
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	filter := recordFilter(def, r.PathValue("id"))
	var previous bson.M
	if err := h.db.Collection(def.collection).FindOne(ctx, filter).Decode(&previous); err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			writeError(w, 404, "Record not found")
		} else {
			writeError(w, 500, "Could not load record activity")
		}
		return
	}
	changedFields := make([]string, 0, len(row))
	for field, value := range row {
		if !sameJSONValue(previous[field], value) {
			changedFields = append(changedFields, field)
		}
	}
	sort.Strings(changedFields)
	if len(changedFields) == 0 {
		writeJSON(w, 200, bson.M{"updated": false})
		return
	}
	activity := bson.M{"userId": user.ID, "name": user.Name, "role": user.Role, "at": now, "action": "updated", "changedFields": changedFields}
	result, err := h.db.Collection(def.collection).UpdateOne(ctx, filter, bson.M{"$set": set, "$addToSet": bson.M{"editorUserIds": user.ID}, "$push": bson.M{"activityLog": bson.M{"$each": bson.A{activity}, "$slice": -200}}})
	if err != nil {
		writeError(w, 500, "Could not update record")
		return
	}
	if result.MatchedCount == 0 {
		writeError(w, 404, "Record not found")
		return
	}
	writeJSON(w, 200, bson.M{"updated": true, "activity": activity})
}
func (h *Handler) remove(w http.ResponseWriter, r *http.Request, key string) {
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	res, err := h.db.Collection(entities[key].collection).DeleteOne(ctx, recordFilter(entities[key], r.PathValue("id")))
	if err != nil {
		writeError(w, 500, "Could not delete record")
		return
	}
	if res.DeletedCount == 0 {
		writeError(w, 404, "Record not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func recordFilter(def entity, id string) bson.M {
	parts := bson.A{bson.M{def.idField: id}}
	if strings.HasPrefix(id, "LEGACY-") {
		if oid, err := bson.ObjectIDFromHex(strings.TrimPrefix(id, "LEGACY-")); err == nil {
			parts = append(parts, bson.M{"_id": oid})
		}
	}
	if len(parts) == 1 {
		return parts[0].(bson.M)
	}
	return bson.M{"$or": parts}
}

type importPayload struct {
	Collections map[string][]bson.M `json:"collections"`
}

func (h *Handler) importHistorical(w http.ResponseWriter, r *http.Request) {
	var in importPayload
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 20<<20)).Decode(&in); err != nil {
		writeError(w, 400, "Invalid or oversized migration payload")
		return
	}
	result := bson.M{}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	for key, rows := range in.Collections {
		def, ok := entities[key]
		if !ok {
			result[key] = bson.M{"failed": len(rows), "reason": "unsupported collection"}
			continue
		}
		inserted, existing, failed := 0, 0, 0
		failedIDs := make([]string, 0)
		for _, row := range rows {
			id := strings.TrimSpace(asString(row[def.idField]))
			if id == "" {
				failed++
				failedIDs = append(failedIDs, "(missing identifier)")
				continue
			}
			created := firstTime(row, "createdAt", "savedAt", "registrationDate")
			updated := firstTime(row, "updatedAt", "savedAt", "registrationDate")
			stripSystem(row)
			row["historicalImport"] = true
			row["createdByRole"] = "HISTORICAL_IMPORT"
			row["updatedByRole"] = "HISTORICAL_IMPORT"
			row["createdAt"] = created
			row["updatedAt"] = updated
			res, err := h.db.Collection(def.collection).UpdateOne(ctx, bson.M{def.idField: id}, bson.M{"$setOnInsert": row}, options.UpdateOne().SetUpsert(true))
			if err != nil {
				failed++
				if len(failedIDs) < 50 {
					failedIDs = append(failedIDs, id)
				}
			} else if res.UpsertedCount == 1 {
				inserted++
			} else {
				existing++
			}
		}
		result[key] = bson.M{"imported": inserted, "alreadyPresent": existing, "failed": failed, "failedRecordIds": failedIDs}
	}
	writeJSON(w, 200, bson.M{"collections": result, "sourceBrowserDataDeleted": false})
}
func decodeRecord(w http.ResponseWriter, r *http.Request) (bson.M, error) {
	var row bson.M
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20))
	d.DisallowUnknownFields()
	if err := d.Decode(&row); err != nil {
		return nil, err
	}
	if d.Decode(&struct{}{}) != io.EOF {
		return nil, fmt.Errorf("trailing data")
	}
	return row, nil
}
func validateRow(key string, row bson.M) error {
	for k, v := range row {
		if strings.HasPrefix(k, "$") || strings.Contains(k, ".") || systemFields[k] {
			return fmt.Errorf("field %q cannot be set", k)
		}
		if _, ok := v.(string); ok && len(v.(string)) > 20000 {
			return fmt.Errorf("field %q is too long", k)
		}
	}
	if key == "patients" && strings.TrimSpace(asString(row["patientName"])) == "" {
		return fmt.Errorf("Patient name is required")
	}
	return nil
}
func stripSystem(row bson.M) {
	for k := range row {
		if systemFields[k] || strings.HasPrefix(k, "$") || strings.Contains(k, ".") {
			delete(row, k)
		}
	}
}
func applyCreateAttribution(row bson.M, u users.User, now time.Time) {
	row["createdAt"] = now
	row["updatedAt"] = now
	row["createdByUserId"] = u.ID
	row["createdByName"] = u.Name
	row["createdByRole"] = u.Role
	row["updatedByUserId"] = u.ID
	row["updatedByName"] = u.Name
	row["updatedByRole"] = u.Role
	row["editorUserIds"] = bson.A{u.ID}
	row["activityLog"] = bson.A{bson.M{"userId": u.ID, "name": u.Name, "role": u.Role, "at": now, "action": "created"}}
}
func recordTimestamp(row bson.M) int64 {
	for _, key := range []string{"updatedAt", "createdAt"} {
		if value, ok := row[key].(time.Time); ok {
			return value.UnixNano()
		}
	}
	return 0
}
func asString(v any) string { s, _ := v.(string); return s }
func sameJSONValue(left, right any) bool {
	leftJSON, leftErr := json.Marshal(left)
	rightJSON, rightErr := json.Marshal(right)
	return leftErr == nil && rightErr == nil && bytes.Equal(leftJSON, rightJSON)
}
func firstTime(row bson.M, keys ...string) time.Time {
	for _, k := range keys {
		if s, ok := row[k].(string); ok {
			for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02"} {
				if t, e := time.Parse(layout, s); e == nil {
					return t.UTC()
				}
			}
		}
	}
	return time.Time{}
}
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, bson.M{"error": message})
}
