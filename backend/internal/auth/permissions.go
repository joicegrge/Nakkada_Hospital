package auth

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

const (
	RoleDoctor                         = "DOCTOR"
	RoleClinicalDocumentationAssistant = "CLINICAL_DOCUMENTATION_ASSISTANT"
)

type RolePermissions struct {
	Role        string    `json:"role" bson:"role"`
	Permissions []string  `json:"permissions" bson:"permissions"`
	UpdatedAt   time.Time `json:"updatedAt" bson:"updatedAt"`
}

type RoleInfo struct {
	Code        string   `json:"code"`
	DisplayName string   `json:"displayName"`
	Permissions []string `json:"permissions"`
	Editable    bool     `json:"editable"`
}

var supportedPermissionKeys = []string{
	"dashboard.view", "dashboard.statistics",
	"op_registration.view", "op_registration.create", "op_registration.edit", "op_registration.delete",
	"initial_assessment.view", "initial_assessment.create", "initial_assessment.edit", "initial_assessment.delete",
	"mse.view", "mse.create", "mse.edit", "mse.delete",
	"inpatient_care.view", "inpatient_care.create", "inpatient_care.edit", "inpatient_care.delete",
	"reports.view", "reports.create", "reports.edit", "reports.delete",
	"documents.upload", "documents.view", "documents.edit", "documents.delete",
	"administration.manage_users", "administration.manage_roles",
}

func SupportedPermissionKeys() []string { return append([]string(nil), supportedPermissionKeys...) }

func SupportedRole(role string) bool {
	return role == RoleAdmin || role == RoleDoctor || role == RoleClinicalDocumentationAssistant
}

func defaultRolePermissions() map[string][]string {
	admin := append([]string(nil), supportedPermissionKeys...)
	clinical := []string{
		"dashboard.view", "dashboard.statistics",
		"op_registration.view", "op_registration.create", "op_registration.edit",
		"initial_assessment.view", "initial_assessment.create", "initial_assessment.edit",
		"mse.view", "mse.create", "mse.edit",
		"inpatient_care.view", "inpatient_care.create", "inpatient_care.edit",
		"reports.view", "reports.create", "reports.edit",
		"documents.upload", "documents.view", "documents.edit",
	}
	doctor := append([]string(nil), clinical...)
	return map[string][]string{
		RoleAdmin:                          admin,
		RoleDoctor:                         doctor,
		RoleClinicalDocumentationAssistant: clinical,
	}
}

func (s *Service) initializeRolePermissions(ctx context.Context) error {
	for role, permissions := range defaultRolePermissions() {
		_, err := s.permissionCollection.UpdateOne(ctx, bson.M{"role": role}, bson.M{
			"$setOnInsert": bson.M{"role": role, "permissions": permissions, "updatedAt": time.Now().UTC()},
		}, options.UpdateOne().SetUpsert(true))
		if err != nil {
			return err
		}
	}
	// Upgrade only an untouched pre-dashboard CDA default. User-customized
	// permission sets remain exactly as configured.
	var clinical RolePermissions
	if err := s.permissionCollection.FindOne(ctx, bson.M{"role": RoleClinicalDocumentationAssistant}).Decode(&clinical); err == nil {
		legacy := append([]string(nil), defaultRolePermissions()[RoleClinicalDocumentationAssistant]...)
		legacy = removePermissions(legacy, "dashboard.view", "dashboard.statistics")
		if samePermissionSet(clinical.Permissions, legacy) {
			_, err = s.permissionCollection.UpdateOne(ctx, bson.M{"role": RoleClinicalDocumentationAssistant}, bson.M{"$addToSet": bson.M{"permissions": bson.M{"$each": []string{"dashboard.view", "dashboard.statistics"}}}})
			if err != nil {
				return err
			}
		}
	} else if !errors.Is(err, mongo.ErrNoDocuments) {
		return err
	}
	return nil
}

func removePermissions(values []string, excluded ...string) []string {
	blocked := map[string]bool{}
	for _, value := range excluded {
		blocked[value] = true
	}
	out := make([]string, 0, len(values))
	for _, value := range values {
		if !blocked[value] {
			out = append(out, value)
		}
	}
	return out
}
func samePermissionSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	set := make(map[string]bool, len(a))
	for _, v := range a {
		set[v] = true
	}
	for _, v := range b {
		if !set[v] {
			return false
		}
	}
	return true
}

func (s *Service) RoleInfo(ctx context.Context, role string) (RoleInfo, error) {
	displayNames := map[string]string{
		RoleAdmin:                          "Hospital Administrator",
		RoleDoctor:                         "Doctor",
		RoleClinicalDocumentationAssistant: "Clinical Documentation Assistant",
	}
	displayName, ok := displayNames[role]
	if !ok {
		return RoleInfo{}, fmt.Errorf("unsupported role")
	}
	permissions, err := s.PermissionsForRole(ctx, role)
	if err != nil {
		return RoleInfo{}, err
	}
	return RoleInfo{Code: role, DisplayName: displayName, Permissions: permissions, Editable: role != RoleAdmin}, nil
}

func (s *Service) ListRoleInfo(ctx context.Context) ([]RoleInfo, error) {
	roles := []string{RoleAdmin, RoleDoctor, RoleClinicalDocumentationAssistant}
	result := make([]RoleInfo, 0, len(roles))
	for _, role := range roles {
		info, err := s.RoleInfo(ctx, role)
		if err != nil {
			return nil, err
		}
		result = append(result, info)
	}
	return result, nil
}

func (s *Service) PermissionsForRole(ctx context.Context, role string) ([]string, error) {
	if !SupportedRole(role) {
		return nil, fmt.Errorf("unsupported role")
	}
	if role == RoleAdmin {
		return append([]string(nil), defaultRolePermissions()[RoleAdmin]...), nil
	}
	var config RolePermissions
	if err := s.permissionCollection.FindOne(ctx, bson.M{"role": role}).Decode(&config); err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return []string{}, nil
		}
		return nil, err
	}
	return append([]string(nil), config.Permissions...), nil
}

func (s *Service) SaveRolePermissions(ctx context.Context, role string, permissions []string) error {
	if role != RoleDoctor && role != RoleClinicalDocumentationAssistant {
		return fmt.Errorf("role permissions are fixed for this role")
	}
	allowed := make(map[string]struct{}, len(supportedPermissionKeys))
	for _, permission := range supportedPermissionKeys {
		allowed[permission] = struct{}{}
	}
	seen := make(map[string]struct{}, len(permissions))
	for _, permission := range permissions {
		if _, ok := allowed[permission]; !ok {
			return fmt.Errorf("unsupported permission")
		}
		if _, duplicate := seen[permission]; duplicate {
			return fmt.Errorf("duplicate permission")
		}
		seen[permission] = struct{}{}
		if permission == "administration.manage_users" || permission == "administration.manage_roles" {
			return fmt.Errorf("administration permissions are reserved for ADMIN")
		}
	}
	_, err := s.permissionCollection.UpdateOne(ctx, bson.M{"role": role}, bson.M{"$set": bson.M{
		"permissions": permissions, "updatedAt": time.Now().UTC(),
	}}, options.UpdateOne().SetUpsert(true))
	return err
}

func (s *Service) HasPermission(ctx context.Context, role, permission string) (bool, error) {
	if role == RoleAdmin {
		return true, nil
	}
	if !SupportedRole(role) {
		return false, nil
	}
	count, err := s.permissionCollection.CountDocuments(ctx, bson.M{"role": role, "permissions": permission})
	return count > 0, err
}
