package netstack

import (
	"net"
	"strings"
)

// PhysicalUplink describes the host's real physical internet uplink and whether
// a system proxy TUN (such as Clash / Mihomo / sing-box) currently hijacks the default route.
type PhysicalUplink struct {
	V4IfIndex   uint32
	V4IfName    string
	V4IP        net.IP
	V4Gateway   net.IP
	V4ProxyTUN  bool
	V4ProxyName string

	V6IfIndex   uint32
	V6IfName    string
	V6IP        net.IP // Preferred (non-deprecated) global unicast IPv6
	V6ProxyTUN  bool
	V6ProxyName string
}

// HasProxyTUN reports whether either address family's default route is currently owned by a proxy TUN.
func (u PhysicalUplink) HasProxyTUN() bool {
	return u.V4ProxyTUN || u.V6ProxyTUN
}

// ProxyAdapterName returns a human-readable adapter name for the detected proxy TUN, if any.
func (u PhysicalUplink) ProxyAdapterName() string {
	if u.V6ProxyName != "" {
		return u.V6ProxyName
	}
	if u.V4ProxyName != "" {
		return u.V4ProxyName
	}
	if u.HasProxyTUN() {
		return "Proxy TUN"
	}
	return ""
}

// isVirtualAdapterName matches common proxy/VPN/hypervisor virtual adapter names or descriptions.
func isVirtualAdapterName(name string) bool {
	s := strings.ToLower(strings.TrimSpace(name))
	if s == "" {
		return false
	}
	if !strings.ContainsAny(s, " \t") {
		for _, prefix := range []string{
			"utun", "tun", "tap", "wg", "br-", "virbr", "cni", "flannel", "cali", "kube", "awdl", "llw", "bridge", "gif", "stf",
		} {
			if strings.HasPrefix(s, prefix) {
				return true
			}
		}
		// ZeroTier Unix interfaces use zt* names without spaces; avoid matching ZTE USB NICs.
		if strings.HasPrefix(s, "zt") && !strings.HasPrefix(s, "zte") {
			return true
		}
	}
	for _, marker := range []string{
		"meta", "clash", "mihomo", "sing-box", "singbox", "v2ray", "nekoray", "flclash",
		"wintun", "wireguard", "tailscale", "lanparty", "zerotier", "radmin", "hamachi",
		"oraybox", "virtualbox", "vmware", "hyper-v", "vethernet", "tap-windows", "tap-win32",
		"uu tap", "verykuai", "openvpn", "utun", "docker", "veth", "loopback",
	} {
		if strings.Contains(s, marker) {
			return true
		}
	}
	return false
}

func unixPhysicalInterfacePriority(name string) int {
	s := strings.ToLower(name)
	switch {
	case s == "en0":
		return 0
	case strings.HasPrefix(s, "en"), strings.HasPrefix(s, "eth"):
		return 10
	case strings.HasPrefix(s, "wl"):
		return 20
	default:
		return 50
	}
}

func detectUnixPhysicalUplink() PhysicalUplink {
	var uplink PhysicalUplink

	var defV4, defV6 net.IP
	if conn, err := net.Dial("udp4", "1.1.1.1:80"); err == nil {
		if ua, ok := conn.LocalAddr().(*net.UDPAddr); ok && ua.IP != nil {
			defV4 = append(net.IP(nil), ua.IP.To4()...)
			if isProxyTUNIPv4(defV4) {
				uplink.V4ProxyTUN = true
			}
		}
		_ = conn.Close()
	}
	if conn, err := net.Dial("udp6", "[2606:4700:4700::1111]:80"); err == nil {
		if ua, ok := conn.LocalAddr().(*net.UDPAddr); ok && ua.IP != nil {
			defV6 = append(net.IP(nil), ua.IP.To16()...)
			if isProxyTUNIPv6(defV6) {
				uplink.V6ProxyTUN = true
			}
		}
		_ = conn.Close()
	}

	ifaces, err := net.Interfaces()
	if err != nil {
		return uplink
	}

	bestV4Prio := int(^uint(0) >> 1)
	bestV6Prio := int(^uint(0) >> 1)

	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		isVirt := isVirtualAdapterName(iface.Name)
		hasDefV4 := false
		hasDefV6 := false
		var candV4, candV6 net.IP
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok || ipNet.IP == nil {
				continue
			}
			if defV4 != nil && ipNet.IP.Equal(defV4) {
				hasDefV4 = true
			}
			if defV6 != nil && ipNet.IP.Equal(defV6) {
				hasDefV6 = true
			}
			if isProxyTUNIPv4(ipNet.IP) {
				isVirt = true
			}
			if candV4 == nil && isUsablePhysicalIPv4(ipNet.IP) {
				candV4 = append(net.IP(nil), ipNet.IP.To4()...)
			}
			if candV6 == nil && isUsableGlobalIPv6(ipNet.IP) {
				candV6 = append(net.IP(nil), ipNet.IP.To16()...)
			}
		}

		if hasDefV4 && (isVirt || isProxyTUNIPv4(defV4)) {
			uplink.V4ProxyTUN = true
			if uplink.V4ProxyName == "" {
				uplink.V4ProxyName = iface.Name
			}
		}
		if hasDefV6 && (isVirt || isProxyTUNIPv6(defV6)) {
			uplink.V6ProxyTUN = true
			if uplink.V6ProxyName == "" {
				uplink.V6ProxyName = iface.Name
			}
		}

		if isVirt {
			continue
		}

		prio := unixPhysicalInterfacePriority(iface.Name)
		if candV4 != nil {
			v4Prio := prio
			if hasDefV4 {
				v4Prio -= 100
			}
			if v4Prio < bestV4Prio {
				bestV4Prio = v4Prio
				uplink.V4IfIndex = uint32(iface.Index)
				uplink.V4IfName = iface.Name
				uplink.V4IP = candV4
			}
		}
		if candV6 != nil {
			v6Prio := prio
			if hasDefV6 {
				v6Prio -= 100
			}
			if v6Prio < bestV6Prio {
				bestV6Prio = v6Prio
				uplink.V6IfIndex = uint32(iface.Index)
				uplink.V6IfName = iface.Name
				uplink.V6IP = candV6
			}
		}
	}
	return uplink
}

func isProxyTUNIPv4(ip net.IP) bool {
	ip4 := ip.To4()
	if ip4 == nil {
		return false
	}
	return proxyTUNSubnet.Contains(ip4)
}

func isProxyTUNIPv6(ip net.IP) bool {
	if ip == nil || ip.To4() != nil {
		return false
	}
	// Proxy TUNs such as Clash/Mihomo typically assign ULA addresses (e.g. fdfe:dcba:9876::1).
	return ip.IsPrivate() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast()
}

func isUsablePhysicalIPv4(ip net.IP) bool {
	ip4 := ip.To4()
	if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() || ip4.IsUnspecified() || ip4.IsMulticast() {
		return false
	}
	if virtualLANSubnet.Contains(ip4) || proxyTUNSubnet.Contains(ip4) || cgnatSubnet.Contains(ip4) {
		return false
	}
	return ip4.IsPrivate() || IsPublicIPv4(ip4)
}

// IsLoopbackTarget reports whether a host:port or host target resolves to a loopback address.
func IsLoopbackTarget(target string) bool {
	target = strings.TrimSpace(target)
	if target == "" {
		return false
	}
	host := target
	if h, _, err := net.SplitHostPort(target); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	return false
}
