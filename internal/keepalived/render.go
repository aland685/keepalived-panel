package keepalived

import (
	"fmt"
	"net"
	"path/filepath"
	"strings"

	"github.com/aland685/keepalived-panel/internal/config"
)

// RenderBundle holds the generated keepalived.conf and per-instance check scripts.
type RenderBundle struct {
	ConfigText string
	Scripts    map[string]string // filename -> shell script content
}

// Render generates keepalived.conf and health-check scripts for all enabled instances.
func Render(nodeName string, instances []config.Instance, scriptsDir string) RenderBundle {
	var b strings.Builder
	scripts := make(map[string]string)

	routerID := sanitizeRouterID(nodeName)
	b.WriteString("global_defs {\n")
	b.WriteString(fmt.Sprintf("    router_id %s\n", routerID))
	b.WriteString("    enable_script_security\n")
	b.WriteString("    script_user root\n")
	b.WriteString("}\n\n")

	for _, inst := range instances {
		if !inst.Enabled {
			continue
		}

		scriptName := fmt.Sprintf("check_%s.sh", sanitizeID(inst.ID))
		scriptPath := filepath.ToSlash(filepath.Join(scriptsDir, scriptName))
		scripts[scriptName] = renderCheckScript(inst)

		interval := 3
		for _, chk := range inst.Checks {
			if chk.Interval > 0 && chk.Interval < interval {
				interval = chk.Interval
			}
		}

		vrrpScriptName := "chk_" + sanitizeID(inst.ID)
		b.WriteString(fmt.Sprintf("vrrp_script %s {\n", vrrpScriptName))
		b.WriteString(fmt.Sprintf("    script \"%s\"\n", scriptPath))
		b.WriteString(fmt.Sprintf("    interval %d\n", interval))
		b.WriteString("    fall 2\n")
		b.WriteString("    rise 2\n")
		b.WriteString("}\n\n")

		// When nopreempt is enabled, Keepalived requires initial state to be BACKUP.
		state := "BACKUP"
		if !inst.NoPreempt && inst.Role == "primary" {
			state = "MASTER"
		}

		b.WriteString(fmt.Sprintf("vrrp_instance VI_%s {\n", sanitizeID(inst.ID)))
		b.WriteString(fmt.Sprintf("    state %s\n", state))
		b.WriteString(fmt.Sprintf("    interface %s\n", inst.Interface))
		b.WriteString(fmt.Sprintf("    virtual_router_id %d\n", inst.VirtualRouterID))
		b.WriteString(fmt.Sprintf("    priority %d\n", inst.Priority))
		b.WriteString(fmt.Sprintf("    advert_int %d\n", maxInt(inst.AdvertInt, 1)))
		if inst.NoPreempt {
			b.WriteString("    nopreempt\n")
		}
		b.WriteString("\n")
		b.WriteString(fmt.Sprintf("    unicast_src_ip %s\n", inst.LocalIP))
		b.WriteString("    unicast_peer {\n")
		for _, p := range inst.PeerIPs {
			b.WriteString(fmt.Sprintf("        %s\n", p))
		}
		b.WriteString("    }\n\n")
		b.WriteString("    authentication {\n")
		b.WriteString("        auth_type PASS\n")
		b.WriteString(fmt.Sprintf("        auth_pass %s\n", inst.AuthPass))
		b.WriteString("    }\n\n")
		b.WriteString("    virtual_ipaddress {\n")
		for _, vip := range inst.VIPs {
			b.WriteString(fmt.Sprintf("        %s\n", vip))
		}
		b.WriteString("    }\n\n")
		b.WriteString("    track_script {\n")
		b.WriteString(fmt.Sprintf("        %s\n", vrrpScriptName))
		b.WriteString("    }\n")

		if len(inst.UDPSNATPorts) > 0 && len(inst.VIPs) > 0 {
			notifyName := fmt.Sprintf("notify_%s.sh", sanitizeID(inst.ID))
			notifyPath := filepath.ToSlash(filepath.Join(scriptsDir, notifyName))
			scripts[notifyName] = renderNotifyScript(inst)
			b.WriteString(fmt.Sprintf("    notify_master \"%s MASTER\"\n", notifyPath))
			b.WriteString(fmt.Sprintf("    notify_backup \"%s BACKUP\"\n", notifyPath))
			b.WriteString(fmt.Sprintf("    notify_fault  \"%s FAULT\"\n", notifyPath))
		}
		b.WriteString("}\n\n")
	}

	return RenderBundle{
		ConfigText: b.String(),
		Scripts:    scripts,
	}
}

