package torblock

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const testList = `# comment
ExitNode 0011BD2485AD45D984EC4159C88FC066E5E3300E
Published 2026-12-09 05:07:21
ExitAddress 192.0.2.1 2026-12-09 05:52:25
198.51.100.7
2001:db8::7
`

// listServer serves body with status code; both can be changed while running.
type listServer struct {
	*httptest.Server
	mu     sync.Mutex
	body   string
	status int
	hits   int64
}

func newListServer(t *testing.T, body string) *listServer {
	t.Helper()
	s := &listServer{body: body, status: http.StatusOK}
	s.Server = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		atomic.AddInt64(&s.hits, 1)
		s.mu.Lock()
		status, body := s.status, s.body
		s.mu.Unlock()
		rw.WriteHeader(status)
		_, _ = rw.Write([]byte(body))
	}))
	t.Cleanup(s.Close)
	// Lists are registered globally by URL: make the URL unique per test,
	// in case a port is reused.
	s.URL += "/" + t.Name()
	return s
}

func (s *listServer) set(status int, body string) {
	s.mu.Lock()
	s.status, s.body = status, body
	s.mu.Unlock()
}

var okHandler = http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
	rw.WriteHeader(http.StatusNoContent)
})

// newHandler creates the middleware for cfg and waits for its list to load.
func newHandler(t *testing.T, cfg *Config, next http.Handler) *TorBlock {
	t.Helper()
	h, err := New(context.Background(), next, cfg, "test")
	if err != nil {
		t.Fatal(err)
	}
	tb := h.(*TorBlock)
	if tb.list != nil {
		waitLoaded(t, tb.list)
	}
	return tb
}

func waitLoaded(t *testing.T, l *addressList) {
	t.Helper()
	select {
	case <-l.loaded:
	case <-time.After(5 * time.Second):
		t.Fatal("list was not loaded")
	}
}

func configFor(url string) *Config {
	cfg := CreateConfig()
	cfg.AddressListURL = url
	return cfg
}

func serve(h http.Handler, remoteAddr string, header http.Header) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "http://localhost/", nil)
	req.RemoteAddr = remoteAddr
	for k, v := range header {
		req.Header[k] = v
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestConfigValidation(t *testing.T) {
	tests := []struct {
		name   string
		modify func(*Config)
		ok     bool
	}{
		{"default", func(*Config) {}, true},
		{"unreachable url only warns", func(c *Config) { c.AddressListURL = "http://127.0.0.1:1/list" }, true},
		{"bad url", func(c *Config) { c.AddressListURL = "bad" }, false},
		{"non http url", func(c *Config) { c.AddressListURL = "file:///etc/hosts" }, false},
		{"interval too low", func(c *Config) { c.UpdateIntervalSeconds = 59 }, false},
		{"tag mode", func(c *Config) { c.Mode = "Tag" }, true},
		{"empty mode", func(c *Config) { c.Mode = "" }, true},
		{"bad mode", func(c *Config) { c.Mode = "redirect" }, false},
		{"trusted proxies", func(c *Config) { c.TrustedProxies = []string{"10.0.0.1", " 172.16.0.0/12", "2001:db8::/32", ""} }, true},
		{"bad trusted proxy", func(c *Config) { c.TrustedProxies = []string{"10.0.0.300"} }, false},
		{"bad trusted cidr", func(c *Config) { c.TrustedProxies = []string{"10.0.0.0/33"} }, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := CreateConfig()
			cfg.Enabled = false // validation only, no download
			tt.modify(cfg)
			_, err := New(context.Background(), okHandler, cfg, "test")
			if (err == nil) != tt.ok {
				t.Errorf("err = %v, want ok = %v", err, tt.ok)
			}
		})
	}
}

func TestBlock(t *testing.T) {
	srv := newListServer(t, testList)
	h := newHandler(t, configFor(srv.URL), okHandler)

	tests := []struct {
		remoteAddr string
		want       int
	}{
		{"192.0.2.1:1234", http.StatusForbidden},
		{"198.51.100.7:1234", http.StatusForbidden},
		{"[2001:db8::7]:1234", http.StatusForbidden},
		{"[::ffff:192.0.2.1]:1234", http.StatusForbidden},
		{"[2001:db8::7%eth0]:1234", http.StatusForbidden},
		{"192.0.2.2:1234", http.StatusNoContent},
		{"[2001:db8::8]:1234", http.StatusNoContent},
		{"garbage", http.StatusNoContent},
	}
	for _, tt := range tests {
		if got := serve(h, tt.remoteAddr, nil).Code; got != tt.want {
			t.Errorf("%s: status %d, want %d", tt.remoteAddr, got, tt.want)
		}
	}

	// Without trusted proxies, forwarding headers are ignored.
	spoofed := http.Header{"X-Forwarded-For": {"192.0.2.1"}, "X-Real-Ip": {"192.0.2.1"}}
	if got := serve(h, "192.0.2.2:1234", spoofed).Code; got != http.StatusNoContent {
		t.Errorf("spoofed header: status %d, want %d", got, http.StatusNoContent)
	}
}

