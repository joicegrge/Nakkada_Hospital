package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/mail"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"nakkada-hospital/backend/internal/users"
)

var ErrInvalidCredentials = errors.New("invalid credentials")
var ErrInvalidResetToken = errors.New("invalid or expired reset token")
var ErrPasswordRecoveryDisabled = errors.New("password recovery is not configured")

const resetTokenTTL = 15 * time.Minute
const RoleAdmin = users.RoleAdmin

type InitialAdmin struct {
	Name     string
	Email    string
	Password string
}

type Service struct {
	userCollection       *mongo.Collection
	revokedCollection    *mongo.Collection
	permissionCollection *mongo.Collection
	tokens               tokenManager
	initialAdmin         InitialAdmin
	mail                 MailConfig
	profilePhotoDir      string
}

func NewService(db *mongo.Database, jwtSecret string, initialAdmin InitialAdmin, mailer MailConfig, profilePhotoDir string) *Service {
	return &Service{
		userCollection:       db.Collection("users"),
		revokedCollection:    db.Collection("token_revocations"),
		permissionCollection: db.Collection("role_permissions"),
		tokens:               newTokenManager(jwtSecret),
		initialAdmin:         initialAdmin,
		mail:                 mailer,
		profilePhotoDir:      profilePhotoDir,
	}
}

// Initialize creates indexes and inserts the configured initial admin only
// when no administrator exists. It never updates an existing account.
func (s *Service) Initialize(ctx context.Context) error {
	indexes := []mongo.IndexModel{
		{Keys: bson.D{{Key: "email", Value: 1}}, Options: options.Index().SetUnique(true)},
		{Keys: bson.D{{Key: "employeeId", Value: 1}}, Options: options.Index().SetUnique(true).SetPartialFilterExpression(bson.M{"employeeId": bson.M{"$type": "string", "$gt": ""}})},
		{Keys: bson.D{{Key: "role", Value: 1}}, Options: options.Index().SetUnique(true).SetPartialFilterExpression(bson.D{{Key: "role", Value: users.RoleAdmin}})},
	}
	if _, err := s.userCollection.Indexes().CreateMany(ctx, indexes); err != nil {
		return fmt.Errorf("initialize user indexes: %w", err)
	}
	if _, err := s.revokedCollection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{Key: "tokenHash", Value: 1}}, Options: options.Index().SetUnique(true),
	}); err != nil {
		return fmt.Errorf("initialize token revocation index: %w", err)
	}
	if _, err := s.revokedCollection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{Key: "expiresAt", Value: 1}}, Options: options.Index().SetExpireAfterSeconds(0),
	}); err != nil {
		return fmt.Errorf("initialize token expiration index: %w", err)
	}
	if _, err := s.permissionCollection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{Key: "role", Value: 1}}, Options: options.Index().SetUnique(true),
	}); err != nil {
		return fmt.Errorf("initialize role permission index: %w", err)
	}
	if err := s.initializeRolePermissions(ctx); err != nil {
		return fmt.Errorf("initialize role permissions: %w", err)
	}

	adminCount, err := s.userCollection.CountDocuments(ctx, bson.M{"role": users.RoleAdmin})
	if err != nil {
		return fmt.Errorf("check initial admin state: %w", err)
	}
	if adminCount > 0 {
		return nil
	}
	if s.initialAdmin.Name == "" || s.initialAdmin.Email == "" || s.initialAdmin.Password == "" {
		return fmt.Errorf("no administrator exists; configure INITIAL_ADMIN_NAME, INITIAL_ADMIN_EMAIL, and INITIAL_ADMIN_PASSWORD for first initialization")
	}

	email, err := normalizeEmail(s.initialAdmin.Email)
	if err != nil {
		return fmt.Errorf("invalid configured administrator email")
	}
	if err := validatePassword(s.initialAdmin.Password); err != nil {
		return fmt.Errorf("invalid configured administrator password")
	}
	hash, err := hashPassword(s.initialAdmin.Password)
	if err != nil {
		return fmt.Errorf("hash initial administrator password: %w", err)
	}
	now := time.Now().UTC()
	_, err = s.userCollection.InsertOne(ctx, users.User{
		Name: strings.TrimSpace(s.initialAdmin.Name), Email: email,
		Role: users.RoleAdmin, Status: users.StatusActive,
		PasswordHash: hash, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		if mongo.IsDuplicateKeyError(err) {
			adminCount, countErr := s.userCollection.CountDocuments(ctx, bson.M{"role": users.RoleAdmin})
			if countErr == nil && adminCount > 0 {
				return nil
			}
		}
		return fmt.Errorf("create initial administrator: %w", err)
	}
	return nil
}

