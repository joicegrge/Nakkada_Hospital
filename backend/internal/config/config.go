package config

import (
	"errors"
	"fmt"
	"net/mail"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

// Config contains the runtime settings required by the API.
type Config struct {
	Port                      string
	MongoURI                  string
	Database                  string
	JWTSecret                 string
	InitialAdminName          string
	InitialAdminEmail         string
	InitialAdminPassword      string
	SMTPHost                  string
	SMTPPort                  string
	SMTPUsername              string
	SMTPPassword              string
	SMTPFrom                  string
	AppBaseURL                string
	ProfilePhotoDir           string
	PatientDocumentDir        string
	CORSAllowedOrigins        []string
	LoginRateLimitMaxAttempts int
	LoginRateLimitWindow      time.Duration
	TrustedProxyCIDRs         []netip.Prefix
}

// Load reads local .env values when available, then validates the effective
// environment. Variables already present in the process take precedence.
func Load() (Config, error) {
	if err := godotenv.Load(); err != nil && !errors.Is(err, os.ErrNotExist) {
		return Config{}, fmt.Errorf("load .env: %w", err)
	}

	cfg := Config{
		Port:                 strings.TrimSpace(os.Getenv("PORT")),
		MongoURI:             strings.TrimSpace(os.Getenv("MONGODB_URI")),
		Database:             strings.TrimSpace(os.Getenv("DB_NAME")),
		JWTSecret:            strings.TrimSpace(os.Getenv("JWT_SECRET")),
		InitialAdminName:     strings.TrimSpace(os.Getenv("INITIAL_ADMIN_NAME")),
		InitialAdminEmail:    strings.TrimSpace(os.Getenv("INITIAL_ADMIN_EMAIL")),
		InitialAdminPassword: os.Getenv("INITIAL_ADMIN_PASSWORD"),
		SMTPHost:             strings.TrimSpace(os.Getenv("SMTP_HOST")),
		SMTPPort:             strings.TrimSpace(os.Getenv("SMTP_PORT")),
		SMTPUsername:         strings.TrimSpace(os.Getenv("SMTP_USERNAME")),
		SMTPPassword:         os.Getenv("SMTP_PASSWORD"),
		SMTPFrom:             strings.TrimSpace(os.Getenv("SMTP_FROM")),
		AppBaseURL:           strings.TrimSpace(os.Getenv("APP_BASE_URL")),
		ProfilePhotoDir:      strings.TrimSpace(os.Getenv("PROFILE_PHOTO_DIR")),
		PatientDocumentDir:   strings.TrimSpace(os.Getenv("PATIENT_DOCUMENT_DIR")),
	}
	var err error
	cfg.LoginRateLimitMaxAttempts, err = positiveIntEnv("LOGIN_RATE_LIMIT_MAX_ATTEMPTS", 5)
	if err != nil {
		return Config{}, err
	}
	cfg.LoginRateLimitWindow, err = positiveDurationEnv("LOGIN_RATE_LIMIT_WINDOW", 15*time.Minute)
	if err != nil {
		return Config{}, err
	}
	cfg.TrustedProxyCIDRs, err = parseTrustedProxyCIDRs(os.Getenv("TRUSTED_PROXY_CIDRS"))
	if err != nil {
		return Config{}, err
	}
	if cfg.ProfilePhotoDir == "" {
		cfg.ProfilePhotoDir = "data/profile-photos"
	}
	if cfg.PatientDocumentDir == "" {
		cfg.PatientDocumentDir = "data/patient-documents"
	}
	if cfg.Port == "" {
		cfg.Port = "8080"
	}
	if cfg.Database == "" {
		cfg.Database = "nakkada_hospital"
	}

	port, err := strconv.Atoi(cfg.Port)
	if err != nil || port < 1 || port > 65535 {
		return Config{}, fmt.Errorf("PORT must be a valid TCP port")
	}
	if cfg.MongoURI == "" {
		return Config{}, fmt.Errorf("MONGODB_URI is required; set it in backend/.env or the process environment")
	}
	if cfg.Database == "" {
		return Config{}, fmt.Errorf("DB_NAME is required")
	}
	if len(cfg.JWTSecret) < 32 {
		return Config{}, fmt.Errorf("JWT_SECRET must contain at least 32 bytes")
	}
	if rawOrigins := strings.TrimSpace(os.Getenv("CORS_ALLOWED_ORIGINS")); rawOrigins == "" {
		cfg.CORSAllowedOrigins = []string{"http://localhost:5500", "http://127.0.0.1:5500"}
	} else {
		var err error
		cfg.CORSAllowedOrigins, err = validateOrigins(rawOrigins)
		if err != nil {
			return Config{}, err
		}
	}

	adminValues := []string{cfg.InitialAdminName, cfg.InitialAdminEmail, cfg.InitialAdminPassword}
	adminProvided := 0
	for _, value := range adminValues {
		if value != "" {
			adminProvided++
		}
	}
	if adminProvided != 0 && adminProvided != len(adminValues) {
		return Config{}, fmt.Errorf("INITIAL_ADMIN_NAME, INITIAL_ADMIN_EMAIL, and INITIAL_ADMIN_PASSWORD must be provided together")
	}
	if adminProvided == len(adminValues) {
		if _, err := parseEmail(cfg.InitialAdminEmail); err != nil {
			return Config{}, fmt.Errorf("INITIAL_ADMIN_EMAIL must be a valid email address")
		}
		if len(cfg.InitialAdminPassword) < 12 || len(cfg.InitialAdminPassword) > 72 {
			return Config{}, fmt.Errorf("INITIAL_ADMIN_PASSWORD must be 12 to 72 bytes")
		}
	}

	smtpValues := []string{cfg.SMTPHost, cfg.SMTPPort, cfg.SMTPUsername, cfg.SMTPPassword, cfg.SMTPFrom, cfg.AppBaseURL}
	smtpProvided := 0
	for _, value := range smtpValues {
		if value != "" {
			smtpProvided++
		}
	}
	if smtpProvided != 0 && smtpProvided != len(smtpValues) {
		return Config{}, fmt.Errorf("SMTP_HOST, SMTP_PORT, SMTP_USERNAME, SMTP_PASSWORD, SMTP_FROM, and APP_BASE_URL must be configured together")
	}
	if smtpProvided == len(smtpValues) {
		smtpPort, err := strconv.Atoi(cfg.SMTPPort)
		if err != nil || smtpPort < 1 || smtpPort > 65535 {
			return Config{}, fmt.Errorf("SMTP_PORT must be a valid TCP port")
		}
		if _, err := parseEmail(cfg.SMTPFrom); err != nil {
			return Config{}, fmt.Errorf("SMTP_FROM must be a valid email address")
		}
		baseURL, err := url.ParseRequestURI(cfg.AppBaseURL)
		if err != nil || baseURL.Host == "" || (baseURL.Scheme != "https" && !(baseURL.Scheme == "http" && (baseURL.Hostname() == "localhost" || baseURL.Hostname() == "127.0.0.1"))) {
			return Config{}, fmt.Errorf("APP_BASE_URL must use HTTPS (HTTP is allowed only for localhost)")
		}
	}

	return cfg, nil
}

func positiveIntEnv(name string, fallback int) (int, error) {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 1 {
		return 0, fmt.Errorf("%s must be a positive integer", name)
	}
	return value, nil
}

func positiveDurationEnv(name string, fallback time.Duration) (time.Duration, error) {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback, nil
	}
	value, err := time.ParseDuration(raw)
	if err != nil || value <= 0 {
		return 0, fmt.Errorf("%s must be a positive Go duration such as 15m", name)
	}
	return value, nil
}

