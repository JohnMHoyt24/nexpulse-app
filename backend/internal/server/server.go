package server

import (
	"context"
	"log"
	"net/http"
	"time"

	"github.com/JohnMHoyt24/nexpulse/backend/internal/db"
)

// Pinger is anything that can check database connectivity.
type Pinger interface {
	Ping(ctx context.Context) error
}

// Config holds the settings main reads from the environment.
type Config struct {
	// CookieSecure sets the Secure flag on the session cookie, so browsers
	// only send it over HTTPS. Only local development should turn it off.
	CookieSecure bool

	// MaxMonitorsPerUser caps how many monitors one account may create. It
	// limits how much load one signup can make the checker put on other
	// people's sites.
	MaxMonitorsPerUser int
}

// Server holds the dependencies the HTTP handlers need. pinger and queries
// are interfaces so tests can swap in fakes instead of a real database.
type Server struct {
	pinger       Pinger
	queries      db.Querier
	cfg          Config
	loginLimiter *failureLimiter
}

// New builds the router with every API route registered.
func New(pinger Pinger, queries db.Querier, cfg Config) http.Handler {
	s := &Server{
		pinger:       pinger,
		queries:      queries,
		cfg:          cfg,
		loginLimiter: newFailureLimiter(maxFailedLogins, loginWindow),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealth)

	mux.HandleFunc("POST /api/auth/signup", s.handleSignup)
	mux.HandleFunc("POST /api/auth/login", s.handleLogin)
	mux.HandleFunc("POST /api/auth/logout", s.handleLogout)
	mux.HandleFunc("GET /api/auth/me", s.requireUser(s.handleMe))

	// SECURITY: every route below reads or changes a user's data, so each is
	// wrapped in requireUser and its handlers pass the user's ID to the query.
	mux.HandleFunc("GET /api/monitors", s.requireUser(s.handleListMonitors))
	mux.HandleFunc("POST /api/monitors", s.requireUser(s.handleCreateMonitor))
	mux.HandleFunc("GET /api/monitors/{id}", s.requireUser(s.handleGetMonitor))
	mux.HandleFunc("PUT /api/monitors/{id}", s.requireUser(s.handleUpdateMonitor))
	mux.HandleFunc("DELETE /api/monitors/{id}", s.requireUser(s.handleDeleteMonitor))
	mux.HandleFunc("GET /api/monitors/{id}/results", s.requireUser(s.handleListCheckResults))

	mux.HandleFunc("GET /api/status", s.requireUser(s.handleStatus))

	// SECURITY: rejects state-changing requests that a browser sends from
	// another site (CSRF), using Sec-Fetch-Site, or Origin vs Host as a
	// fallback. Sessions are cookies, so this must wrap every route.
	return http.NewCrossOriginProtection().Handler(mux)
}

type healthResponse struct {
	Status   string `json:"status"`
	Service  string `json:"service"`
	Database string `json:"database"`
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()

	resp := healthResponse{Status: "ok", Service: "nexpulse", Database: "ok"}
	status := http.StatusOK

	if err := s.pinger.Ping(ctx); err != nil {
		log.Printf("health check: database ping failed: %v", err)
		resp.Status = "degraded"
		resp.Database = "unreachable"
		status = http.StatusServiceUnavailable
	}

	writeJSON(w, status, resp)
}
