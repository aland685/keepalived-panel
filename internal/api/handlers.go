package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"strings"
	"time"

	"github.com/aland685/keepalived-panel/internal/auth"
	"github.com/aland685/keepalived-panel/internal/config"
	"github.com/aland685/keepalived-panel/internal/keepalived"
	"github.com/aland685/keepalived-panel/internal/network"
	"github.com/aland685/keepalived-panel/internal/notify"
)

// Server wires HTTP routes for the management panel.
type Server struct {
	store    *config.Store
	auth     *auth.Manager
	manager  *keepalived.Manager
	notifier *notify.Sender
	webFS    fs.FS
	version  string
	httpCli  *http.Client
}

// NewServer constructs an API Server.
func NewServer(store *config.Store, authMgr *auth.Manager, mgr *keepalived.Manager, notifier *notify.Sender, webFS fs.FS, version string) *Server {
	return &Server{
		store:    store,
		auth:     authMgr,
		manager:  mgr,
		notifier: notifier,
		webFS:    webFS,
		version:  version,
		httpCli:  &http.Client{Timeout: 3 * time.Second},
	}
}

// Handler returns the root http.Handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /api/auth/me", s.handleAuthMe)
	mux.HandleFunc("POST /api/auth/login", s.handleLogin)
	mux.HandleFunc("POST /api/auth/logout", s.handleLogout)

	mux.HandleFunc("GET /api/overview", s.requireAuth(s.handleOverview))
	mux.HandleFunc("GET /api/peer/summary", s.requireAuth(s.handlePeerSummary))
	mux.HandleFunc("POST /api/settings", s.requireAuth(s.handleUpdateSettings))
	mux.HandleFunc("POST /api/notify/test", s.requireAuth(s.handleTestNotify))

	mux.HandleFunc("POST /api/instances", s.requireAuth(s.handleUpsertInstance))
	mux.HandleFunc("POST /api/instances/import", s.requireAuth(s.handleImportInstance))
	mux.HandleFunc("DELETE /api/instances/{id}", s.requireAuth(s.handleDeleteInstance))
	mux.HandleFunc("POST /api/instances/{id}/maintenance", s.requireAuth(s.handleToggleMaintenance))
	mux.HandleFunc("POST /api/instances/{id}/peer-export", s.requireAuth(s.handlePeerExport))
	mux.HandleFunc("POST /api/instances/{id}/sync-peer", s.requireAuth(s.handleSyncToPeer))
	mux.HandleFunc("POST /api/sync/receive", s.requireAuth(s.handleReceiveSync))

	mux.HandleFunc("GET /api/logs", s.requireAuth(s.handleLogs))

	fileServer := http.FileServer(http.FS(s.webFS))
	mux.Handle("/", fileServer)

	return mux
}

func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.auth.VerifyRequest(r) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		next(w, r)
	}
}

func (s *Server) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{
		"authenticated": s.auth.VerifyRequest(r),
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	if err := s.auth.CheckPassword(auth.ClientIP(r), body.Password); err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": err.Error()})
		return
	}
	s.auth.IssueCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	s.auth.ClearCookie(w)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

type instanceView struct {
	config.Instance
	Status keepalived.InstanceStatus `json:"status"`
}

type peerSummary struct {
	NodeName          string                               `json:"node_name"`
	KeepalivedRunning bool                                 `json:"keepalived_running"`
	DefaultInterface  string                               `json:"default_interface"`
	Instances         []instanceView                       `json:"instances"`
	Reachable         bool                                 `json:"reachable"`
	Error             string                               `json:"error,omitempty"`
}

