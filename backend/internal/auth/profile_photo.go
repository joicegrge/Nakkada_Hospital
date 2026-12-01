package auth

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxProfilePhotoBytes = 5 << 20

var profilePhotoKeyPattern = regexp.MustCompile(`^[a-f0-9]{24}-[a-f0-9]{32}\.(jpg|png|webp)$`)
var profilePhonePattern = regexp.MustCompile(`^[0-9+(). -]{0,32}$`)

func validateProfileDetails(name, phoneNumber string) error {
	if !utf8.ValidString(name) || strings.TrimSpace(name) == "" || len(name) > 120 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return fmt.Errorf("name must be between 1 and 120 bytes")
	}
	if !utf8.ValidString(phoneNumber) || !profilePhonePattern.MatchString(phoneNumber) {
		return fmt.Errorf("phone number is invalid")
	}
	return nil
}

func profilePhotoExtension(content []byte) string {
	if len(content) >= 3 && bytes.Equal(content[:3], []byte{0xff, 0xd8, 0xff}) {
		return ".jpg"
	}
	if len(content) >= 8 && bytes.Equal(content[:8], []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}) {
		return ".png"
	}
	if len(content) >= 12 && string(content[:4]) == "RIFF" && string(content[8:12]) == "WEBP" {
		return ".webp"
	}
	return ""
}

func (s *Service) saveProfilePhoto(userID string, content []byte) (string, error) {
	if len(content) == 0 || len(content) > maxProfilePhotoBytes {
		return "", fmt.Errorf("profile photo must be at most 5 MB")
	}
	extension := profilePhotoExtension(content)
	if extension == "" {
		return "", fmt.Errorf("profile photo must be JPEG, PNG, or WebP")
	}
	if len(userID) != 24 {
		return "", fmt.Errorf("invalid profile owner")
	}
	randomPart := make([]byte, 16)
	if _, err := rand.Read(randomPart); err != nil {
		return "", fmt.Errorf("generate profile photo name")
	}
	key := userID + "-" + hex.EncodeToString(randomPart) + extension
	if err := os.MkdirAll(s.profilePhotoDir, 0700); err != nil {
		return "", fmt.Errorf("prepare profile photo storage")
	}
	path := filepath.Join(s.profilePhotoDir, key)
	if err := os.WriteFile(path, content, 0600); err != nil {
		return "", fmt.Errorf("store profile photo")
	}
	return key, nil
}

func validProfilePhotoKey(key string) bool { return profilePhotoKeyPattern.MatchString(key) }

func (s *Service) removeProfilePhoto(key string) error {
	if !validProfilePhotoKey(key) {
		return os.ErrNotExist
	}
	return os.Remove(filepath.Join(s.profilePhotoDir, key))
}
