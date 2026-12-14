package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

// HealthCheck defines a local service health probe for an instance.
type HealthCheck struct {
	Type     string `json:"type"`     // "tcp" or "http"
	Target   string `json:"target"`   // e.g. "21116", "127.0.0.1:21116", or "http://127.0.0.1:8080/health"
	Interval int    `json:"interval"` // seconds, default 3
}

// Instance represents one VRRP high-availability service group.
type Instance struct {
	ID              string        `json:"id"`
	Name            string        `json:"name"`
	Enabled         bool          `json:"enabled"`
	Maintenance     bool          `json:"maintenance"`
	Role            string        `json:"role"` // "primary" or "backup"
	Interface       string        `json:"interface"`
	VirtualRouterID int           `json:"virtual_router_id"`
	Priority        int           `json:"priority"`
	NoPreempt       bool          `json:"nopreempt"`
	LocalIP         string        `json:"local_ip"`
	PeerIPs         []string      `json:"peer_ips"`
	VIPs            []string      `json:"vips"`
	AuthPass        string        `json:"auth_pass"`
	AdvertInt       int           `json:"advert_int"`
	UDPSNATPorts    []int         `json:"udp_snat_ports,omitempty"`
	Checks          []HealthCheck `json:"checks"`
}

// NotifyConfig configures Qmsg and optional generic webhook alerts.
type NotifyConfig struct {
	QmsgKey        string `json:"qmsg_key"`
	QmsgMode       string `json:"qmsg_mode"` // "send" (private) or "group"
	QmsgQQ         string `json:"qmsg_qq"`   // optional specific QQ/group number
	WebhookURL     string `json:"webhook_url"`
	NotifyOnMaster bool   `json:"notify_on_master"`
	NotifyOnBackup bool   `json:"notify_on_backup"`
	NotifyOnFault  bool   `json:"notify_on_fault"`
}

// Config is the persisted panel configuration stored in /data/config.json.
type Config struct {
	NodeName          string       `json:"node_name"`
	PeerPanelURL      string       `json:"peer_panel_url"`
	PeerPanelPassword string       `json:"peer_panel_password"`
	Notification      NotifyConfig `json:"notification"`
	Instances         []Instance   `json:"instances"`
}

// Store manages thread-safe access and atomic persistence for Config.
type Store struct {
	mu   sync.RWMutex
	path string
	cfg  Config
}

var (
	ifaceRegex = regexp.MustCompile(`^[a-zA-Z0-9_.:-]+$`)
	passRegex  = regexp.MustCompile(`^[a-zA-Z0-9_!@#$%^&*-]{1,8}$`)
)

// NewStore loads or initializes configuration at path.
func NewStore(path string, defaultNodeName string) (*Store, error) {
	if defaultNodeName == "" {
		if h, err := os.Hostname(); err == nil && h != "" {
			defaultNodeName = h
		} else {
			defaultNodeName = "NAS-Node"
		}
	}

	s := &Store{
		path: path,
		cfg: Config{
			NodeName: defaultNodeName,
			Notification: NotifyConfig{
				QmsgMode:       "send",
				NotifyOnMaster: true,
				NotifyOnBackup: true,
				NotifyOnFault:  true,
			},
			Instances: []Instance{},
		},
	}

	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if err := s.saveLocked(); err != nil {
				return nil, err
			}
			return s, nil
		}
		return nil, fmt.Errorf("read config: %w", err)
	}

	var loaded Config
	if err := json.Unmarshal(data, &loaded); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	if loaded.NodeName == "" {
		loaded.NodeName = defaultNodeName
	}
	if loaded.Notification.QmsgMode == "" {
		loaded.Notification.QmsgMode = "send"
	}
	if loaded.Instances == nil {
		loaded.Instances = []Instance{}
	}
	s.cfg = loaded
	return s, nil
}

// Get returns a deep copy of the current configuration.
func (s *Store) Get() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneConfig(s.cfg)
}

// UpdateSettings updates node name, peer panel info, and notification settings.
func (s *Store) UpdateSettings(nodeName, peerURL, peerPass string, notify NotifyConfig) (Config, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if strings.TrimSpace(nodeName) != "" {
		s.cfg.NodeName = strings.TrimSpace(nodeName)
	}
	s.cfg.PeerPanelURL = strings.TrimRight(strings.TrimSpace(peerURL), "/")
	if peerPass != "__KEEP__" {
		s.cfg.PeerPanelPassword = peerPass
	}
	if notify.QmsgMode != "group" {
		notify.QmsgMode = "send"
	}
	notify.QmsgKey = strings.TrimSpace(notify.QmsgKey)
	notify.QmsgQQ = strings.TrimSpace(notify.QmsgQQ)
	notify.WebhookURL = strings.TrimSpace(notify.WebhookURL)
	s.cfg.Notification = notify

	if err := s.saveLocked(); err != nil {
		return Config{}, err
	}
	return cloneConfig(s.cfg), nil
}

