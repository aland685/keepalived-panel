package keepalived

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/aland685/keepalived-panel/internal/config"
	"github.com/aland685/keepalived-panel/internal/network"
	"github.com/aland685/keepalived-panel/internal/notify"
)

const maxLogLines = 500

// InstanceStatus describes the live operational state of an instance.
type InstanceStatus struct {
	ID          string        `json:"id"`
	Name        string        `json:"name"`
	State       string        `json:"state"` // MASTER | BACKUP | FAULT | MAINTENANCE | DISABLED
	Healthy     bool          `json:"healthy"`
	BoundVIPs   []string      `json:"bound_vips"`
	CheckResult []CheckResult `json:"check_results"`
}

// Manager supervises the keepalived process, config generation, and state monitoring.
type Manager struct {
	store      *config.Store
	notifier   *notify.Sender
	confPath   string
	scriptsDir string

	mu         sync.Mutex
	cmd        *exec.Cmd
	running    bool
	lastError  string
	logs       []string
	statuses   map[string]InstanceStatus
	prevStates map[string]string
	stopCh     chan struct{}
}

// NewManager creates a Keepalived supervisor.
func NewManager(store *config.Store, notifier *notify.Sender, workDir string) *Manager {
	return &Manager{
		store:      store,
		notifier:   notifier,
		confPath:   filepath.Join(workDir, "keepalived.conf"),
		scriptsDir: filepath.Join(workDir, "scripts"),
		statuses:   make(map[string]InstanceStatus),
		prevStates: make(map[string]string),
		stopCh:     make(chan struct{}),
	}
}

// Start applies initial config and launches the background monitor loop.
func (m *Manager) Start(ctx context.Context) {
	if err := m.Apply(); err != nil {
		m.appendLog("[panel] initial apply warning: " + err.Error())
	}

	go m.monitorLoop(ctx)
}

// Stop terminates keepalived and the background monitor.
func (m *Manager) Stop() {
	close(m.stopCh)
	m.runNotifyScripts("BACKUP", nil)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopProcessLocked()
}

// runNotifyScripts runs notify_<id>.sh with the given state. If only is non-nil, restricts to those instance IDs.
func (m *Manager) runNotifyScripts(state string, only map[string]bool) {
	entries, err := os.ReadDir(m.scriptsDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasPrefix(name, "notify_") || !strings.HasSuffix(name, ".sh") {
			continue
		}
		id := strings.TrimSuffix(strings.TrimPrefix(name, "notify_"), ".sh")
		if only != nil && !only[id] {
			continue
		}
		out, err := exec.Command("/bin/sh", filepath.Join(m.scriptsDir, name), state).CombinedOutput()
		if err != nil {
			m.appendLog(fmt.Sprintf("[panel] notify script %s %s failed: %v %s", name, state, err, strings.TrimSpace(string(out))))
		}
	}
}

// Apply renders config and then re-syncs UDP SNAT rules for instances whose VIP is currently bound locally.
func (m *Manager) Apply() error {
	// Clear any previously installed SNAT rules before scripts are regenerated.
	m.runNotifyScripts("BACKUP", nil)
	err := m.applyInner()

	bound := network.BoundIPv4Set()
	master := make(map[string]bool)
	for _, inst := range m.store.Get().Instances {
		if !inst.Enabled || inst.Maintenance || len(inst.UDPSNATPorts) == 0 || len(inst.VIPs) == 0 {
			continue
		}
		if _, ok := bound[stripCIDR(inst.VIPs[0])]; ok {
			master[sanitizeID(inst.ID)] = true
		}
	}
	if len(master) > 0 {
		m.runNotifyScripts("MASTER", master)
	}
	return err
}