func TestLegacyExitAddressesFormat(t *testing.T) {
	ips, err := parseAddresses(strings.NewReader(testList))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"192.0.2.1", "198.51.100.7", "2001:db8::7"} {
		if _, ok := ips[netip.MustParseAddr(s)]; !ok {
			t.Errorf("%s not parsed", s)
		}
	}
	if len(ips) != 3 {
		t.Errorf("parsed %d addresses, want 3", len(ips))
	}
}

func TestDisabled(t *testing.T) {
	srv := newListServer(t, testList)
	cfg := configFor(srv.URL)
	cfg.Enabled = false
	h := newHandler(t, cfg, okHandler)

	if got := serve(h, "192.0.2.1:1234", nil).Code; got != http.StatusNoContent {
		t.Errorf("status %d, want %d", got, http.StatusNoContent)
	}
	time.Sleep(50 * time.Millisecond)
	if hits := atomic.LoadInt64(&srv.hits); hits != 0 {
		t.Errorf("list downloaded %d times while disabled", hits)
	}
}

func TestListIsShared(t *testing.T) {
	srv := newListServer(t, testList)
	for i := 0; i < 10; i++ {
		newHandler(t, configFor(srv.URL), okHandler)
	}
	if hits := atomic.LoadInt64(&srv.hits); hits != 1 {
		t.Errorf("list downloaded %d times, want 1", hits)
	}
}

func TestNewDoesNotWaitForDownload(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		<-release
		_, _ = rw.Write([]byte(testList))
	}))
	t.Cleanup(func() { close(release); srv.Close() })

	start := time.Now()
	h, err := New(context.Background(), okHandler, configFor(srv.URL+"/"+t.Name()), "test")
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("New took %s", d)
	}
	// Requests pass while the list is not loaded yet.
	if got := serve(h, "192.0.2.1:1234", nil).Code; got != http.StatusNoContent {
		t.Errorf("status %d, want %d", got, http.StatusNoContent)
	}
}

func TestUpdateKeepsListOnFailure(t *testing.T) {
	srv := newListServer(t, testList)
	l := newAddressList(srv.URL)
	if err := l.update(); err != nil {
		t.Fatal(err)
	}
	blocked := netip.MustParseAddr("192.0.2.1")

	failures := []struct {
		name   string
		status int
		body   string
	}{
		{"server error", http.StatusInternalServerError, "198.51.100.1"},
		{"empty list", http.StatusOK, ""},
		{"no address", http.StatusOK, "<html>maintenance</html>"},
		{"too large", http.StatusOK, strings.Repeat("1", maxListSize+1)},
	}
	for _, f := range failures {
		srv.set(f.status, f.body)
		if err := l.update(); err == nil {
			t.Errorf("%s: no error", f.name)
		}
		if !l.Contains(blocked) {
			t.Errorf("%s: previous list was not kept", f.name)
		}
	}

	srv.set(http.StatusOK, "198.51.100.1")
	if err := l.update(); err != nil {
		t.Fatal(err)
	}
	if l.Contains(blocked) || !l.Contains(netip.MustParseAddr("198.51.100.1")) {
		t.Error("list was not replaced")
	}
}

func TestUpdateRefusesHTTPSDowngrade(t *testing.T) {
	plain := newListServer(t, testList)
	tlsSrv := httptest.NewTLSServer(http.RedirectHandler(plain.URL, http.StatusFound))
	t.Cleanup(tlsSrv.Close)

	l := newAddressList(tlsSrv.URL)
	l.client.Transport = tlsSrv.Client().Transport
	if err := l.update(); err == nil {
		t.Error("redirect from https to http was followed")
	}
	if hits := atomic.LoadInt64(&plain.hits); hits != 0 {
		t.Errorf("plain http server was hit %d times", hits)
	}
}

