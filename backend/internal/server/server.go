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

// Server holds the dependencies the HTTP handlers need. Both are interfaces
// so tests can swap in fakes instead of a real database.
type Server struct {
	pinger  Pinger
	queries db.Querier
}

// New builds the router with every API route registered.
func New(pinger Pinger, queries db.Querier) http.Handler {
	s := &Server{pinger: pinger, queries: queries}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealth)

	mux.HandleFunc("GET /api/monitors", s.handleListMonitors)
	mux.HandleFunc("POST /api/monitors", s.handleCreateMonitor)
	mux.HandleFunc("GET /api/monitors/{id}", s.handleGetMonitor)
	mux.HandleFunc("PUT /api/monitors/{id}", s.handleUpdateMonitor)
	mux.HandleFunc("DELETE /api/monitors/{id}", s.handleDeleteMonitor)
	mux.HandleFunc("GET /api/monitors/{id}/results", s.handleListCheckResults)

	mux.HandleFunc("GET /api/status", s.handleStatus)

	return mux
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
