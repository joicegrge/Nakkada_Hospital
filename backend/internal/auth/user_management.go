package auth

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"nakkada-hospital/backend/internal/users"
)

type ManagedUserUpdate struct {
	Name        *string `json:"name"`
	Email       *string `json:"email"`
	EmployeeID  *string `json:"employeeId"`
	PhoneNumber *string `json:"phoneNumber"`
	Designation *string `json:"designation"`
	Department  *string `json:"department"`
	Role        *string `json:"role"`
}

type DoctorOption struct {
	Name string `bson:"name" json:"name"`
}

func (s *Service) ListActiveDoctors(ctx context.Context) ([]DoctorOption, error) {
	cursor, err := s.userCollection.Find(ctx,
		bson.M{"role": RoleDoctor, "status": users.StatusActive},
		options.Find().SetProjection(bson.M{"name": 1}).SetSort(bson.D{{Key: "name", Value: 1}}).SetLimit(500),
	)
	if err != nil {
		return nil, err
	}
	defer cursor.Close(ctx)
	var doctors []DoctorOption
	if err := cursor.All(ctx, &doctors); err != nil {
		return nil, err
	}
	if doctors == nil {
		doctors = []DoctorOption{}
	}
	return doctors, nil
}

func (s *Service) ListManagedUsers(ctx context.Context, search, role, status string) ([]users.PublicUser, error) {
	filter := bson.M{}
	if role != "" {
		if !SupportedRole(role) {
			return nil, fmt.Errorf("unsupported role")
		}
		filter["role"] = role
	}
	if status != "" {
		if status != users.StatusActive && status != users.StatusInactive {
			return nil, fmt.Errorf("unsupported account status")
		}
		filter["status"] = status
	}
	if search = strings.TrimSpace(search); search != "" {
		expression := bson.M{"$regex": regexp.QuoteMeta(search), "$options": "i"}
		filter["$or"] = bson.A{bson.M{"name": expression}, bson.M{"email": expression}, bson.M{"employeeId": expression}}
	}
	cursor, err := s.userCollection.Find(ctx, filter, options.Find().SetSort(bson.D{{Key: "name", Value: 1}}).SetLimit(500))
	if err != nil {
		return nil, err
	}
	defer cursor.Close(ctx)
	var records []users.User
	if err := cursor.All(ctx, &records); err != nil {
		return nil, err
	}
	result := make([]users.PublicUser, 0, len(records))
	for _, user := range records {
		result = append(result, users.Public(user))
	}
	return result, nil
}

func (s *Service) ManagedUser(ctx context.Context, id bson.ObjectID) (users.User, error) {
	return s.UserByID(ctx, id)
}

func (s *Service) CreateManagedUser(ctx context.Context, user users.User, password string) (users.User, error) {
	user.Name = strings.TrimSpace(user.Name)
	user.PhoneNumber = strings.TrimSpace(user.PhoneNumber)
	user.EmployeeID = strings.TrimSpace(user.EmployeeID)
	user.Designation = strings.TrimSpace(user.Designation)
	user.Department = strings.TrimSpace(user.Department)
	user.Email, _ = normalizeEmail(user.Email)
	if err := validateManagedUser(user, password); err != nil {
		return users.User{}, err
	}
	hash, err := hashPassword(password)
	if err != nil {
		return users.User{}, fmt.Errorf("hash user password")
	}
	now := time.Now().UTC()
	user.PasswordHash = hash
	user.CreatedAt, user.UpdatedAt = now, now
	user.TokenVersion = 0
	result, err := s.userCollection.InsertOne(ctx, user)
	if err != nil {
		return users.User{}, err
	}
	if id, ok := result.InsertedID.(bson.ObjectID); ok {
		user.ID = id
	}
	return user, nil
}