func TestRetryUntilFirstSuccess(t *testing.T) {
	srv := newListServer(t, "")
	srv.set(http.StatusServiceUnavailable, "")
	l := newAddressList(srv.URL)
	go l.run(time.Hour, 20*time.Millisecond)

	time.Sleep(100 * time.Millisecond)
	srv.set(http.StatusOK, testList)
	waitLoaded(t, l)
	if !l.Contains(netip.MustParseAddr("192.0.2.1")) {
		t.Error("list not loaded after retry")
	}
}

func TestClientIP(t *testing.T) {
	trusted, err := parsePrefixes([]string{"::ffff:10.0.0.0/104", "2001:db8:ffff::1"})
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name       string
		remoteAddr string
		xff        []string
		want       string
	}{
		{"no header", "203.0.113.1:80", nil, "203.0.113.1"},
		{"untrusted peer ignores header", "203.0.113.1:80", []string{"192.0.2.1"}, "203.0.113.1"},
		{"trusted peer", "10.0.0.1:80", []string{"192.0.2.1"}, "192.0.2.1"},
		{"trusted v6 peer", "[2001:db8:ffff::1]:80", []string{"192.0.2.1"}, "192.0.2.1"},
		{"rightmost untrusted wins", "10.0.0.1:80", []string{"192.0.2.66, 192.0.2.1, 10.0.0.2"}, "192.0.2.1"},
		{"multiple header lines", "10.0.0.1:80", []string{"192.0.2.66", "192.0.2.1"}, "192.0.2.1"},
		{"port and spaces", "10.0.0.1:80", []string{" 192.0.2.1:4711 "}, "192.0.2.1"},
		{"garbage stops walk", "10.0.0.1:80", []string{"192.0.2.1, garbage, 10.0.0.2"}, "10.0.0.2"},
		{"all trusted", "10.0.0.1:80", []string{"10.0.0.3, 10.0.0.2"}, "10.0.0.3"},
		{"trusted peer without header", "10.0.0.1:80", nil, "10.0.0.1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "http://localhost/", nil)
			req.RemoteAddr = tt.remoteAddr
			for _, v := range tt.xff {
				req.Header.Add("X-Forwarded-For", v)
			}
			got, ok := clientIP(req, trusted)
			if !ok || got != netip.MustParseAddr(tt.want) {
				t.Errorf("got %s (%v), want %s", got, ok, tt.want)
			}
		})
	}
}

func TestTrustedProxies(t *testing.T) {
	srv := newListServer(t, testList)
	cfg := configFor(srv.URL)
	cfg.TrustedProxies = []string{"10.0.0.0/8"}
	h := newHandler(t, cfg, okHandler)

	tor := http.Header{"X-Forwarded-For": {"192.0.2.1"}}
	if got := serve(h, "10.0.0.1:80", tor).Code; got != http.StatusForbidden {
		t.Errorf("via trusted proxy: status %d, want %d", got, http.StatusForbidden)
	}
	if got := serve(h, "203.0.113.1:80", tor).Code; got != http.StatusNoContent {
		t.Errorf("via untrusted peer: status %d, want %d", got, http.StatusNoContent)
	}
}

func TestTagMode(t *testing.T) {
	srv := newListServer(t, testList)
	cfg := configFor(srv.URL)
	cfg.Mode = modeTag

	var got http.Header
	next := http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		got = req.Header.Clone()
		rw.WriteHeader(http.StatusNoContent)
	})
	h := newHandler(t, cfg, next)

	spoofed := http.Header{"X-Tor-Exit": {"true"}, "X_tor_exit": {"true"}}

	if code := serve(h, "192.0.2.1:80", spoofed).Code; code != http.StatusNoContent {
		t.Errorf("tor: status %d, want %d", code, http.StatusNoContent)
	}
	if v := got.Values(tagHeader); len(v) != 1 || v[0] != "true" {
		t.Errorf("tor: %s = %q, want [true]", tagHeader, v)
	}

	serve(h, "192.0.2.2:80", spoofed)
	if len(got) != 0 {
		t.Errorf("non-tor: spoofed headers passed on: %v", got)
	}

	// Spoofed headers are also removed while disabled.
	cfg.Enabled = false
	disabled := newHandler(t, cfg, next)
	serve(disabled, "192.0.2.2:80", spoofed)
	if len(got) != 0 {
		t.Errorf("disabled: spoofed headers passed on: %v", got)
	}
}

func TestConcurrentRequestsAndUpdates(t *testing.T) {
	srv := newListServer(t, testList)
	h := newHandler(t, configFor(srv.URL), okHandler)

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				serve(h, "192.0.2.1:80", nil)
			}
		}()
	}
	for i := 0; i < 20; i++ {
		_ = h.list.update()
	}
	wg.Wait()
}
