package users

import (
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

const (
	RoleAdmin      = "ADMIN"
	StatusActive   = "ACTIVE"
	StatusInactive = "INACTIVE"
)

// User is the persisted user document. Credentials and recovery metadata are
// never exposed by API response models.
type User struct {
	ID              bson.ObjectID `bson:"_id,omitempty"`
	Name            string        `bson:"name"`
	Email           string        `bson:"email"`
	PhoneNumber     string        `bson:"phoneNumber,omitempty"`
	EmployeeID      string        `bson:"employeeId,omitempty"`
	Designation     string        `bson:"designation,omitempty"`
	Department      string        `bson:"department,omitempty"`
	ProfilePhotoKey string        `bson:"profilePhotoKey,omitempty"`
	Role            string        `bson:"role"`
	Status          string        `bson:"status"`
	PasswordHash    string        `bson:"passwordHash"`
	TokenVersion    int           `bson:"tokenVersion"`
	CreatedAt       time.Time     `bson:"createdAt"`
	UpdatedAt       time.Time     `bson:"updatedAt"`
	ResetTokenHash  string        `bson:"resetTokenHash,omitempty"`
	ResetExpiresAt  *time.Time    `bson:"resetExpiresAt,omitempty"`
}

type RevokedToken struct {
	ID        bson.ObjectID `bson:"_id,omitempty"`
	TokenHash string        `bson:"tokenHash"`
	ExpiresAt time.Time     `bson:"expiresAt"`
}

type PublicUser struct {
	ID              string    `json:"id"`
	Name            string    `json:"name"`
	Email           string    `json:"email"`
	PhoneNumber     string    `json:"phoneNumber,omitempty"`
	EmployeeID      string    `json:"employeeId,omitempty"`
	Designation     string    `json:"designation,omitempty"`
	Department      string    `json:"department,omitempty"`
	HasProfilePhoto bool      `json:"hasProfilePhoto"`
	Role            string    `json:"role"`
	Status          string    `json:"status"`
	CreatedAt       time.Time `json:"createdAt"`
}

func Public(user User) PublicUser {
	return PublicUser{
		ID: user.ID.Hex(), Name: user.Name, Email: user.Email,
		PhoneNumber: user.PhoneNumber, EmployeeID: user.EmployeeID,
		Designation: user.Designation, Department: user.Department,
		HasProfilePhoto: user.ProfilePhotoKey != "",
		Role:            user.Role, Status: user.Status, CreatedAt: user.CreatedAt,
	}
}
