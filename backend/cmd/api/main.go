package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"go.mongodb.org/mongo-driver/v2/mongo"
	"nakkada-hospital/backend/internal/auth"
	"nakkada-hospital/backend/internal/config"
	"nakkada-hospital/backend/internal/database"
	"nakkada-hospital/backend/internal/httpapi"
	"nakkada-hospital/backend/internal/patientdata"
)

type api struct {
	dbClient *mongo.Client
}

type healthResponse struct {
	Status  string `json:"status"`
	Message string `json:"message"`
}

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("configuration error: %v", err)
	}

	startupCtx, startupCancel := context.WithTimeout(context.Background(), 15*time.Second)
	client, db, err := database.Connect(startupCtx, cfg.MongoURI, cfg.Database)
	startupCancel()
	if err != nil {
		log.Fatalf("MongoDB connection failed: %v", err)
	}

	authService := auth.NewService(db, cfg.JWTSecret, auth.InitialAdmin{
		Name: cfg.InitialAdminName, Email: cfg.InitialAdminEmail, Password: cfg.InitialAdminPassword,
	}, auth.MailConfig{
		Host: cfg.SMTPHost, Port: cfg.SMTPPort, Username: cfg.SMTPUsername,
		Password: cfg.SMTPPassword, From: cfg.SMTPFrom, BaseURL: cfg.AppBaseURL,
	}, cfg.ProfilePhotoDir)
	initCtx, initCancel := context.WithTimeout(context.Background(), 20*time.Second)
	if err := authService.Initialize(initCtx); err != nil {
		initCancel()
		disconnectCtx, disconnectCancel := context.WithTimeout(context.Background(), 10*time.Second)
		_ = client.Disconnect(disconnectCtx)
		disconnectCancel()
		log.Fatalf("authentication initialization failed: %v", err)
	}
	initCancel()
	patientData := patientdata.New(db, cfg.PatientDocumentDir)
	patientData.SetPermissionLoader(authService.PermissionsForRole)
	dataInitCtx, dataInitCancel := context.WithTimeout(context.Background(), 15*time.Second)
	if err := patientData.Initialize(dataInitCtx); err != nil {
		dataInitCancel()
		disconnectCtx, disconnectCancel := context.WithTimeout(context.Background(), 10*time.Second)
		_ = client.Disconnect(disconnectCtx)
		disconnectCancel()
		log.Fatalf("patient data initialization failed: %v", err)
	}
	dataInitCancel()
	loginLimiter := auth.NewLoginRateLimiter(cfg.LoginRateLimitMaxAttempts, cfg.LoginRateLimitWindow, cfg.TrustedProxyCIDRs)
	defer loginLimiter.Close()
	authHandlers := auth.NewHandlers(authService, loginLimiter)
	adminRoute := func(handler http.HandlerFunc) http.Handler {
		return auth.RequireAuth(authService, auth.RequireRole(auth.RoleAdmin, handler))
	}

	service := &api{dbClient: client}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", service.health)
	mux.HandleFunc("GET /api/health/db", service.databaseHealth)
	mux.HandleFunc("POST /api/auth/login", authHandlers.Login)
	mux.Handle("POST /api/auth/logout", auth.RequireAuth(authService, http.HandlerFunc(authHandlers.Logout)))
	mux.Handle("GET /api/auth/me", auth.RequireAuth(authService, http.HandlerFunc(authHandlers.Me)))
	mux.Handle("GET /api/auth/doctors", auth.RequireAuth(authService, http.HandlerFunc(authHandlers.ListDoctors)))
	mux.Handle("PATCH /api/auth/profile", auth.RequireAuth(authService, http.HandlerFunc(authHandlers.UpdateProfile)))
	mux.Handle("GET /api/auth/profile-photo", auth.RequireAuth(authService, http.HandlerFunc(authHandlers.ProfilePhoto)))
	mux.Handle("GET /api/admin/users", adminRoute(authHandlers.ListUsers))
	mux.Handle("POST /api/admin/users", adminRoute(authHandlers.CreateUser))
	mux.Handle("GET /api/admin/users/{id}", adminRoute(authHandlers.GetUser))
	mux.Handle("PATCH /api/admin/users/{id}", adminRoute(authHandlers.UpdateUser))
	mux.Handle("PATCH /api/admin/users/{id}/status", adminRoute(authHandlers.SetUserStatus))
	mux.Handle("POST /api/admin/users/{id}/password-reset", adminRoute(authHandlers.ResetUserPassword))
	mux.Handle("GET /api/admin/roles", adminRoute(authHandlers.ListRoles))
	mux.Handle("GET /api/admin/roles/{role}/permissions", adminRoute(authHandlers.GetRolePermissions))
	mux.Handle("PUT /api/admin/roles/{role}/permissions", adminRoute(authHandlers.UpdateRolePermissions))
	patientData.Register(mux, func(permission string, handler http.Handler) http.Handler {
		return auth.RequireAuth(authService, auth.RequirePermission(authService, permission, handler))
	})
	patientData.RegisterReports(mux, func(handler http.Handler) http.Handler {
		return auth.RequireAuth(authService, auth.RequirePermission(authService, "reports.view", handler))
	})
	patientData.RegisterDocuments(mux, func(permission string, handler http.Handler) http.Handler {
		return auth.RequireAuth(authService, auth.RequirePermission(authService, permission, handler))
	}, cfg.PatientDocumentDir)
	mux.HandleFunc("POST /api/auth/forgot-password", authHandlers.ForgotPassword)
	mux.HandleFunc("POST /api/auth/reset-password", authHandlers.ResetPassword)

	server := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           httpapi.WithCORS(cfg.CORSAllowedOrigins, mux),
		ReadHeaderTimeout: 5 * time.Second,
	}

	shutdownCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	serverErr := make(chan error, 1)
	go func() {
		log.Printf("Nakkada Hospital API listening on :%s", cfg.Port)
		serverErr <- server.ListenAndServe()
	}()

	select {
	case err := <-serverErr:
		if !errors.Is(err, http.ErrServerClosed) {
			log.Printf("HTTP server stopped: %v", err)
		}
	case <-shutdownCtx.Done():
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(ctx); err != nil {
			log.Printf("HTTP server shutdown: %v", err)
		}
	}

	disconnectCtx, disconnectCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer disconnectCancel()
	if err := client.Disconnect(disconnectCtx); err != nil {
		log.Printf("MongoDB disconnect: %v", err)
	}
}

func (a *api) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, healthResponse{
		Status:  "ok",
		Message: "Nakkada Hospital API is running",
	})
}

func (a *api) databaseHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if err := database.Ping(ctx, a.dbClient); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, healthResponse{
			Status:  "error",
			Message: "Database is unavailable",
		})
		return
	}

	writeJSON(w, http.StatusOK, healthResponse{
		Status:  "ok",
		Message: "Database is reachable",
	})
}

func writeJSON(w http.ResponseWriter, status int, value healthResponse) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		log.Printf("write health response: %v", err)
	}
}
