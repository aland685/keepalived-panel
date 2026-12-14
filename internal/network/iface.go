package network

import (
	"net"
	"os/exec"
	"strings"
)

// InterfaceInfo describes a host network interface and its IPv4 addresses.
type InterfaceInfo struct {
	Name      string   `json:"name"`
	IPv4Addrs []string `json:"ipv4_addrs"`
	IsDefault bool     `json:"is_default"`
	Up        bool     `json:"up"`
}

// DetectInterfaces returns active non-loopback interfaces with IPv4 addresses.
func DetectInterfaces() ([]InterfaceInfo, string, error) {
	defaultIface := detectDefaultInterface()

	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, defaultIface, err
	}

	out := make([]InterfaceInfo, 0, len(ifaces))
	for _, iface := range ifaces {
		if iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		var v4 []string
		for _, a := range addrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if ip == nil {
				continue
			}
			if ip4 := ip.To4(); ip4 != nil {
				v4 = append(v4, ip4.String())
			}
		}
		if len(v4) == 0 {
			continue
		}
		isDef := iface.Name == defaultIface
		if defaultIface == "" && len(out) == 0 {
			defaultIface = iface.Name
			isDef = true
		}
		out = append(out, InterfaceInfo{
			Name:      iface.Name,
			IPv4Addrs: v4,
			IsDefault: isDef,
			Up:        iface.Flags&net.FlagUp != 0,
		})
	}
	return out, defaultIface, nil
}

// BoundIPv4Set returns a map of all IPv4 addresses currently bound on the host.
func BoundIPv4Set() map[string]string {
	res := make(map[string]string)
	ifaces, err := net.Interfaces()
	if err != nil {
		return res
	}
	for _, iface := range ifaces {
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if ip == nil {
				continue
			}
			if ip4 := ip.To4(); ip4 != nil {
				res[ip4.String()] = iface.Name
			}
		}
	}
	return res
}

func detectDefaultInterface() string {
	out, err := exec.Command("ip", "-4", "route", "show", "default").Output()
	if err != nil {
		return ""
	}
	fields := strings.Fields(string(out))
	for i := 0; i < len(fields)-1; i++ {
		if fields[i] == "dev" {
			return fields[i+1]
		}
	}
	return ""
}