func (s *Service) Login(ctx context.Context, email, password string) (users.User, string, error) {
	normalized, err := normalizeEmail(email)
	if err != nil || password == "" || len(password) > maxPasswordBytes {
		return users.User{}, "", ErrInvalidCredentials
	}
	var user users.User
	if err := s.userCollection.FindOne(ctx, bson.M{"email": normalized}).Decode(&user); err != nil {
		if !errors.Is(err, mongo.ErrNoDocuments) {
			return users.User{}, "", fmt.Errorf("find account")
		}
		return users.User{}, "", ErrInvalidCredentials
	}
	if user.Status != users.StatusActive || bcryptCompare(user.PasswordHash, password) != nil {
		return users.User{}, "", ErrInvalidCredentials
	}
	signed, _, err := s.tokens.issue(user)
	if err != nil {
		return users.User{}, "", fmt.Errorf("issue access token: %w", err)
	}
	return user, signed, nil
}

func (s *Service) UserByID(ctx context.Context, id bson.ObjectID) (users.User, error) {
	var user users.User
	err := s.userCollection.FindOne(ctx, bson.M{"_id": id}).Decode(&user)
	return user, err
}

func (s *Service) UpdateProfile(ctx context.Context, id bson.ObjectID, name, phoneNumber string, photo []byte, replacePhoto, removePhoto bool) (users.User, error) {
	name = strings.TrimSpace(name)
	phoneNumber = strings.TrimSpace(phoneNumber)
	if err := validateProfileDetails(name, phoneNumber); err != nil {
		return users.User{}, err
	}

	current, err := s.UserByID(ctx, id)
	if err != nil {
		return users.User{}, fmt.Errorf("load profile")
	}
	if current.Status != users.StatusActive {
		return users.User{}, fmt.Errorf("profile is inactive")
	}

	setValues := bson.M{
		"name": name, "phoneNumber": phoneNumber, "updatedAt": time.Now().UTC(),
	}
	update := bson.M{"$set": setValues}
	newPhotoKey := ""
	if replacePhoto {
		newPhotoKey, err = s.saveProfilePhoto(id.Hex(), photo)
		if err != nil {
			return users.User{}, err
		}
		setValues["profilePhotoKey"] = newPhotoKey
	} else if removePhoto {
		update["$unset"] = bson.M{"profilePhotoKey": ""}
	}

	result, err := s.userCollection.UpdateOne(ctx, bson.M{"_id": id, "status": users.StatusActive}, update)
	if err != nil || result.MatchedCount != 1 {
		if newPhotoKey != "" {
			_ = s.removeProfilePhoto(newPhotoKey)
		}
		return users.User{}, fmt.Errorf("update profile")
	}

	updated, err := s.UserByID(ctx, id)
	if err != nil {
		return users.User{}, fmt.Errorf("reload profile")
	}
	if (replacePhoto || removePhoto) && current.ProfilePhotoKey != "" && current.ProfilePhotoKey != newPhotoKey {
		_ = s.removeProfilePhoto(current.ProfilePhotoKey)
	}
	return updated, nil
}

func (s *Service) OpenProfilePhoto(key string) (*os.File, error) {
	if !validProfilePhotoKey(key) {
		return nil, os.ErrNotExist
	}
	return os.Open(filepath.Join(s.profilePhotoDir, key))
}

func (s *Service) ParseToken(raw string) (*Claims, error) { return s.tokens.parse(raw) }

func (s *Service) IsRevoked(ctx context.Context, claims *Claims) (bool, error) {
	hash := digest(claims.ID)
	count, err := s.revokedCollection.CountDocuments(ctx, bson.M{"tokenHash": hash})
	return count > 0, err
}

