// Package torblock contains a Traefik plugin for blocking requests from the Tor network.
package torblock

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"time"
)

// minUpdateInterval protects the Tor Project servers from aggressive polling.
const minUpdateInterval = 60

// Config for the plugin configuration.
type Config struct {
	Enabled               bool   `json:"enabled,omitempty"`
	AddressListURL        string `json:"addressListURL,omitempty"`
	UpdateIntervalSeconds int    `json:"updateIntervalSeconds,omitempty"`
}

// CreateConfig creates the default plugin configuration.
func CreateConfig() *Config {
	return &Config{
		Enabled:               true,
		AddressListURL:        "https://check.torproject.org/exit-addresses",
		UpdateIntervalSeconds: 3600,
	}
}

// TorBlock plugin struct.
type TorBlock struct {
	next    http.Handler
	name    string
	enabled bool
	list    *addressList
}

// New creates a new TorBlock middleware.
//
// Traefik calls New again every time the dynamic configuration changes, so the
// address list (and its update goroutine) is shared between all instances
// using the same URL and interval instead of being created per instance.
func New(_ context.Context, next http.Handler, config *Config, name string) (http.Handler, error) {
	u, err := url.ParseRequestURI(config.AddressListURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, fmt.Errorf("torblock: invalid addressListURL %q", config.AddressListURL)
	}
	if config.UpdateIntervalSeconds < minUpdateInterval {
		return nil, fmt.Errorf("torblock: updateIntervalSeconds cannot be lower than %d", minUpdateInterval)
	}

	t := &TorBlock{
		next:    next,
		name:    name,
		enabled: config.Enabled,
	}
	if t.enabled {
		t.list = sharedAddressList(config.AddressListURL, time.Duration(config.UpdateIntervalSeconds)*time.Second)
	}
	return t, nil
}

// ServeHTTP handles all requests flowing through the plugin.
func (t *TorBlock) ServeHTTP(rw http.ResponseWriter, req *http.Request) {
	if !t.enabled {
		t.next.ServeHTTP(rw, req)
		return
	}

	// Only the TCP peer is trusted: headers such as X-Forwarded-For can be forged.
	host, _, err := net.SplitHostPort(req.RemoteAddr)
	if err != nil {
		logError.Printf("[%s] failed to extract ip from remote address %q: %v", t.name, req.RemoteAddr, err)
		t.next.ServeHTTP(rw, req)
		return
	}

	if t.list.Contains(host) {
		logInfo.Printf("[%s] request denied (%s)", t.name, host)
		rw.WriteHeader(http.StatusForbidden)
		return
	}

	t.next.ServeHTTP(rw, req)
}
