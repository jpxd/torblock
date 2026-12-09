// Package torblock contains a Traefik plugin for blocking requests from the Tor network.
package torblock

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"time"
)

// Config for the plugin configuration.
//
// Traefik matches configuration keys to the field names case-insensitively,
// so the field names must not change (both "enabled" and "Enabled" work).
type Config struct {
	Enabled               bool   `json:"enabled"`
	AddressListURL        string `json:"addressListURL"`
	UpdateIntervalSeconds int    `json:"updateIntervalSeconds"`
}

// CreateConfig creates the default plugin configuration.
func CreateConfig() *Config {
	return &Config{
		Enabled:               true,
		AddressListURL:        "https://check.torproject.org/torbulkexitlist",
		UpdateIntervalSeconds: 3600,
	}
}

// TorBlock is the middleware handler.
type TorBlock struct {
	next    http.Handler
	name    string
	enabled bool
	list    *addressList
}

// New creates a new TorBlock middleware.
func New(_ context.Context, next http.Handler, config *Config, name string) (http.Handler, error) {
	u, err := url.ParseRequestURI(config.AddressListURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, fmt.Errorf("torblock: invalid addressListURL %q", config.AddressListURL)
	}
	interval := time.Duration(config.UpdateIntervalSeconds) * time.Second
	if interval < time.Minute {
		return nil, fmt.Errorf("torblock: updateIntervalSeconds must be at least 60")
	}

	t := &TorBlock{
		next:    next,
		name:    name,
		enabled: config.Enabled,
	}
	if t.enabled {
		t.list = sharedAddressList(config.AddressListURL, interval)
	}
	return t, nil
}

// ServeHTTP handles all requests flowing through the plugin.
func (t *TorBlock) ServeHTTP(rw http.ResponseWriter, req *http.Request) {
	if !t.enabled {
		t.next.ServeHTTP(rw, req)
		return
	}

	// Only the TCP peer is checked: headers such as X-Forwarded-For can be forged.
	ip, ok := remoteIP(req)
	if !ok || !t.list.Contains(ip) {
		t.next.ServeHTTP(rw, req)
		return
	}

	logInfo.Printf("[%s] request denied (%s)", t.name, ip)
	http.Error(rw, http.StatusText(http.StatusForbidden), http.StatusForbidden)
}

func remoteIP(req *http.Request) (netip.Addr, bool) {
	host, _, err := net.SplitHostPort(req.RemoteAddr)
	if err != nil {
		return netip.Addr{}, false
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}
	return normalize(addr), true
}