func validateManagedUser(user users.User, password string) error {
	if user.Email == "" {
		return fmt.Errorf("email address is invalid")
	}
	if err := validateProfileDetails(user.Name, user.PhoneNumber); err != nil {
		return err
	}
	if !SupportedRole(user.Role) {
		return fmt.Errorf("unsupported role")
	}
	if user.Status != users.StatusActive && user.Status != users.StatusInactive {
		return fmt.Errorf("unsupported account status")
	}
	if len(user.EmployeeID) > 64 || len(user.Designation) > 120 || len(user.Department) > 120 || strings.IndexFunc(user.EmployeeID+user.Designation+user.Department, unicode.IsControl) >= 0 {
		return fmt.Errorf("profile details exceed allowed limits")
	}
	if !utf8.ValidString(user.EmployeeID) || !utf8.ValidString(user.Designation) || !utf8.ValidString(user.Department) {
		return fmt.Errorf("profile details are invalid")
	}
	if len(password) < minPasswordBytes || len(password) > maxPasswordBytes {
		return fmt.Errorf("password must be 12 to 72 bytes")
	}
	return nil
}

func (s *Service) UpdateManagedUser(ctx context.Context, id, actorID bson.ObjectID, patch ManagedUserUpdate) (users.User, error) {
	current, err := s.UserByID(ctx, id)
	if err != nil {
		return users.User{}, err
	}
	set := bson.M{"updatedAt": time.Now().UTC()}
	if patch.Name != nil {
		name := strings.TrimSpace(*patch.Name)
		if err := validateProfileDetails(name, current.PhoneNumber); err != nil {
			return users.User{}, err
		}
		set["name"] = name
	}
	if patch.PhoneNumber != nil {
		phone := strings.TrimSpace(*patch.PhoneNumber)
		if err := validateProfileDetails(current.Name, phone); err != nil {
			return users.User{}, err
		}
		set["phoneNumber"] = phone
	}
	if patch.Email != nil {
		email, err := normalizeEmail(*patch.Email)
		if err != nil {
			return users.User{}, err
		}
		set["email"] = email
	}
	if patch.EmployeeID != nil {
		value := strings.TrimSpace(*patch.EmployeeID)
		if len(value) > 64 || strings.IndexFunc(value, unicode.IsControl) >= 0 || !utf8.ValidString(value) {
			return users.User{}, fmt.Errorf("employee ID is invalid")
		}
		if value == "" {
			set["employeeId"] = ""
		} else {
			set["employeeId"] = value
		}
	}
	for key, value := range map[string]*string{"designation": patch.Designation, "department": patch.Department} {
		if value == nil {
			continue
		}
		clean := strings.TrimSpace(*value)
		if len(clean) > 120 || !utf8.ValidString(clean) || strings.IndexFunc(clean, unicode.IsControl) >= 0 {
			return users.User{}, fmt.Errorf("profile detail is invalid")
		}
		set[key] = clean
	}
	if patch.Role != nil {
		if actorID == id && *patch.Role != current.Role {
			return users.User{}, fmt.Errorf("cannot change your own role")
		}
		if !SupportedRole(*patch.Role) {
			return users.User{}, fmt.Errorf("unsupported role")
		}
		set["role"] = *patch.Role
	}
	if len(set) == 1 {
		return current, nil
	}
	if _, err := s.userCollection.UpdateOne(ctx, bson.M{"_id": id}, bson.M{"$set": set}); err != nil {
		return users.User{}, err
	}
	return s.UserByID(ctx, id)
}

func (s *Service) SetManagedUserStatus(ctx context.Context, id, actorID bson.ObjectID, status string) (users.User, error) {
	if status != users.StatusActive && status != users.StatusInactive {
		return users.User{}, fmt.Errorf("unsupported account status")
	}
	if id == actorID && status == users.StatusInactive {
		return users.User{}, fmt.Errorf("cannot deactivate your own account")
	}
	current, err := s.UserByID(ctx, id)
	if err != nil {
		return users.User{}, err
	}
	if current.Status != status {
		_, err = s.userCollection.UpdateOne(ctx, bson.M{"_id": id, "status": current.Status}, bson.M{
			"$set": bson.M{"status": status, "updatedAt": time.Now().UTC()},
			"$inc": bson.M{"tokenVersion": 1},
		})
		if err != nil {
			return users.User{}, err
		}
	}
	return s.UserByID(ctx, id)
}