func (s *Service) Revoke(ctx context.Context, claims *Claims) error {
	if claims.ExpiresAt == nil {
		return fmt.Errorf("token expiration is missing")
	}
	_, err := s.revokedCollection.InsertOne(ctx, users.RevokedToken{
		TokenHash: digest(claims.ID), ExpiresAt: claims.ExpiresAt.Time,
	})
	if mongo.IsDuplicateKeyError(err) {
		return nil
	}
	return err
}

func (s *Service) RequestPasswordReset(ctx context.Context, email string) error {
	if !s.mail.enabled() {
		return ErrPasswordRecoveryDisabled
	}
	normalized, err := normalizeEmail(email)
	if err != nil {
		return nil
	}
	var user users.User
	if err := s.userCollection.FindOne(ctx, bson.M{"email": normalized, "role": users.RoleAdmin}).Decode(&user); err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return nil
		}
		return fmt.Errorf("look up password reset account")
	}
	if user.Status != users.StatusActive {
		return nil
	}
	return s.sendPasswordReset(ctx, user)
}

func (s *Service) RequestManagedUserPasswordReset(ctx context.Context, id bson.ObjectID) error {
	if !s.mail.enabled() {
		return ErrPasswordRecoveryDisabled
	}
	user, err := s.UserByID(ctx, id)
	if err != nil {
		return err
	}
	if user.Status != users.StatusActive {
		return fmt.Errorf("cannot reset an inactive account")
	}
	return s.sendPasswordReset(ctx, user)
}

func (s *Service) sendPasswordReset(ctx context.Context, user users.User) error {
	rawToken := make([]byte, 32)
	if _, err := rand.Read(rawToken); err != nil {
		return fmt.Errorf("generate password reset token: %w", err)
	}
	encodedToken := base64.RawURLEncoding.EncodeToString(rawToken)
	expiresAt := time.Now().UTC().Add(resetTokenTTL)
	result, err := s.userCollection.UpdateOne(ctx, bson.M{"_id": user.ID, "status": users.StatusActive}, bson.M{"$set": bson.M{
		"resetTokenHash": digest(encodedToken), "resetExpiresAt": expiresAt,
	}})
	if err != nil {
		return fmt.Errorf("store password reset token: %w", err)
	}
	if result.MatchedCount != 1 {
		return fmt.Errorf("cannot reset an inactive account")
	}
	if err := s.mail.sendPasswordReset(user.Email, encodedToken); err != nil {
		_, _ = s.userCollection.UpdateOne(ctx, bson.M{"_id": user.ID, "resetTokenHash": digest(encodedToken)}, bson.M{"$unset": bson.M{
			"resetTokenHash": "", "resetExpiresAt": "",
		}})
		return fmt.Errorf("deliver password reset email")
	}
	return nil
}

func (s *Service) ResetPassword(ctx context.Context, token, newPassword string) error {
	if token == "" || len(token) > 128 || validatePassword(newPassword) != nil {
		return ErrInvalidResetToken
	}
	hash, err := hashPassword(newPassword)
	if err != nil {
		return fmt.Errorf("hash new password: %w", err)
	}
	now := time.Now().UTC()
	result, err := s.userCollection.UpdateOne(ctx, bson.M{
		"status":         users.StatusActive,
		"resetTokenHash": digest(token),
		"resetExpiresAt": bson.M{"$gt": now},
	}, bson.M{
		"$set":   bson.M{"passwordHash": hash, "updatedAt": now},
		"$inc":   bson.M{"tokenVersion": 1},
		"$unset": bson.M{"resetTokenHash": "", "resetExpiresAt": ""},
	})
	if err != nil {
		return fmt.Errorf("update password")
	}
	if result.MatchedCount != 1 {
		return ErrInvalidResetToken
	}
	return nil
}

func normalizeEmail(value string) (string, error) {
	address, err := mail.ParseAddress(strings.TrimSpace(value))
	if err != nil || !strings.EqualFold(address.Address, strings.TrimSpace(value)) {
		return "", fmt.Errorf("invalid email address")
	}
	return strings.ToLower(address.Address), nil
}

func digest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}
