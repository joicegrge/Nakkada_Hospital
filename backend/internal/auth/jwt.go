package auth

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"nakkada-hospital/backend/internal/users"
)

const (
	accessTokenTTL = 8 * time.Hour
	jwtIssuer      = "nakkada-hospital-api"
)

type Claims struct {
	TokenVersion int `json:"ver"`
	jwt.RegisteredClaims
}

type tokenManager struct {
	secret []byte
}

func newTokenManager(secret string) tokenManager {
	return tokenManager{secret: []byte(secret)}
}

func (m tokenManager) issue(user users.User) (string, *Claims, error) {
	identifier := make([]byte, 32)
	if _, err := rand.Read(identifier); err != nil {
		return "", nil, fmt.Errorf("generate token identifier: %w", err)
	}
	now := time.Now().UTC()
	claims := &Claims{
		TokenVersion: user.TokenVersion,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    jwtIssuer,
			Subject:   user.ID.Hex(),
			ID:        base64.RawURLEncoding.EncodeToString(identifier),
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(accessTokenTTL)),
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := token.SignedString(m.secret)
	if err != nil {
		return "", nil, fmt.Errorf("sign access token: %w", err)
	}
	return signed, claims, nil
}

func (m tokenManager) parse(raw string) (*Claims, error) {
	claims := &Claims{}
	token, err := jwt.ParseWithClaims(raw, claims, func(token *jwt.Token) (any, error) {
		if token.Method != jwt.SigningMethodHS256 {
			return nil, fmt.Errorf("unexpected signing method")
		}
		return m.secret, nil
	}, jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}), jwt.WithIssuer(jwtIssuer), jwt.WithExpirationRequired())
	if err != nil || token == nil || !token.Valid || claims.Subject == "" || claims.ID == "" {
		return nil, fmt.Errorf("invalid access token")
	}
	return claims, nil
}