func renderCheckScript(inst config.Instance) string {
	var b strings.Builder
	b.WriteString("#!/bin/sh\n")
	b.WriteString(fmt.Sprintf("# Health check for %s (%s)\n", inst.Name, inst.ID))
	if inst.Maintenance {
		b.WriteString("# Maintenance mode active: yield VIP to peer\n")
		b.WriteString("exit 1\n")
		return b.String()
	}

	if len(inst.Checks) == 0 {
		b.WriteString("exit 0\n")
		return b.String()
	}

	for _, chk := range inst.Checks {
		switch chk.Type {
		case "tcp":
			host, port := ParseTCPTarget(chk.Target)
			b.WriteString(fmt.Sprintf("nc -z -w 2 %s %s >/dev/null 2>&1 || exit 1\n", shellQuote(host), shellQuote(port)))
		case "http":
			b.WriteString(fmt.Sprintf("curl -fsS -m 3 -o /dev/null %s >/dev/null 2>&1 || exit 1\n", shellQuote(chk.Target)))
		}
	}
	b.WriteString("exit 0\n")
	return b.String()
}

func renderNotifyScript(inst config.Instance) string {
	vipIP := strings.Split(inst.VIPs[0], "/")[0]
	var b strings.Builder
	b.WriteString("#!/bin/sh\n")
	b.WriteString(fmt.Sprintf("# Auto UDP VIP DNAT hook for %s (%s)\n", inst.Name, inst.ID))
	b.WriteString("STATE=\"$1\"\n")
	b.WriteString(fmt.Sprintf("VIP=%s\n", shellQuote(vipIP)))
	b.WriteString(fmt.Sprintf("LOCAL_IP=%s\n", shellQuote(inst.LocalIP)))
	b.WriteString(`
# Pick the active iptables backend matching the host kernel (legacy vs nft)
IPT=""
for bin in iptables-nft iptables-legacy iptables; do
    if command -v "$bin" >/dev/null 2>&1 && "$bin" -t nat -S PREROUTING >/dev/null 2>&1; then
        if "$bin" -t nat -S POSTROUTING 2>/dev/null | grep -q "DOCKER"; then
            IPT="$bin"
            break
        fi
        [ -z "$IPT" ] && IPT="$bin"
    fi
done
[ -z "$IPT" ] && exit 0

apply_port() {
    PORT="$1"
    while "$IPT" -t nat -D POSTROUTING -p udp --sport "$PORT" -j SNAT --to-source "$VIP" 2>/dev/null; do :; done
    if [ "$STATE" = "MASTER" ]; then
        "$IPT" -t nat -C PREROUTING -d "$VIP" -p udp --dport "$PORT" -j DNAT --to-destination "$LOCAL_IP" 2>/dev/null || \
            "$IPT" -t nat -I PREROUTING 1 -d "$VIP" -p udp --dport "$PORT" -j DNAT --to-destination "$LOCAL_IP" 2>/dev/null || true
    else
        while "$IPT" -t nat -D PREROUTING -d "$VIP" -p udp --dport "$PORT" -j DNAT --to-destination "$LOCAL_IP" 2>/dev/null; do :; done
    fi
    if command -v conntrack >/dev/null 2>&1; then
        conntrack -D -p udp --sport "$PORT" >/dev/null 2>&1 || true
        conntrack -D -p udp --dport "$PORT" >/dev/null 2>&1 || true
    fi
}
`)
	for _, p := range inst.UDPSNATPorts {
		b.WriteString(fmt.Sprintf("apply_port %d\n", p))
	}
	b.WriteString("exit 0\n")
	return b.String()
}

// ParseTCPTarget splits "21116" or "127.0.0.1:21116" into host and port.
func ParseTCPTarget(target string) (string, string) {
	t := strings.TrimSpace(target)
	if !strings.Contains(t, ":") {
		return "127.0.0.1", t
	}
	host, port, err := net.SplitHostPort(t)
	if err != nil {
		return "127.0.0.1", t
	}
	if host == "" {
		host = "127.0.0.1"
	}
	return host, port
}

func sanitizeRouterID(name string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(name) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "KEEPALIVED_NODE"
	}
	return b.String()
}

func sanitizeID(id string) string {
	var b strings.Builder
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "default"
	}
	return b.String()
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
