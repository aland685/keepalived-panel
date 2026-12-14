package config

import (
	"path/filepath"
	"testing"
)

func TestStoreUpsertAndBuildPeerCopy(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(filepath.Join(dir, "config.json"), "飞牛NAS")
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}

	inst, err := store.UpsertInstance(Instance{
		Name:            "RustDesk 中转",
		Enabled:         true,
		Role:            "primary",
		Interface:       "eth0",
		VirtualRouterID: 51,
		Priority:        120,
		NoPreempt:       true,
		LocalIP:         "192.168.0.30",
		PeerIPs:         []string{"192.168.0.40"},
		VIPs:            []string{"192.168.0.35"},
		AuthPass:        "RdHa2026",
		Checks: []HealthCheck{
			{Type: "tcp", Target: "21116", Interval: 3},
			{Type: "tcp", Target: "21117", Interval: 3},
		},
	})
	if err != nil {
		t.Fatalf("UpsertInstance failed: %v", err)
	}
	if inst.ID == "" {
		t.Fatal("expected generated instance ID")
	}
	if len(inst.VIPs) != 1 || inst.VIPs[0] != "192.168.0.35/24" {
		t.Fatalf("expected CIDR normalized VIP, got %v", inst.VIPs)
	}

	peer, err := BuildPeerCopy(inst, "ovs_eth0")
	if err != nil {
		t.Fatalf("BuildPeerCopy failed: %v", err)
	}
	if peer.LocalIP != "192.168.0.40" || len(peer.PeerIPs) != 1 || peer.PeerIPs[0] != "192.168.0.30" {
		t.Fatalf("peer IP swap mismatch: local=%s peers=%v", peer.LocalIP, peer.PeerIPs)
	}
	if peer.Priority != 100 || peer.Role != "backup" {
		t.Fatalf("expected backup priority 100, got role=%s priority=%d", peer.Role, peer.Priority)
	}
	if peer.Interface != "ovs_eth0" {
		t.Fatalf("expected interface ovs_eth0, got %s", peer.Interface)
	}
}

func TestUDPSNATPortsNormalizeAndPeerCopy(t *testing.T) {
	store, _ := NewStore(filepath.Join(t.TempDir(), "config.json"), "N")
	inst, err := store.UpsertInstance(Instance{
		Name: "RD", Enabled: true, Role: "primary", Interface: "eth0", VirtualRouterID: 60, Priority: 120,
		LocalIP: "192.168.0.30", PeerIPs: []string{"192.168.0.40"}, VIPs: []string{"192.168.0.35"},
		AuthPass: "RdHa2026", UDPSNATPorts: []int{44336, 44336, 0, 21116},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(inst.UDPSNATPorts) != 2 || inst.UDPSNATPorts[0] != 44336 || inst.UDPSNATPorts[1] != 21116 {
		t.Fatalf("unexpected ports: %v", inst.UDPSNATPorts)
	}
	peer, err := BuildPeerCopy(inst, "")
	if err != nil || len(peer.UDPSNATPorts) != 2 {
		t.Fatalf("peer copy lost ports: %v %v", peer.UDPSNATPorts, err)
	}
	bad := inst
	bad.ID = ""
	bad.VirtualRouterID = 61
	bad.UDPSNATPorts = []int{70000}
	if _, err := store.UpsertInstance(bad); err == nil {
		t.Fatal("expected invalid port error")
	}
}

func TestStoreRejectsDuplicateVRID(t *testing.T) {
	dir := t.TempDir()
	store, _ := NewStore(filepath.Join(dir, "config.json"), "NodeA")

	base := Instance{
		Name:            "Svc1",
		Enabled:         true,
		Role:            "primary",
		Interface:       "eth0",
		VirtualRouterID: 51,
		Priority:        120,
		LocalIP:         "192.168.0.30",
		PeerIPs:         []string{"192.168.0.40"},
		VIPs:            []string{"192.168.0.35/24"},
		AuthPass:        "RdHa2026",
	}
	if _, err := store.UpsertInstance(base); err != nil {
		t.Fatalf("first insert failed: %v", err)
	}
	base.Name = "Svc2"
	if _, err := store.UpsertInstance(base); err == nil {
		t.Fatal("expected duplicate VRID error")
	}
}
