package patientdata

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"nakkada-hospital/backend/internal/auth"
	"nakkada-hospital/backend/internal/users"
)

type reportQuery struct {
	key, collection string
	filter          bson.M
	projection      bson.M
	sort            bson.D
}

func (h *Handler) RegisterReports(mux *http.ServeMux, protect func(http.Handler) http.Handler) {
	mux.Handle("GET /api/reports/patients", protect(http.HandlerFunc(h.listReportPatients)))
	mux.Handle("GET /api/reports/patients/{id}", protect(http.HandlerFunc(h.getPatientReport)))
}

func (h *Handler) listReportPatients(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.CurrentUser(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "Authentication required")
		return
	}
	permissions, err := h.rolePermissions(r.Context(), user.Role)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "Permissions are unavailable")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	canOP := hasPermission(permissions, "op_registration.view")
	canAssess := hasPermission(permissions, "initial_assessment.view")
	canMSE := hasPermission(permissions, "mse.view")
	canInpatient := hasPermission(permissions, "inpatient_care.view")
	page := positiveQueryInt(r.URL.Query().Get("page"), 1)
	limit := positiveQueryInt(r.URL.Query().Get("limit"), 40)
	if limit > 100 {
		limit = 100
	}
	if !canOP {
		writeJSON(w, http.StatusOK, bson.M{"items": bson.A{}, "page": page, "limit": limit, "total": 0})
		return
	}

	filter := bson.M{}
	search := strings.TrimSpace(r.URL.Query().Get("q"))
	if search != "" {
		expression := bson.M{"$regex": regexp.QuoteMeta(search), "$options": "i"}
		choices := bson.A{
			bson.M{"patientName": expression}, bson.M{"patientId": expression},
			bson.M{"fileNumber": expression}, bson.M{"mobile": expression},
		}
		// File-cover phone numbers are searchable on the existing Reports page.
		covers, queryErr := h.findReportRows(ctx, reportQuery{
			collection: "file_covers", filter: bson.M{"coverPhone": expression},
			projection: bson.M{"patientId": 1},
		})
		if queryErr != nil {
			writeError(w, http.StatusServiceUnavailable, "Patient search is unavailable")
			return
		}
		coverIDs := uniquePatientIDs(covers)
		if len(coverIDs) > 0 {
			choices = append(choices, bson.M{"patientId": bson.M{"$in": coverIDs}})
		}
		filter["$or"] = choices
	}

	wardFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("filter")))
	if wardFilter == "in" || wardFilter == "op" {
		if wardFilter == "in" && !canInpatient {
			writeJSON(w, http.StatusOK, bson.M{"items": bson.A{}, "page": page, "limit": limit, "total": 0})
			return
		}
		activeIDs := bson.A{}
		if canInpatient {
			active, queryErr := h.findReportRows(ctx, reportQuery{
				collection: "inpatient_records",
				filter: bson.M{"$or": bson.A{
					bson.M{"dischargedAt": bson.M{"$exists": false}},
					bson.M{"dischargedAt": nil}, bson.M{"dischargedAt": ""},
				}},
				projection: bson.M{"patientId": 1},
			})
			if queryErr != nil {
				writeError(w, http.StatusServiceUnavailable, "Admission filter is unavailable")
				return
			}
			activeIDs = uniquePatientIDs(active)
		}
		if wardFilter == "in" {
			filter["patientId"] = bson.M{"$in": activeIDs}
		} else if canInpatient {
			filter["patientId"] = bson.M{"$nin": activeIDs}
		}
	}

	collection := h.db.Collection("patients")
	total, err := collection.CountDocuments(ctx, filter)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "Patient report list is unavailable")
		return
	}
	projection := bson.M{
		"patientId": 1, "patientName": 1, "age": 1, "sex": 1, "mobile": 1,
		"fileNumber": 1, "registrationDate": 1, "savedAt": 1, "createdAt": 1,
		"photoAttachment": 1,
	}
	cursor, err := collection.Find(ctx, filter, options.Find().SetProjection(projection).
		SetSort(bson.D{{Key: "savedAt", Value: -1}, {Key: "createdAt", Value: -1}, {Key: "_id", Value: -1}}).
		SetSkip(int64((page-1)*limit)).SetLimit(int64(limit)))
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "Patient report list is unavailable")
		return
	}
	patients := make([]bson.M, 0, limit)
	err = cursor.All(ctx, &patients)
	_ = cursor.Close(ctx)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "Patient report list is unavailable")
		return
	}
	ids := uniquePatientIDs(patients)
	if len(ids) == 0 {
		writeJSON(w, http.StatusOK, bson.M{"items": bson.A{}, "page": page, "limit": limit, "total": total})
		return
	}
	rows, err := h.reportSummaries(ctx, ids, canOP, canAssess, canMSE, canInpatient)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "Patient report details are unavailable")
		return
	}
	byID := make(map[string]bson.M, len(rows))
	for _, row := range rows {
		byID[asString(row["patientId"])] = row
	}
	items := make(bson.A, 0, len(patients))
	for _, patient := range patients {
		id := asString(patient["patientId"])
		summary := byID[id]
		if summary == nil {
			summary = bson.M{"fileNumber": asString(patient["fileNumber"]), "hasAssessment": false, "hasMSE": false, "documentsCount": 0, "isAdmitted": false}
		}
		items = append(items, bson.M{"patient": patient, "summary": summary})
	}
	writeJSON(w, http.StatusOK, bson.M{"items": items, "page": page, "limit": limit, "total": total})
}

