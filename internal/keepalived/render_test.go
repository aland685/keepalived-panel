package keepalived

import (
	"strings"
	"testing"

	"github.com/aland685/keepalived-panel/internal/config"
)

func TestRenderKeepalivedConfig(t *testing.T) {
	instances := []config.Instance{
		{
			ID:              "rd01",
			Name:            "RustDesk",
			Enabled:         true,
			Maintenance:     false,
			Role:            "primary",
			Interface:       "eth0",
			VirtualRouterID: 51,
			Priority:        120,
			NoPreempt:       true,
			LocalIP:         "192.168.0.30",
			PeerIPs:         []string{"192.168.0.40"},
			VIPs:            []string{"192.168.0.35/24"},
			AuthPass:        "RdHa2026",
			AdvertInt:       1,
			Checks: []config.HealthCheck{
				{Type: "tcp", Target: "21116", Interval: 3},
				{Type: "http", Target: "http://127.0.0.1:8080/health", Interval: 3},
			},
		},
	}

	bundle := Render("fnos-node", instances, "/data/keepalived/scripts")
	if !strings.Contains(bundle.ConfigText, "state BACKUP") {
		t.Fatalf("expected nopreempt primary to render state BACKUP, got:\n%s", bundle.ConfigText)
	}
	if !strings.Contains(bundle.ConfigText, "nopreempt") {
		t.Fatal("expected nopreempt directive")
	}
	if !strings.Contains(bundle.ConfigText, "unicast_src_ip 192.168.0.30") {
		t.Fatal("expected unicast_src_ip")
	}
	if !strings.Contains(bundle.ConfigText, "192.168.0.35/24") {
		t.Fatal("expected VIP in virtual_ipaddress")
	}

	script := bundle.Scripts["check_rd01.sh"]
	if !strings.Contains(script, "nc -z -w 2 '127.0.0.1' '21116'") {
		t.Fatalf("unexpected tcp check script:\n%s", script)
	}
	if !strings.Contains(script, "curl -fsS -m 3 -o /dev/null 'http://127.0.0.1:8080/health'") {
		t.Fatalf("unexpected http check script:\n%s", script)
	}
}

func TestRenderUDPSNATNotifyHooks(t *testing.T) {
	inst := config.Instance{
		ID: "rd01", Name: "RustDesk", Enabled: true, Role: "primary", Interface: "eth0",
		VirtualRouterID: 51, Priority: 120, LocalIP: "192.168.0.30", PeerIPs: []string{"192.168.0.40"},
		VIPs: []string{"192.168.0.35/24"}, AuthPass: "RdHa2026", UDPSNATPorts: []int{44336},
	}
	bundle := Render("n", []config.Instance{inst}, "/tmp/s")
	for _, want := range []string{"notify_master", "notify_backup", "notify_fault"} {
		if !strings.Contains(bundle.ConfigText, want) {
			t.Fatalf("missing %s in:\n%s", want, bundle.ConfigText)
		}
	}
	s := bundle.Scripts["notify_rd01.sh"]
	if !strings.Contains(s, "-I PREROUTING 1") || !strings.Contains(s, "--to-destination") || !strings.Contains(s, "conntrack -D") || !strings.Contains(s, "apply_port 44336") {
		t.Fatalf("unexpected notify script:\n%s", s)
	}
}

func TestRenderMaintenanceScriptForcesExit1(t *testing.T) {
	instances := []config.Instance{
		{
			ID:              "rd01",
			Name:            "RustDesk",
			Enabled:         true,
			Maintenance:     true,
			Interface:       "eth0",
			VirtualRouterID: 51,
			Priority:        120,
			LocalIP:         "192.168.0.30",
			PeerIPs:         []string{"192.168.0.40"},
			VIPs:            []string{"192.168.0.35/24"},
			AuthPass:        "RdHa2026",
			Checks:          []config.HealthCheck{{Type: "tcp", Target: "21116", Interval: 3}},
		},
	}

	bundle := Render("fnos", instances, "/data/scripts")
	script := bundle.Scripts["check_rd01.sh"]
	if !strings.Contains(script, "exit 1") || strings.Contains(script, "nc -z") {
		t.Fatalf("expected maintenance script to yield immediately with exit 1, got:\n%s", script)
	}
}
