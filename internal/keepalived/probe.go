package keepalived

import (
	"context"
	"net"
	"net/http"
	"time"

	"github.com/aland685/keepalived-panel/internal/config"
)

// CheckResult represents the live probe outcome of a single HealthCheck.
type CheckResult struct {
	Type      string `json:"type"`
	Target    string `json:"target"`
	Healthy   bool   `json:"healthy"`
	LatencyMs int64  `json:"latency_ms"`
	Error     string `json:"error,omitempty"`
}

// RunChecks executes all health checks for an instance concurrently.
func RunChecks(ctx context.Context, checks []config.HealthCheck) (bool, []CheckResult) {
	if len(checks) == 0 {
		return true, []CheckResult{}
	}

	results := make([]CheckResult, len(checks))
	allHealthy := true

	for i, chk := range checks {
		res := runSingleCheck(ctx, chk)
		results[i] = res
		if !res.Healthy {
			allHealthy = false
		}
	}
	return allHealthy, results
}

func runSingleCheck(ctx context.Context, chk config.HealthCheck) CheckResult {
	start := time.Now()
	res := CheckResult{
		Type:   chk.Type,
		Target: chk.Target,
	}

	switch chk.Type {
	case "tcp":
		host, port := ParseTCPTarget(chk.Target)
		d := net.Dialer{Timeout: 2 * time.Second}
		conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, port))
		res.LatencyMs = time.Since(start).Milliseconds()
		if err != nil {
			res.Error = err.Error()
			return res
		}
		_ = conn.Close()
		res.Healthy = true
		return res

	case "http":
		client := &http.Client{Timeout: 3 * time.Second}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, chk.Target, nil)
		if err != nil {
			res.Error = err.Error()
			return res
		}
		resp, err := client.Do(req)
		res.LatencyMs = time.Since(start).Milliseconds()
		if err != nil {
			res.Error = err.Error()
			return res
		}
		_ = resp.Body.Close()
		if resp.StatusCode >= 200 && resp.StatusCode < 400 {
			res.Healthy = true
		} else {
			res.Error = resp.Status
		}
		return res

	default:
		res.Error = "unsupported check type"
		return res
	}
}