func (h *Handler) reportSummaries(ctx context.Context, ids bson.A, canOP, canAssess, canMSE, canInpatient bool) ([]bson.M, error) {
	filter := bson.M{"patientId": bson.M{"$in": ids}}
	queries := make([]reportQuery, 0, 4)
	if canOP {
		queries = append(queries, reportQuery{key: "covers", collection: "file_covers", filter: filter, projection: bson.M{"patientId": 1, "fileNumber": 1, "createdAt": 1}, sort: bson.D{{Key: "createdAt", Value: 1}}})
	}
	if canAssess {
		queries = append(queries, reportQuery{key: "assessments", collection: "initial_assessments", filter: filter, projection: summaryAssessmentProjection()})
	}
	if canMSE {
		queries = append(queries, reportQuery{key: "mse", collection: "mse_records", filter: filter, projection: summaryMSEProjection()})
	}
	if canInpatient {
		queries = append(queries, reportQuery{key: "admissions", collection: "inpatient_records", filter: filter, projection: bson.M{"patientId": 1, "dischargedAt": 1}})
	}
	tables, err := h.runReportQueries(ctx, queries)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]bson.M, len(ids))
	for _, id := range ids {
		if value, ok := id.(string); ok {
			byID[value] = bson.M{"patientId": value, "hasAssessment": false, "hasMSE": false, "documentsCount": 0, "isAdmitted": false}
		}
	}
	if canOP {
		for _, row := range tables["covers"] {
			if summary := byID[asString(row["patientId"])]; summary != nil && asString(row["fileNumber"]) != "" {
				summary["fileNumber"] = row["fileNumber"]
			}
		}
	}
	if canAssess {
		for _, row := range tables["assessments"] {
			summary := byID[asString(row["patientId"])]
			if summary == nil {
				continue
			}
			summary["hasAssessment"] = true
			summary["documentsCount"] = asInt(summary["documentsCount"]) + assessmentDocumentCount(row)
			if !summary["hasMSE"].(bool) && hasLegacyMSE(row) {
				summary["hasMSE"] = true
			}
		}
	}
	if canMSE {
		for _, row := range tables["mse"] {
			if summary := byID[asString(row["patientId"])]; summary != nil {
				summary["hasMSE"] = true
			}
		}
	}
	if canInpatient {
		for _, row := range tables["admissions"] {
			if asString(row["dischargedAt"]) == "" {
				if summary := byID[asString(row["patientId"])]; summary != nil {
					summary["isAdmitted"] = true
				}
			}
		}
	}
	result := make([]bson.M, 0, len(byID))
	for _, summary := range byID {
		result = append(result, summary)
	}
	return result, nil
}

