package torblock

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

const (
	// maxListSize caps the downloaded list (the Tor exit lists are well below 1 MiB).
	maxListSize = 16 << 20
	// retryInterval is used instead of the update interval until the first download succeeds.
	retryInterval = time.Minute
)

// Traefik calls New for every router using the middleware and again on every
// dynamic configuration reload. Lists are therefore shared between instances:
// one list and one update goroutine per URL and interval.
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

	loaded     chan struct{} // closed after the first successful update
	loadedOnce sync.Once
}

// sharedAddressList returns the list for url and interval, creating it and
// starting its update goroutine on first use. It never blocks on the network.
func sharedAddressList(url string, interval time.Duration) *addressList {
	key := url + "|" + interval.String()

	registryMu.Lock()
	defer registryMu.Unlock()

	if l, ok := registry[key]; ok {
		return l
	}
	l := newAddressList(url)
	registry[key] = l
	go l.run(interval, retryInterval)
	return l
}

func newAddressList(url string) *addressList {
	return &addressList{
		url: url,
		client: &http.Client{
			Timeout:       10 * time.Second,
			CheckRedirect: refuseDowngrade,
		},
		ips:    map[netip.Addr]struct{}{},
		loaded: make(chan struct{}),
	}
}

// refuseDowngrade stops redirects from https to plain http.
func refuseDowngrade(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if via[0].URL.Scheme == "https" && req.URL.Scheme != "https" {
		return fmt.Errorf("refusing redirect from https to %s", req.URL.Scheme)
	}
	return nil
}

// run updates the list forever: every interval, or every retry until the
// first download succeeded.
func (l *addressList) run(interval, retry time.Duration) {
	for {
		wait := interval
		if err := l.update(); err != nil {
			if !l.isLoaded() && retry < interval {
				wait = retry
			}
			logError.Printf("update of %s failed, keeping previous list (next try in %s): %v", l.url, wait, err)
		}
		time.Sleep(wait)
	}
}

func (l *addressList) isLoaded() bool {
	select {
	case <-l.loaded:
		return true
	default:
		return false
	}
}

// update downloads the list and replaces the current one. On any error,
// including an empty or oversized list, the current list is kept.
func (l *addressList) update() error {
	res, err := l.client.Get(l.url)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()

	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected status code %d", res.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(res.Body, maxListSize+1))
	if err != nil {
		return fmt.Errorf("failed to read body: %w", err)
	}
	if len(body) > maxListSize {
		return fmt.Errorf("list is larger than %d bytes", maxListSize)
	}

	ips, err := parseAddresses(bytes.NewReader(body))
	if err != nil {
		return err
	}
	if len(ips) == 0 {
		return errors.New("list contains no address")
	}

	l.mu.Lock()
	l.ips = ips
	l.mu.Unlock()
	l.loadedOnce.Do(func() { close(l.loaded) })

	logInfo.Printf("updated list from %s (%d addresses)", l.url, len(ips))
	return nil
}

// Contains reports whether addr is in the list.
func (l *addressList) Contains(addr netip.Addr) bool {
	l.mu.RLock()
	_, found := l.ips[addr]
	l.mu.RUnlock()
	return found
}

// parseAddresses extracts every IP address found as a whitespace separated
// token. This supports both https://check.torproject.org/exit-addresses
// ("ExitAddress 1.2.3.4 2026-01-01 00:00:00") and plain lists such as
// https://check.torproject.org/torbulkexitlist (one address per line).
// Lines starting with '#' are ignored.
func parseAddresses(r io.Reader) (map[netip.Addr]struct{}, error) {
	ips := map[netip.Addr]struct{}{}

	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), maxListSize)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		for _, field := range strings.Fields(line) {
			if addr, err := netip.ParseAddr(field); err == nil {
				ips[normalize(addr)] = struct{}{}
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("failed to parse list: %w", err)
	}
	return ips, nil
}

// normalize turns IPv4-mapped IPv6 addresses (::ffff:1.2.3.4) into plain IPv4
// and drops IPv6 zones, so that lookups match whatever form is used.
func normalize(addr netip.Addr) netip.Addr {
	return addr.Unmap().WithZone("")
}
