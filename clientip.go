package torblock

import (
	"fmt"
	"net/http"
	"net/netip"
	"strings"
)

// clientIP returns the address of the client that sent req.
//
// Without trusted proxies this is the TCP peer (RemoteAddr). If the peer is a
// trusted proxy, X-Forwarded-For is walked from right to left, skipping trusted
// proxies, and the first untrusted address is the client. Headers are never
// used when the peer itself is not trusted, so they cannot be spoofed.
func clientIP(req *http.Request, trusted []netip.Prefix) (netip.Addr, bool) {
	addr, ok := parseIP(req.RemoteAddr)
	if !ok {
		return netip.Addr{}, false
	}
	if !isTrusted(addr, trusted) {
		return addr, true
	}

	// Several X-Forwarded-For lines are one list, in order.
	var hops []string
	for _, line := range req.Header.Values("X-Forwarded-For") {
		hops = append(hops, strings.Split(line, ",")...)
	}
	for i := len(hops) - 1; i >= 0; i-- {
		hop, ok := parseIP(hops[i])
		if !ok {
			break // keep the last trusted address
		}
		addr = hop
		if !isTrusted(hop, trusted) {
			break
		}
	}
	return addr, true
}

// parseIP parses an IP address, optionally with a port ("1.2.3.4:80", "[::1]:80").
func parseIP(s string) (netip.Addr, bool) {
	s = strings.TrimSpace(s)
	if addr, err := netip.ParseAddr(s); err == nil {
		return normalize(addr), true
	}
	if addrPort, err := netip.ParseAddrPort(s); err == nil {
		return normalize(addrPort.Addr()), true
	}
	return netip.Addr{}, false
}

func isTrusted(addr netip.Addr, trusted []netip.Prefix) bool {
	for _, p := range trusted {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// parsePrefixes parses a list of IP addresses and CIDR ranges.
func parsePrefixes(entries []string) ([]netip.Prefix, error) {
	var prefixes []netip.Prefix
	for _, entry := range entries {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if strings.Contains(entry, "/") {
			p, err := netip.ParsePrefix(entry)
			if err != nil {
				return nil, err
			}
			if p.Addr().Is4In6() && p.Bits() >= 96 {
				p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
			}
			prefixes = append(prefixes, p.Masked())
			continue
		}
		addr, ok := parseIP(entry)
		if !ok {
			return nil, fmt.Errorf("invalid address %q", entry)
		}
		prefixes = append(prefixes, netip.PrefixFrom(addr, addr.BitLen()))
	}
	return prefixes, nil
}
