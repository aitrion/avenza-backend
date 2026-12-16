// Package health reports whether the API and its dependencies are usable.
package health

import (
	"context"
	"time"
)

// Status values reported by the health check.
const (
	StatusOK          = "ok"
	StatusUnavailable = "unavailable"
	StatusUp          = "up"
	StatusDown        = "down"
)

// Pinger is satisfied by the database client.
type Pinger interface {
	Ping(ctx context.Context) error
}

// Report is the health check result. It must never contain hosts,
// connection strings or raw error messages.
type Report struct {
	Status        string           `json:"status"`
	Version       string           `json:"version"`
	UptimeSeconds int64            `json:"uptimeSeconds"`
	Checks        map[string]Check `json:"checks"`
}

// Check is the result for a single dependency.
type Check struct {
	Status    string `json:"status"`
	LatencyMS int64  `json:"latencyMs"`
}

// Healthy reports whether every dependency is up.
func (r Report) Healthy() bool { return r.Status == StatusOK }

// Service runs dependency checks.
type Service struct {
	db      Pinger
	version string
	started time.Time
	now     func() time.Time
}

// NewService creates a health service.
func NewService(db Pinger, version string, started time.Time) *Service {
	return &Service{db: db, version: version, started: started, now: time.Now}
}

// Check pings every dependency and returns the aggregated report.
// The returned error is the internal cause of a failure, for logging only.
func (s *Service) Check(ctx context.Context) (Report, error) {
	start := s.now()
	err := s.db.Ping(ctx)
	db := Check{Status: StatusUp, LatencyMS: s.now().Sub(start).Milliseconds()}

	report := Report{
		Status:        StatusOK,
		Version:       s.version,
		UptimeSeconds: int64(s.now().Sub(s.started).Seconds()),
		Checks:        map[string]Check{"database": db},
	}
	if err != nil {
		db.Status = StatusDown
		report.Checks["database"] = db
		report.Status = StatusUnavailable
	}
	return report, err
}