func (h *Handler) getPatientReport(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.CurrentUser(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "Authentication required")
		return
	}
	permissions, err := h.rolePermissions(r.Context(), user.Role)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "Permissions are unavailable")
		return
	}
	if !hasPermission(permissions, "op_registration.view") {
		writeError(w, http.StatusForbidden, "Permission denied")
		return
	}
	patientID := strings.TrimSpace(r.PathValue("id"))
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	var patient bson.M
	if err := h.db.Collection("patients").FindOne(ctx, bson.M{"patientId": patientID}, options.FindOne().SetProjection(patientReportProjection())).Decode(&patient); err != nil {
		if err == mongo.ErrNoDocuments {
			writeError(w, http.StatusNotFound, "Patient report not found")
		} else {
			writeError(w, http.StatusServiceUnavailable, "Patient report is unavailable")
		}
		return
	}
	canCover := hasPermission(permissions, "op_registration.view")
	canAssess := hasPermission(permissions, "initial_assessment.view")
	canMSE := hasPermission(permissions, "mse.view")
	canInpatient := hasPermission(permissions, "inpatient_care.view")
	queries := make([]reportQuery, 0, 5)
	if canCover {
		queries = append(queries,
			reportQuery{key: "covers", collection: "file_covers", filter: bson.M{"patientId": patientID}, projection: coverReportProjection(), sort: bson.D{{Key: "createdAt", Value: -1}}},
			reportQuery{key: "tickets", collection: "op_tickets", filter: bson.M{"patientId": patientID}, projection: ticketReportProjection(), sort: bson.D{{Key: "createdAt", Value: 1}}},
		)
	}
	if canAssess {
		queries = append(queries, reportQuery{key: "assessments", collection: "initial_assessments", filter: bson.M{"patientId": patientID}, projection: assessmentReportProjection(), sort: bson.D{{Key: "createdAt", Value: 1}}})
	}
	if canMSE {
		queries = append(queries, reportQuery{key: "mse", collection: "mse_records", filter: bson.M{"patientId": patientID}, projection: mseReportProjection(), sort: bson.D{{Key: "createdAt", Value: 1}}})
	}
	if canInpatient {
		queries = append(queries, reportQuery{key: "admissions", collection: "inpatient_records", filter: bson.M{"patientId": patientID}, projection: admissionReportProjection(), sort: bson.D{{Key: "createdAt", Value: 1}}})
	}
	result, err := h.runReportQueries(ctx, queries)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "Patient report records are unavailable")
		return
	}
	writeJSON(w, http.StatusOK, bson.M{
		"patient": patient, "covers": result["covers"], "tickets": result["tickets"],
		"assessments": result["assessments"], "mse": result["mse"], "admissions": result["admissions"],
	})
}

func (h *Handler) runReportQueries(ctx context.Context, queries []reportQuery) (map[string][]bson.M, error) {
	if len(queries) == 0 {
		return map[string][]bson.M{}, nil
	}
	type result struct {
		key  string
		rows []bson.M
		err  error
	}
	results := make(chan result, len(queries))
	var wait sync.WaitGroup
	for _, query := range queries {
		query := query
		wait.Add(1)
		go func() {
			defer wait.Done()
			rows, err := h.findReportRows(ctx, query)
			results <- result{key: query.key, rows: rows, err: err}
		}()
	}
	wait.Wait()
	close(results)
	rowsByKey := make(map[string][]bson.M, len(queries))
	for item := range results {
		if item.err != nil {
			return nil, item.err
		}
		rowsByKey[item.key] = item.rows
	}
	return rowsByKey, nil
}

func (h *Handler) findReportRows(ctx context.Context, query reportQuery) ([]bson.M, error) {
	findOptions := options.Find()
	if query.projection != nil {
		findOptions.SetProjection(query.projection)
	}
	if query.sort != nil {
		findOptions.SetSort(query.sort)
	}
	cursor, err := h.db.Collection(query.collection).Find(ctx, query.filter, findOptions)
	if err != nil {
		return nil, err
	}
	defer cursor.Close(ctx)
	rows := make([]bson.M, 0)
	if err := cursor.All(ctx, &rows); err != nil {
		return nil, err
	}
	return rows, nil
}

func (h *Handler) rolePermissions(ctx context.Context, role string) ([]string, error) {
	if role == users.RoleAdmin {
		return []string{"op_registration.view", "initial_assessment.view", "mse.view", "inpatient_care.view"}, nil
	}
	if h.loadPermissions == nil {
		return nil, fmt.Errorf("permission source is unavailable")
	}
	return h.loadPermissions(ctx, role)
}

func hasPermission(permissions []string, required string) bool {
	for _, permission := range permissions {
		if permission == required {
			return true
		}
	}
	return false
}

func positiveQueryInt(raw string, fallback int) int {
	value, err := strconv.Atoi(raw)
	if err != nil || value < 1 {
		return fallback
	}
	return value
}