// applyInner renders keepalived.conf, validates it with `keepalived -t`, and starts/reloads the daemon.
func (m *Manager) applyInner() error {
	cfg := m.store.Get()
	enabledCount := 0
	for _, inst := range cfg.Instances {
		if inst.Enabled {
			enabledCount++
		}
	}

	if err := os.MkdirAll(m.scriptsDir, 0o755); err != nil {
		return err
	}

	bundle := Render(cfg.NodeName, cfg.Instances, m.scriptsDir)

	// Clean old scripts and write current ones.
	if entries, err := os.ReadDir(m.scriptsDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() && (strings.HasPrefix(e.Name(), "check_") || strings.HasPrefix(e.Name(), "notify_")) {
				_ = os.Remove(filepath.Join(m.scriptsDir, e.Name()))
			}
		}
	}
	for name, content := range bundle.Scripts {
		p := filepath.Join(m.scriptsDir, name)
		if err := os.WriteFile(p, []byte(content), 0o700); err != nil {
			return fmt.Errorf("write script %s: %w", name, err)
		}
	}

	if err := os.WriteFile(m.confPath, []byte(bundle.ConfigText), 0o600); err != nil {
		return fmt.Errorf("write keepalived.conf: %w", err)
	}
	_ = os.Chmod(m.confPath, 0o600)

	m.mu.Lock()
	defer m.mu.Unlock()

	if enabledCount == 0 {
		m.stopProcessLocked()
		m.lastError = ""
		m.appendLogLocked("[panel] no enabled instances; keepalived standing by")
		return nil
	}

	if _, err := exec.LookPath("keepalived"); err != nil {
		m.lastError = "keepalived binary not found in PATH"
		m.appendLogLocked("[panel] " + m.lastError)
		return nil
	}

	testOut, err := exec.Command("keepalived", "-t", "-f", m.confPath).CombinedOutput()
	if err != nil {
		m.lastError = fmt.Sprintf("config validation failed: %s", strings.TrimSpace(string(testOut)))
		m.appendLogLocked("[panel] " + m.lastError)
		return fmt.Errorf("%s", m.lastError)
	}

	if m.running && m.cmd != nil && m.cmd.Process != nil {
		if err := m.cmd.Process.Signal(syscall.SIGHUP); err == nil {
			m.lastError = ""
			m.appendLogLocked("[panel] reloaded keepalived configuration (SIGHUP)")
			return nil
		}
		m.stopProcessLocked()
	}

	if err := m.startProcessLocked(); err != nil {
		m.lastError = err.Error()
		return err
	}
	m.lastError = ""
	return nil
}

// GetRuntimeInfo returns keepalived daemon status, last error, and per-instance live status.
func (m *Manager) GetRuntimeInfo() (running bool, lastError string, statuses map[string]InstanceStatus) {
	m.mu.Lock()
	defer m.mu.Unlock()
	copied := make(map[string]InstanceStatus, len(m.statuses))
	for k, v := range m.statuses {
		copied[k] = v
	}
	return m.running, m.lastError, copied
}

// GetLogs returns up to the last 500 log lines.
func (m *Manager) GetLogs() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, len(m.logs))
	copy(out, m.logs)
	return out
}

// RenderedConfig returns the current rendered keepalived.conf text.
func (m *Manager) RenderedConfig() string {
	data, err := os.ReadFile(m.confPath)
	if err != nil {
		return ""
	}
	return string(data)
}

func (m *Manager) startProcessLocked() error {
	cmd := exec.Command("keepalived", "--dont-fork", "--log-console", "-f", m.confPath)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start keepalived: %w", err)
	}

	m.cmd = cmd
	m.running = true
	m.appendLogLocked(fmt.Sprintf("[panel] keepalived started (pid=%d)", cmd.Process.Pid))

	go m.pipeLogs(stdout)
	go m.pipeLogs(stderr)
	go func(c *exec.Cmd) {
		err := c.Wait()
		m.mu.Lock()
		if m.cmd == c {
			m.running = false
			m.cmd = nil
			if err != nil {
				m.appendLogLocked("[panel] keepalived exited: " + err.Error())
			} else {
				m.appendLogLocked("[panel] keepalived stopped")
			}
		}
		m.mu.Unlock()
	}(cmd)

	return nil
}

func (m *Manager) stopProcessLocked() {
	if m.cmd != nil && m.cmd.Process != nil {
		_ = m.cmd.Process.Signal(syscall.SIGTERM)
		done := make(chan struct{})
		cmd := m.cmd
		go func() {
			_, _ = cmd.Process.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			_ = cmd.Process.Kill()
		}
	}
	m.cmd = nil
	m.running = false
}

