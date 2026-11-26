package config

import (
	"net"
	"net/netip"
	"strconv"
)

// IsLoopbackAddr reports whether addr is host:port with a loopback host (127.0.0.0/8, ::1 or "localhost") and a
// valid port. The metrics listener refuses anything else (SEC-FS-05, SEC-API-13).
func IsLoopbackAddr(addr string) bool {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsLoopback()
}