// UpsertInstance adds or updates a VRRP instance after validation.
func (s *Store) UpsertInstance(inst Instance) (Instance, error) {
	normalizeInstance(&inst)
	if err := ValidateInstance(inst); err != nil {
		return Instance{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if inst.ID == "" {
		inst.ID = randomHex(6)
	}

	for _, existing := range s.cfg.Instances {
		if existing.ID != inst.ID && existing.VirtualRouterID == inst.VirtualRouterID && existing.Interface == inst.Interface {
			return Instance{}, fmt.Errorf("virtual_router_id %d already used on interface %s", inst.VirtualRouterID, inst.Interface)
		}
	}

	updated := false
	for i := range s.cfg.Instances {
		if s.cfg.Instances[i].ID == inst.ID {
			s.cfg.Instances[i] = cloneInstance(inst)
			updated = true
			break
		}
	}
	if !updated {
		s.cfg.Instances = append(s.cfg.Instances, cloneInstance(inst))
	}

	if err := s.saveLocked(); err != nil {
		return Instance{}, err
	}
	return cloneInstance(inst), nil
}

// SetMaintenance toggles maintenance mode for an instance.
func (s *Store) SetMaintenance(id string, maintenance bool) (Instance, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for i := range s.cfg.Instances {
		if s.cfg.Instances[i].ID == id {
			s.cfg.Instances[i].Maintenance = maintenance
			if err := s.saveLocked(); err != nil {
				return Instance{}, err
			}
			return cloneInstance(s.cfg.Instances[i]), nil
		}
	}
	return Instance{}, fmt.Errorf("instance %q not found", id)
}

// DeleteInstance removes an instance by ID.
func (s *Store) DeleteInstance(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	for i := range s.cfg.Instances {
		if s.cfg.Instances[i].ID == id {
			s.cfg.Instances = append(s.cfg.Instances[:i], s.cfg.Instances[i+1:]...)
			return s.saveLocked()
		}
	}
	return fmt.Errorf("instance %q not found", id)
}

// BuildPeerCopy creates a mirrored instance configuration for the peer node.
func BuildPeerCopy(src Instance, peerInterface string) (Instance, error) {
	if len(src.PeerIPs) == 0 {
		return Instance{}, errors.New("cannot build peer copy without at least one peer IP")
	}

	peer := cloneInstance(src)
	peer.ID = ""
	peer.Maintenance = false
	if strings.TrimSpace(peerInterface) != "" {
		peer.Interface = strings.TrimSpace(peerInterface)
	}

	newLocal := src.PeerIPs[0]
	newPeers := []string{src.LocalIP}
	for _, extra := range src.PeerIPs[1:] {
		if extra != newLocal {
			newPeers = append(newPeers, extra)
		}
	}
	peer.LocalIP = newLocal
	peer.PeerIPs = newPeers

	if src.Role == "primary" || src.Priority >= 110 {
		peer.Role = "backup"
		if src.Priority > 20 {
			peer.Priority = src.Priority - 20
		} else {
			peer.Priority = 100
		}
	} else {
		peer.Role = "primary"
		if src.Priority <= 234 {
			peer.Priority = src.Priority + 20
		} else {
			peer.Priority = 120
		}
	}

	return peer, nil
}

// ValidateInstance verifies all fields of an Instance before saving or rendering.
func ValidateInstance(inst Instance) error {
	if strings.TrimSpace(inst.Name) == "" {
		return errors.New("instance name is required")
	}
	if !ifaceRegex.MatchString(inst.Interface) {
		return fmt.Errorf("invalid interface name %q", inst.Interface)
	}
	if inst.VirtualRouterID < 1 || inst.VirtualRouterID > 255 {
		return errors.New("virtual_router_id must be between 1 and 255")
	}
	if inst.Priority < 1 || inst.Priority > 254 {
		return errors.New("priority must be between 1 and 254")
	}
	if ip := net.ParseIP(inst.LocalIP); ip == nil || ip.To4() == nil {
		return fmt.Errorf("invalid local_ip %q (must be IPv4)", inst.LocalIP)
	}
	if len(inst.PeerIPs) == 0 {
		return errors.New("at least one peer_ip is required")
	}
	for _, p := range inst.PeerIPs {
		if ip := net.ParseIP(p); ip == nil || ip.To4() == nil {
			return fmt.Errorf("invalid peer_ip %q (must be IPv4)", p)
		}
		if p == inst.LocalIP {
			return fmt.Errorf("peer_ip %q cannot match local_ip", p)
		}
	}
	if len(inst.VIPs) == 0 {
		return errors.New("at least one VIP is required")
	}
	for _, v := range inst.VIPs {
		if _, _, err := net.ParseCIDR(v); err != nil {
			if ip := net.ParseIP(v); ip == nil || ip.To4() == nil {
				return fmt.Errorf("invalid VIP %q (use IPv4 or IPv4/CIDR like 192.168.0.35/24)", v)
			}
		}
	}
	if !passRegex.MatchString(inst.AuthPass) {
		return errors.New("auth_pass must be 1-8 alphanumeric/symbol characters")
	}
	for _, p := range inst.UDPSNATPorts {
		if p < 1 || p > 65535 {
			return fmt.Errorf("invalid udp_snat_port %d (must be 1-65535)", p)
		}
	}
	for i, chk := range inst.Checks {
		if chk.Type != "tcp" && chk.Type != "http" {
			return fmt.Errorf("check #%d: type must be tcp or http", i+1)
		}
		if strings.TrimSpace(chk.Target) == "" {
			return fmt.Errorf("check #%d: target is required", i+1)
		}
		if chk.Type == "http" && !strings.HasPrefix(chk.Target, "http://") && !strings.HasPrefix(chk.Target, "https://") {
			return fmt.Errorf("check #%d: http target must start with http:// or https://", i+1)
		}
	}
	return nil
}

func normalizeInstance(inst *Instance) {
	inst.Name = strings.TrimSpace(inst.Name)
	inst.Interface = strings.TrimSpace(inst.Interface)
	inst.LocalIP = strings.TrimSpace(inst.LocalIP)
	inst.AuthPass = strings.TrimSpace(inst.AuthPass)
	if inst.AuthPass == "" {
		inst.AuthPass = "Ha" + randomHex(3)
	}
	if inst.AdvertInt <= 0 {
		inst.AdvertInt = 1
	}
	if inst.Role != "primary" && inst.Role != "backup" {
		if inst.Priority >= 110 {
			inst.Role = "primary"
		} else {
			inst.Role = "backup"
		}
	}
	if inst.Priority == 0 {
		if inst.Role == "primary" {
			inst.Priority = 120
		} else {
			inst.Priority = 100
		}
	}

	cleanPeers := make([]string, 0, len(inst.PeerIPs))
	for _, p := range inst.PeerIPs {
		p = strings.TrimSpace(p)
		if p != "" {
			cleanPeers = append(cleanPeers, p)
		}
	}
	inst.PeerIPs = cleanPeers

	cleanVIPs := make([]string, 0, len(inst.VIPs))
	for _, v := range inst.VIPs {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if !strings.Contains(v, "/") {
			v += "/24"
		}
		cleanVIPs = append(cleanVIPs, v)
	}
	inst.VIPs = cleanVIPs

	if len(inst.UDPSNATPorts) > 0 {
		seen := make(map[int]bool, len(inst.UDPSNATPorts))
		cleanPorts := make([]int, 0, len(inst.UDPSNATPorts))
		for _, p := range inst.UDPSNATPorts {
			if p > 0 && !seen[p] {
				seen[p] = true
				cleanPorts = append(cleanPorts, p)
			}
		}
		inst.UDPSNATPorts = cleanPorts
	}

	for i := range inst.Checks {
		inst.Checks[i].Type = strings.ToLower(strings.TrimSpace(inst.Checks[i].Type))
		inst.Checks[i].Target = strings.TrimSpace(inst.Checks[i].Target)
		if inst.Checks[i].Interval <= 0 {
			inst.Checks[i].Interval = 3
		}
	}
}

func (s *Store) saveLocked() error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}
	data, err := json.MarshalIndent(s.cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("encode config: %w", err)
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("write temp config: %w", err)
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return fmt.Errorf("rename config: %w", err)
	}
	return nil
}

func cloneConfig(c Config) Config {
	out := c
	out.Instances = make([]Instance, len(c.Instances))
	for i, inst := range c.Instances {
		out.Instances[i] = cloneInstance(inst)
	}
	return out
}

func cloneInstance(inst Instance) Instance {
	out := inst
	out.PeerIPs = append([]string(nil), inst.PeerIPs...)
	out.VIPs = append([]string(nil), inst.VIPs...)
	out.UDPSNATPorts = append([]int(nil), inst.UDPSNATPorts...)
	out.Checks = append([]HealthCheck(nil), inst.Checks...)
	return out
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
