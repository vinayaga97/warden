// Package server exposes the engine over HTTP for the Cloudflare Workflow.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/vinayaga97/warden/analyzer/internal/engine"
	"github.com/vinayaga97/warden/analyzer/internal/policy"
	"github.com/vinayaga97/warden/analyzer/internal/rules"
	"github.com/vinayaga97/warden/analyzer/internal/snapshot"
	"github.com/vinayaga97/warden/analyzer/internal/source"
)

// Fetcher abstracts the repository source so handlers are testable.
type Fetcher interface {
	Snapshot(ctx context.Context, repo, ref string) (*snapshot.Snapshot, error)
}

// Server is the analyzer HTTP API.
type Server struct {
	Fetcher     Fetcher
	Policy      *policy.Policy
	Log         *slog.Logger
	ScanTimeout time.Duration
	sem         chan struct{}
}

// New builds a server allowing maxConcurrent scans at once.
func New(f Fetcher, p *policy.Policy, log *slog.Logger, maxConcurrent int) *Server {
	if maxConcurrent < 1 {
		maxConcurrent = 1
	}
	return &Server{Fetcher: f, Policy: p, Log: log, ScanTimeout: 2 * time.Minute, sem: make(chan struct{}, maxConcurrent)}
}

// ScanRequest is the body of POST /v1/scans.
type ScanRequest struct {
	Repo    string          `json:"repo"`
	Ref     string          `json:"ref"` // should be a commit SHA for reproducibility
	Waivers []policy.Waiver `json:"waivers"`
	Policy  *policy.Policy  `json:"policy,omitempty"` // optional override, validated
}

// ScanResponse wraps the report with the scan identity.
type ScanResponse struct {
	Repo string `json:"repo"`
	Ref  string `json:"ref"`
	*engine.Report
}

// Handler returns the routed handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /v1/rules", s.handleRules)
	mux.HandleFunc("POST /v1/scans", s.handleScan)
	return s.logRequests(mux)
}

type ruleDoc struct {
	rules.Meta
	Enabled  bool           `json:"enabled"`
	Waivable bool           `json:"waivable"`
	Severity rules.Severity `json:"severity"`
	Params   rules.Params   `json:"params,omitempty"`
}

func (s *Server) handleRules(w http.ResponseWriter, _ *http.Request) {
	out := []ruleDoc{}
	for _, r := range rules.All() {
		m := r.Meta()
		cfg, ok := s.Policy.Rules[m.ID]
		sev := cfg.Severity
		if sev == "" {
			sev = m.DefaultSeverity
		}
		out = append(out, ruleDoc{Meta: m, Enabled: ok && cfg.IsEnabled(), Waivable: cfg.IsWaivable(), Severity: sev, Params: cfg.Params})
	}
	writeJSON(w, http.StatusOK, map[string]any{"policy": s.Policy.Name, "policyVersion": s.Policy.Version, "rules": out})
}

func (s *Server) handleScan(w http.ResponseWriter, r *http.Request) {
	// Admission control: fail fast with 503 instead of queueing unboundedly.
	// The Workflow treats 503 as retryable with backoff.
	select {
	case s.sem <- struct{}{}:
		defer func() { <-s.sem }()
	default:
		w.Header().Set("Retry-After", "5")
		writeErr(w, http.StatusServiceUnavailable, "busy", "analyzer at capacity")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req ScanRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "invalid JSON body: "+err.Error())
		return
	}
	if err := source.ValidateRepo(req.Repo, req.Ref); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_input", err.Error())
		return
	}
	pol := s.Policy
	if req.Policy != nil {
		if err := req.Policy.Validate(); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid_policy", err.Error())
			return
		}
		pol = req.Policy
	}
	// Validate everything the caller controls before spending a GitHub call.
	if err := pol.ValidateWaivers(req.Waivers); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_waivers", err.Error())
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), s.ScanTimeout)
	defer cancel()
	log := s.Log.With("scanId", r.Header.Get("X-Warden-Scan-Id"), "repo", req.Repo, "ref", req.Ref)

	fetchStart := time.Now()
	snap, err := s.Fetcher.Snapshot(ctx, req.Repo, req.Ref)
	if err != nil {
		status, code := classify(err)
		log.Warn("fetch failed", "err", err, "status", status)
		if status == http.StatusServiceUnavailable {
			w.Header().Set("Retry-After", "30")
		}
		writeErr(w, status, code, err.Error())
		return
	}
	fetchMs := time.Since(fetchStart).Milliseconds()

	rep, err := engine.Run(ctx, snap, pol, req.Waivers, engine.Options{})
	if err != nil {
		status, code := classify(err)
		log.Error("scan failed", "err", err)
		writeErr(w, status, code, err.Error())
		return
	}
	log.Info("scan complete",
		"fetchMs", fetchMs, "analyzeMs", rep.DurationMs, "files", rep.FilesScanned,
		"errors", rep.Summary.Errors, "warnings", rep.Summary.Warnings, "waived", rep.Summary.Waived,
		"pass", rep.Pass, "ruleErrors", len(rep.RuleErrors))
	writeJSON(w, http.StatusOK, ScanResponse{Repo: req.Repo, Ref: req.Ref, Report: rep})
}

// classify maps domain errors to HTTP semantics. 4xx = caller's problem, do
// not retry; 503 = transient, retry with backoff.
func classify(err error) (int, string) {
	switch {
	case errors.Is(err, source.ErrInvalidInput):
		return http.StatusBadRequest, "invalid_input"
	case errors.Is(err, source.ErrNotFound):
		return http.StatusNotFound, "not_found"
	case errors.Is(err, snapshot.ErrTooLarge):
		return http.StatusRequestEntityTooLarge, "too_large"
	case errors.Is(err, source.ErrRateLimited), errors.Is(err, source.ErrUpstream):
		return http.StatusServiceUnavailable, "upstream_unavailable"
	case errors.Is(err, context.DeadlineExceeded):
		return http.StatusGatewayTimeout, "timeout"
	default:
		return http.StatusInternalServerError, "internal"
	}
}

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rw, r)
		s.Log.Info("http", "method", r.Method, "path", r.URL.Path, "status", rw.status,
			"ms", time.Since(start).Milliseconds(), "scanId", r.Header.Get("X-Warden-Scan-Id"))
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) { w.status = code; w.ResponseWriter.WriteHeader(code) }

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]string{"error": code, "message": msg})
}
