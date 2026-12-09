// Package torblock contains a Traefik plugin for blocking requests from the Tor network.
package torblock

import (
	"context"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

const (
	modeBlock = "block"
	modeTag   = "tag"

	// tagHeader is set on requests from Tor exit nodes in tag mode.
	tagHeader = "X-Tor-Exit"
)

// Config for the plugin configuration.
//
// Traefik matches configuration keys to the field names case-insensitively,
// so the field names must not change (both "enabled" and "Enabled" work).
type Config struct {
	Enabled               bool     `json:"enabled"`
	AddressListURL        string   `json:"addressListURL"`
	UpdateIntervalSeconds int      `json:"updateIntervalSeconds"`
	TrustedProxies        []string `json:"trustedProxies"`
	Mode                  string   `json:"mode"`
}

// CreateConfig creates the default plugin configuration.
func CreateConfig() *Config {
	return &Config{
		Enabled:               true,
		AddressListURL:        "https://check.torproject.org/torbulkexitlist",
		UpdateIntervalSeconds: 3600,
		Mode:                  modeBlock,
	}
}

// TorBlock is the middleware handler.
type TorBlock struct {
	next    http.Handler
	name    string
	enabled bool
	tag     bool
	trusted []netip.Prefix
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

	mode := strings.ToLower(strings.TrimSpace(config.Mode))
	if mode == "" {
		mode = modeBlock
	}
	if mode != modeBlock && mode != modeTag {
		return nil, fmt.Errorf("torblock: invalid mode %q (use %q or %q)", config.Mode, modeBlock, modeTag)
	}

	trusted, err := parsePrefixes(config.TrustedProxies)
	if err != nil {
		return nil, fmt.Errorf("torblock: invalid trustedProxies: %w", err)
	}

	t := &TorBlock{
		next:    next,
		name:    name,
		enabled: config.Enabled,
		tag:     mode == modeTag,
		trusted: trusted,
	}
	if t.enabled {
		t.list = sharedAddressList(config.AddressListURL, interval)
	}
	return t, nil
}

// ServeHTTP handles all requests flowing through the plugin.
func (t *TorBlock) ServeHTTP(rw http.ResponseWriter, req *http.Request) {
	if t.tag {
		// Never pass on a tag header sent by the client (also the variant
		// with underscores, which some backends treat as the same header).
		req.Header.Del(tagHeader)
		req.Header.Del(strings.ReplaceAll(tagHeader, "-", "_"))
	}

	if !t.enabled {
		t.next.ServeHTTP(rw, req)
		return
	}

	ip, ok := clientIP(req, t.trusted)
	if !ok || !t.list.Contains(ip) {
		t.next.ServeHTTP(rw, req)
		return
	}

	if t.tag {
		req.Header.Set(tagHeader, "true")
		t.next.ServeHTTP(rw, req)
		return
	}

	logInfo.Printf("[%s] request denied (%s)", t.name, ip)
	http.Error(rw, http.StatusText(http.StatusForbidden), http.StatusForbidden)
}