type splitBrainAlert struct {
	VirtualRouterID int      `json:"virtual_router_id"`
	InstanceName    string   `json:"instance_name"`
	VIPs            []string `json:"vips"`
	Message         string   `json:"message"`
}

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	cfg := s.store.Get()
	running, lastErr, statuses := s.manager.GetRuntimeInfo()
	ifaces, defIface, _ := network.DetectInterfaces()

	views := make([]instanceView, 0, len(cfg.Instances))
	for _, inst := range cfg.Instances {
		st, ok := statuses[inst.ID]
		if !ok {
			st = keepalived.InstanceStatus{
				ID:      inst.ID,
				Name:    inst.Name,
				State:   "UNKNOWN",
				Healthy: true,
			}
		}
		views = append(views, instanceView{Instance: inst, Status: st})
	}

	var peer *peerSummary
	var alerts []splitBrainAlert
	if cfg.PeerPanelURL != "" {
		p := s.fetchPeerSummary(r.Context(), cfg.PeerPanelURL, cfg.PeerPanelPassword)
		peer = &p
		if p.Reachable {
			alerts = detectSplitBrain(cfg.NodeName, views, p)
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"version":            s.version,
		"node_name":          cfg.NodeName,
		"peer_panel_url":     cfg.PeerPanelURL,
		"has_peer_password":  cfg.PeerPanelPassword != "",
		"keepalived_running": running,
		"last_error":         lastErr,
		"interfaces":         ifaces,
		"default_interface":  defIface,
		"notification":       cfg.Notification,
		"instances":          views,
		"peer_summary":       peer,
		"split_brain_alerts": alerts,
	})
}

func (s *Server) handlePeerSummary(w http.ResponseWriter, r *http.Request) {
	cfg := s.store.Get()
	running, _, statuses := s.manager.GetRuntimeInfo()
	_, defIface, _ := network.DetectInterfaces()

	views := make([]instanceView, 0, len(cfg.Instances))
	for _, inst := range cfg.Instances {
		st := statuses[inst.ID]
		views = append(views, instanceView{Instance: inst, Status: st})
	}
	writeJSON(w, http.StatusOK, peerSummary{
		NodeName:          cfg.NodeName,
		KeepalivedRunning: running,
		DefaultInterface:  defIface,
		Instances:         views,
		Reachable:         true,
	})
}

