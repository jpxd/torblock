package torblock

import (
	"bufio"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// maxListSize caps the downloaded list (the Tor exit list is a few hundred KB).
const maxListSize = 32 << 20

var (
	registryMu sync.Mutex
	registry   = map[string]*addressList{}
)

// addressList is a set of blocked IP addresses, refreshed periodically from a URL.
// It is safe for concurrent use.
type addressList struct {
	url    string
	client *http.Client

	mu  sync.RWMutex
	ips map[netip.Addr]struct{}
}

// sharedAddressList returns the list for url/interval, creating it (initial
// synchronous download + one background update goroutine) on first use only.
func sharedAddressList(url string, interval time.Duration) *addressList {
	key := fmt.Sprintf("%s|%s", url, interval)

	registryMu.Lock()
	defer registryMu.Unlock()

	if l, ok := registry[key]; ok {
		return l
	}

	l := &addressList{
		url:    url,
		client: &http.Client{Timeout: 10 * time.Second},
		ips:    map[netip.Addr]struct{}{},
	}
	if err := l.update(); err != nil {
		logError.Printf("initial update failed, no address blocked until next update: %v", err)
	}
	go l.updateLoop(interval)

	registry[key] = l
	return l
}

func (l *addressList) updateLoop(interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for range ticker.C {
		if err := l.update(); err != nil {
			logError.Printf("update failed, keeping previous list: %v", err)
		}
	}
}

// update downloads the list and replaces the current one. On any error, or if
// the downloaded list contains no address, the current list is kept.
func (l *addressList) update() error {
	res, err := l.client.Get(l.url)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()

	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected status code %d from %s", res.StatusCode, l.url)
	}

	ips, err := parseAddresses(io.LimitReader(res.Body, maxListSize))
	if err != nil {
		return err
	}
	if len(ips) == 0 {
		return fmt.Errorf("no address found in %s", l.url)
	}

	l.mu.Lock()
	l.ips = ips
	l.mu.Unlock()

	logInfo.Printf("updated blocked ip list (%d addresses)", len(ips))
	return nil
}

// Contains reports whether host (an IPv4 or IPv6 address, without port) is blocked.
func (l *addressList) Contains(host string) bool {
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	addr = normalize(addr)

	l.mu.RLock()
	_, found := l.ips[addr]
	l.mu.RUnlock()
	return found
}

// parseAddresses extracts every IPv4/IPv6 address found as a whitespace
// separated token. It supports both https://check.torproject.org/exit-addresses
// ("ExitAddress 1.2.3.4 2026-01-01 00:00:00") and plain lists such as
// https://check.torproject.org/torbulkexitlist (one address per line).
// Lines starting with '#' are ignored.
func parseAddresses(r io.Reader) (map[netip.Addr]struct{}, error) {
	ips := map[netip.Addr]struct{}{}

	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		for _, field := range strings.Fields(line) {
			addr, err := netip.ParseAddr(field)
			if err != nil {
				continue
			}
			ips[normalize(addr)] = struct{}{}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("failed to read address list: %w", err)
	}
	return ips, nil
}

// normalize turns IPv4-mapped IPv6 addresses (::ffff:1.2.3.4) into plain IPv4
// and drops IPv6 zones, so that lookups match whatever form is used.
func normalize(addr netip.Addr) netip.Addr {
	return addr.Unmap().WithZone("")
}