func parseTrustedProxyCIDRs(raw string) ([]netip.Prefix, error) {
	var prefixes []netip.Prefix
	for _, item := range strings.Split(raw, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		prefix, err := netip.ParsePrefix(item)
		if err != nil {
			return nil, fmt.Errorf("TRUSTED_PROXY_CIDRS must be comma-separated CIDR ranges")
		}
		prefixes = append(prefixes, prefix.Masked())
	}
	return prefixes, nil
}

func validateOrigins(raw string) ([]string, error) {
	origins := make([]string, 0)
	seen := make(map[string]struct{})
	for _, value := range strings.Split(raw, ",") {
		value = strings.TrimSpace(value)
		parsed, err := url.Parse(value)
		if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || (parsed.Path != "" && parsed.Path != "/") || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			return nil, fmt.Errorf("CORS_ALLOWED_ORIGINS must be comma-separated HTTP or HTTPS origins")
		}
		origin := strings.ToLower(parsed.Scheme) + "://" + strings.ToLower(parsed.Host)
		if _, exists := seen[origin]; !exists {
			seen[origin] = struct{}{}
			origins = append(origins, origin)
		}
	}
	if len(origins) == 0 {
		return nil, fmt.Errorf("CORS_ALLOWED_ORIGINS must include at least one origin")
	}
	return origins, nil
}

func parseEmail(value string) (string, error) {
	address, err := mail.ParseAddress(value)
	if err != nil || !strings.EqualFold(address.Address, strings.TrimSpace(value)) {
		return "", fmt.Errorf("invalid email")
	}
	return strings.ToLower(address.Address), nil
}