func (s *Server) handleUpdateSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		NodeName          string              `json:"node_name"`
		PeerPanelURL      string              `json:"peer_panel_url"`
		PeerPanelPassword string              `json:"peer_panel_password"`
		Notification      config.NotifyConfig `json:"notification"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	updated, err := s.store.UpdateSettings(body.NodeName, body.PeerPanelURL, body.PeerPanelPassword, body.Notification)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if err := s.manager.Apply(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "node_name": updated.NodeName})
}

func (s *Server) handleTestNotify(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Notification *config.NotifyConfig `json:"notification"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	cfg := s.store.Get()
	notifyCfg := cfg.Notification
	if body.Notification != nil {
		notifyCfg = *body.Notification
	}
	if strings.TrimSpace(notifyCfg.QmsgKey) == "" && strings.TrimSpace(notifyCfg.WebhookURL) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请先填写 Qmsg Key 或 Webhook URL"})
		return
	}
	if err := s.notifier.Send(r.Context(), notifyCfg, cfg.NodeName, "测试通知", "TEST", "这是一条来自 keepalived-panel 的测试推送，配置正常！"); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleUpsertInstance(w http.ResponseWriter, r *http.Request) {
	var inst config.Instance
	if err := json.NewDecoder(r.Body).Decode(&inst); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	saved, err := s.store.UpsertInstance(inst)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := s.manager.Apply(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) handleDeleteInstance(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.store.DeleteInstance(id); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	if err := s.manager.Apply(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleToggleMaintenance(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Maintenance bool `json:"maintenance"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	saved, err := s.store.SetMaintenance(id, body.Maintenance)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	if err := s.manager.Apply(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) handlePeerExport(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	inst, ok := s.findInstance(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "instance not found"})
		return
	}
	peerInst, err := config.BuildPeerCopy(inst, "")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, peerInst)
}

func (s *Server) handleImportInstance(w http.ResponseWriter, r *http.Request) {
	var inst config.Instance
	if err := json.NewDecoder(r.Body).Decode(&inst); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	inst.ID = ""
	if inst.Interface == "" {
		_, defIface, _ := network.DetectInterfaces()
		inst.Interface = defIface
	}
	saved, err := s.store.UpsertInstance(inst)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := s.manager.Apply(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) handleSyncToPeer(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	inst, ok := s.findInstance(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "instance not found"})
		return
	}
	cfg := s.store.Get()
	if cfg.PeerPanelURL == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请先在系统设置中填写对端面板地址"})
		return
	}
	peerInst, err := config.BuildPeerCopy(inst, "")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	peerInst.Interface = "__AUTO__"

	payload, _ := json.Marshal(peerInst)
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, cfg.PeerPanelURL+"/api/sync/receive", bytes.NewReader(payload))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	req.Header.Set("Content-Type", "application/json")
	if cfg.PeerPanelPassword != "" {
		req.Header.Set("X-Panel-Password", cfg.PeerPanelPassword)
	}
	resp, err := s.httpCli.Do(req)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "连接对端面板失败: " + err.Error()})
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 {
		var errBody map[string]string
		_ = json.NewDecoder(resp.Body).Decode(&errBody)
		msg := errBody["error"]
		if msg == "" {
			msg = resp.Status
		}
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "对端返回错误: " + msg})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleReceiveSync(w http.ResponseWriter, r *http.Request) {
	var inst config.Instance
	if err := json.NewDecoder(r.Body).Decode(&inst); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	if inst.Interface == "" || inst.Interface == "__AUTO__" {
		_, defIface, _ := network.DetectInterfaces()
		if defIface == "" {
			defIface = "eth0"
		}
		inst.Interface = defIface
	}

	// Update existing instance with same virtual_router_id to avoid duplicates on re-sync.
	cfg := s.store.Get()
	inst.ID = ""
	for _, existing := range cfg.Instances {
		if existing.VirtualRouterID == inst.VirtualRouterID {
			inst.ID = existing.ID
			break
		}
	}

	saved, err := s.store.UpsertInstance(inst)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := s.manager.Apply(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"logs":            s.manager.GetLogs(),
		"rendered_config": s.manager.RenderedConfig(),
	})
}

func (s *Server) fetchPeerSummary(ctx context.Context, peerURL, peerPass string) peerSummary {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, peerURL+"/api/peer/summary", nil)
	if err != nil {
		return peerSummary{Reachable: false, Error: err.Error()}
	}
	if peerPass != "" {
		req.Header.Set("X-Panel-Password", peerPass)
	}
	resp, err := s.httpCli.Do(req)
	if err != nil {
		return peerSummary{Reachable: false, Error: err.Error()}
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		return peerSummary{Reachable: false, Error: "对端密码验证失败 (401)"}
	}
	if resp.StatusCode >= 300 {
		return peerSummary{Reachable: false, Error: resp.Status}
	}
	var sum peerSummary
	if err := json.NewDecoder(resp.Body).Decode(&sum); err != nil {
		return peerSummary{Reachable: false, Error: err.Error()}
	}
	sum.Reachable = true
	return sum
}

func detectSplitBrain(localNode string, local []instanceView, peer peerSummary) []splitBrainAlert {
	var alerts []splitBrainAlert
	for _, l := range local {
		if l.Status.State != "MASTER" {
			continue
		}
		for _, p := range peer.Instances {
			if p.VirtualRouterID == l.VirtualRouterID && p.Status.State == "MASTER" {
				alerts = append(alerts, splitBrainAlert{
					VirtualRouterID: l.VirtualRouterID,
					InstanceName:    l.Name,
					VIPs:            l.VIPs,
					Message:         "检测到双主脑裂！「" + localNode + "」与「" + peer.NodeName + "」同时持有 VIP，请检查 NAS 防火墙是否放行了 VRRP 协议（协议号 112）或检查路由 ID/密码是否一致。",
				})
			}
		}
	}
	return alerts
}

func (s *Server) findInstance(id string) (config.Instance, bool) {
	cfg := s.store.Get()
	for _, inst := range cfg.Instances {
		if inst.ID == id {
			return inst, true
		}
	}
	return config.Instance{}, false
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