func uniquePatientIDs(rows []bson.M) bson.A {
	seen := make(map[string]struct{}, len(rows))
	ids := make(bson.A, 0, len(rows))
	for _, row := range rows {
		id := asString(row["patientId"])
		if id == "" {
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	return ids
}

func summaryAssessmentProjection() bson.M {
	projection := bson.M{"patientId": 1, "documents.labReports": 1, "documents.prescriptions": 1}
	for _, key := range mseReportFields {
		projection[key] = 1
	}
	return projection
}

func summaryMSEProjection() bson.M { return bson.M{"patientId": 1} }

func patientReportProjection() bson.M {
	projection := bson.M{"_id": 1, "patientId": 1, "savedAt": 1, "createdAt": 1, "updatedAt": 1, "createdByName": 1, "updatedByName": 1, "activityLog": 1, "photoAttachment": 1}
	for _, key := range []string{"patientName", "address", "pin", "mobile", "sex", "age", "dob", "fileNumber", "guardianName", "guardianRelation", "religion", "bloodGroup", "departmentDoctor", "diabetic", "takingMedicine", "medicineAllergy", "bookedEarlier", "bookingNumber", "patientSignature", "registrationDate", "fatherName", "motherName", "fatherOccupation", "motherOccupation"} {
		projection[key] = 1
	}
	return projection
}

func coverReportProjection() bson.M {
	projection := bson.M{"_id": 1, "patientId": 1, "createdAt": 1, "updatedAt": 1, "createdByName": 1, "updatedByName": 1, "activityLog": 1}
	for _, key := range []string{"fileNumber", "fileDate", "coverPatientName", "coverAge", "coverSex", "guardianName", "guardianRelation", "dob", "homeAddress", "religion", "bloodGroup", "coverPhone", "coverDepartment"} {
		projection[key] = 1
	}
	return projection
}

func ticketReportProjection() bson.M {
	return bson.M{"_id": 1, "patientId": 1, "id": 1, "token": 1, "dept": 1, "status": 1, "log": 1, "createdAt": 1}
}

func assessmentReportProjection() bson.M {
	projection := bson.M{"_id": 1, "patientId": 1, "assessmentId": 1, "savedAt": 1, "createdAt": 1, "updatedAt": 1, "createdByName": 1, "updatedByName": 1, "activityLog": 1, "documents": 1}
	for _, key := range assessmentReportFields {
		projection[key] = 1
	}
	return projection
}

func mseReportProjection() bson.M {
	projection := bson.M{"_id": 1, "patientId": 1, "mseId": 1, "savedAt": 1, "createdAt": 1, "updatedAt": 1, "createdByName": 1, "updatedByName": 1, "activityLog": 1}
	for _, key := range mseReportFields {
		projection[key] = 1
	}
	return projection
}

func admissionReportProjection() bson.M {
	return bson.M{"_id": 1, "patientId": 1, "patientName": 1, "bedId": 1, "type": 1, "admittedAt": 1, "dischargedAt": 1, "doctor": 1, "guardianContact": 1, "reason": 1, "notes": 1, "dischargeType": 1, "followUp": 1, "dischargeSummary": 1, "transfers": 1}
}

var mseReportFields = []string{"appearance", "motorActivity", "speechActivity", "mood", "alertness", "thoughts", "perceptions", "orientation", "memory", "mathematicalAbility", "abstractThinking", "attitude", "physicalExamination", "investigations", "doctor"}
var assessmentReportFields = []string{"patientName", "age", "sex", "assessmentDate", "education", "occupation", "religion", "maritalStatus", "socialClass", "informant", "relation", "contact", "chiefComplaints", "presentIllness", "premorbid", "familyHistory", "childhoodHistory", "educationOccupationHistory", "psychiatricHistory", "medicalHistory", "physicalCondition"}

func hasLegacyMSE(row bson.M) bool {
	for _, key := range mseReportFields {
		if strings.TrimSpace(asString(row[key])) != "" {
			return true
		}
	}
	return false
}

func assessmentDocumentCount(row bson.M) int {
	documents, _ := row["documents"].(bson.M)
	if documents == nil {
		if raw, ok := row["documents"].(map[string]any); ok {
			documents = bson.M(raw)
		}
	}
	if documents == nil {
		return 0
	}
	count := 0
	for _, key := range []string{"labReports", "prescriptions"} {
		switch items := documents[key].(type) {
		case bson.A:
			count += len(items)
		case []any:
			count += len(items)
		}
	}
	return count
}

func asInt(value any) int {
	switch number := value.(type) {
	case int:
		return number
	case int32:
		return int(number)
	case int64:
		return int(number)
	default:
		return 0
	}
}