func (m *Manager) pipeLogs(r io.Reader) {
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		m.appendLog(scanner.Text())
	}
}

func (m *Manager) appendLog(line string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.appendLogLocked(line)
}

func (m *Manager) appendLogLocked(line string) {
	ts := time.Now().Format("15:04:05")
	m.logs = append(m.logs, ts+" "+line)
	if len(m.logs) > maxLogLines {
		m.logs = m.logs[len(m.logs)-maxLogLines:]
	}
}

func (m *Manager) monitorLoop(ctx context.Context) {
	m.refreshStatuses(ctx, false)
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-m.stopCh:
			return
		case <-ticker.C:
			m.refreshStatuses(ctx, true)
		}
	}
}

func (m *Manager) refreshStatuses(ctx context.Context, notifyChanges bool) {
	cfg := m.store.Get()
	bound := network.BoundIPv4Set()

	nextStatuses := make(map[string]InstanceStatus, len(cfg.Instances))
	type transition struct {
		inst  config.Instance
		prev  string
		curr  string
		vips  []string
		check []CheckResult
	}
	var transitions []transition

	for _, inst := range cfg.Instances {
		healthy, checkRes := RunChecks(ctx, inst.Checks)
		var boundVIPs []string
		for _, v := range inst.VIPs {
			ip := stripCIDR(v)
			if _, ok := bound[ip]; ok {
				boundVIPs = append(boundVIPs, ip)
			}
		}

		state := "BACKUP"
		if !inst.Enabled {
			state = "DISABLED"
		} else if inst.Maintenance {
			state = "MAINTENANCE"
		} else if !healthy {
			state = "FAULT"
		} else if len(boundVIPs) > 0 {
			state = "MASTER"
		}

		nextStatuses[inst.ID] = InstanceStatus{
			ID:          inst.ID,
			Name:        inst.Name,
			State:       state,
			Healthy:     healthy,
			BoundVIPs:   boundVIPs,
			CheckResult: checkRes,
		}

		m.mu.Lock()
		prev := m.prevStates[inst.ID]
		m.prevStates[inst.ID] = state
		m.mu.Unlock()

		if notifyChanges && prev != "" && prev != state && inst.Enabled {
			transitions = append(transitions, transition{
				inst:  inst,
				prev:  prev,
				curr:  state,
				vips:  inst.VIPs,
				check: checkRes,
			})
		}
	}

	m.mu.Lock()
	m.statuses = nextStatuses
	m.mu.Unlock()

	for _, t := range transitions {
		if !shouldNotify(cfg.Notification, t.curr) {
			continue
		}
		detail := fmt.Sprintf("状态从 %s 切换为 %s，VIP: %s", t.prev, t.curr, strings.Join(t.vips, ", "))
		if t.curr == "FAULT" {
			for _, cr := range t.check {
				if !cr.Healthy {
					detail += fmt.Sprintf("（异常项 %s: %s）", cr.Target, cr.Error)
					break
				}
			}
		}
		go func(tr transition, d string) {
			if err := m.notifier.Send(context.Background(), cfg.Notification, cfg.NodeName, tr.inst.Name, tr.curr, d); err != nil {
				m.appendLog("[notify] failed: " + err.Error())
			} else {
				m.appendLog(fmt.Sprintf("[notify] sent %s alert for %s", tr.curr, tr.inst.Name))
			}
		}(t, detail)
	}
}

func shouldNotify(cfg config.NotifyConfig, state string) bool {
	switch state {
	case "MASTER":
		return cfg.NotifyOnMaster
	case "BACKUP":
		return cfg.NotifyOnBackup
	case "FAULT", "MAINTENANCE":
		return cfg.NotifyOnFault
	default:
		return false
	}
}

func stripCIDR(v string) string {
	ip, _, err := net.ParseCIDR(v)
	if err == nil && ip != nil {
		return ip.String()
	}
	return strings.Split(v, "/")[0]
}
