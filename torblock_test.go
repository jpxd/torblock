package torblock

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

const exitAddresses = `ExitNode 0011BD2485AD45D984EC4159C88FC066E5E3300E
Published 2026-12-09 01:51:45
LastStatus 2026-12-09 03:00:00
ExitAddress 185.220.101.152 2026-12-09 03:03:24
ExitNode 0091174DE56EADE4B0DA3F12E4F2C5BB1C8E0BB3
Published 2026-12-09 05:48:33
LastStatus 2026-12-09 06:00:00
ExitAddress 23.129.64.159 2026-12-09 06:06:57
ExitAddress 2001:db8::1 2026-12-09 06:06:57
`

// listServer serves a mutable body and counts the requests it receives.
type listServer struct {
	*httptest.Server
	mu     sync.Mutex
	body   string
	status int
	hits   int32
}

func newListServer(t *testing.T, body string) *listServer {
	t.Helper()
	s := &listServer{body: body, status: http.StatusOK}
	s.Server = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&s.hits, 1)
		s.mu.Lock()
		defer s.mu.Unlock()
		rw.WriteHeader(s.status)
		_, _ = rw.Write([]byte(s.body))
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *listServer) set(status int, body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status = status
	s.body = body
}

func newHandler(t *testing.T, url string) http.Handler {
	t.Helper()
	cfg := CreateConfig()
	cfg.AddressListURL = url
	h, err := New(context.Background(), okHandler(), cfg, "torblock")
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func okHandler() http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		rw.WriteHeader(http.StatusNoContent)
	})
}

func statusFor(h http.Handler, remoteAddr string) int {
	req := httptest.NewRequest(http.MethodGet, "http://localhost", nil)
	req.RemoteAddr = remoteAddr
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code
}

func TestConfigValidation(t *testing.T) {
	srv := newListServer(t, exitAddresses)

	tests := []struct {
		name    string
		mutate  func(*Config)
		wantErr bool
	}{
		{name: "valid", mutate: func(*Config) {}},
		{name: "bad url", mutate: func(c *Config) { c.AddressListURL = "bad" }, wantErr: true},
		{name: "non http scheme", mutate: func(c *Config) { c.AddressListURL = "file:///etc/passwd" }, wantErr: true},
		{name: "interval too low", mutate: func(c *Config) { c.UpdateIntervalSeconds = 1 }, wantErr: true},
		{name: "unreachable url only warns", mutate: func(c *Config) { c.AddressListURL = "http://127.0.0.1:1/list" }},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cfg := CreateConfig()
			cfg.AddressListURL = srv.URL
			test.mutate(cfg)
			_, err := New(context.Background(), okHandler(), cfg, "torblock")
			if (err != nil) != test.wantErr {
				t.Fatalf("New() error = %v, wantErr %v", err, test.wantErr)
			}
		})
	}
}

func TestRequests(t *testing.T) {
	srv := newListServer(t, exitAddresses)
	h := newHandler(t, srv.URL)

	tests := []struct {
		remoteAddr string
		want       int
	}{
		{"185.220.101.152:1234", http.StatusForbidden},
		{"23.129.64.159:1234", http.StatusForbidden},
		{"[::ffff:185.220.101.152]:1234", http.StatusForbidden}, // IPv4-mapped IPv6
		{"[2001:db8::1]:1234", http.StatusForbidden},
		{"[2001:db8::1%eth0]:1234", http.StatusForbidden},
		{"127.0.0.1:1234", http.StatusNoContent},
		{"[2001:db8::2]:1234", http.StatusNoContent},
		{"not-an-address", http.StatusNoContent},
	}
	for _, test := range tests {
		if got := statusFor(h, test.remoteAddr); got != test.want {
			t.Errorf("%s: status = %d, want %d", test.remoteAddr, got, test.want)
		}
	}
}

func TestForwardedHeadersAreIgnored(t *testing.T) {
	srv := newListServer(t, exitAddresses)
	h := newHandler(t, srv.URL)

	req := httptest.NewRequest(http.MethodGet, "http://localhost", nil)
	req.RemoteAddr = "185.220.101.152:1234"
	req.Header.Set("X-Forwarded-For", "127.0.0.1")
	req.Header.Set("X-Real-Ip", "127.0.0.1")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusForbidden)
	}
}

func TestDisabled(t *testing.T) {
	srv := newListServer(t, exitAddresses)
	cfg := CreateConfig()
	cfg.AddressListURL = srv.URL
	cfg.Enabled = false
	h, err := New(context.Background(), okHandler(), cfg, "torblock")
	if err != nil {
		t.Fatal(err)
	}
	if got := statusFor(h, "185.220.101.152:1234"); got != http.StatusNoContent {
		t.Fatalf("status = %d, want %d", got, http.StatusNoContent)
	}
	if hits := atomic.LoadInt32(&srv.hits); hits != 0 {
		t.Fatalf("disabled plugin downloaded the list %d times", hits)
	}
}

// Traefik re-creates middlewares on every dynamic configuration change: the
// list must be downloaded (and its update goroutine started) only once.
func TestListIsSharedBetweenInstances(t *testing.T) {
	srv := newListServer(t, exitAddresses)
	for i := 0; i < 10; i++ {
		h := newHandler(t, srv.URL)
		if got := statusFor(h, "185.220.101.152:1234"); got != http.StatusForbidden {
			t.Fatalf("instance %d: status = %d, want %d", i, got, http.StatusForbidden)
		}
	}
	if hits := atomic.LoadInt32(&srv.hits); hits != 1 {
		t.Fatalf("list downloaded %d times, want 1", hits)
	}
}

func TestUpdate(t *testing.T) {
	srv := newListServer(t, exitAddresses)
	h := newHandler(t, srv.URL)
	list := h.(*TorBlock).list

	// Failed or empty downloads keep the previous list.
	for _, bad := range []struct {
		status int
		body   string
	}{
		{http.StatusInternalServerError, "oops"},
		{http.StatusOK, ""},
		{http.StatusOK, "<html>maintenance</html>"},
	} {
		srv.set(bad.status, bad.body)
		if err := list.update(); err == nil {
			t.Errorf("update() with status %d body %q: no error", bad.status, bad.body)
		}
		if !list.Contains("185.220.101.152") {
			t.Errorf("list lost after a failed update (status %d body %q)", bad.status, bad.body)
		}
	}

	// A successful download replaces the list (plain one-address-per-line format).
	srv.set(http.StatusOK, "# torbulkexitlist\n45.66.35.20\n193.36.132.21\n")
	if err := list.update(); err != nil {
		t.Fatal(err)
	}
	if list.Contains("185.220.101.152") {
		t.Error("old address still blocked after update")
	}
	if !list.Contains("45.66.35.20") || !list.Contains("193.36.132.21") {
		t.Error("new addresses not blocked after update")
	}
}

func TestParseAddresses(t *testing.T) {
	ips, err := parseAddresses(strings.NewReader(exitAddresses + "# 9.9.9.9\nExitAddress 999.1.1.1 x\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(ips) != 3 {
		t.Fatalf("got %d addresses, want 3: %v", len(ips), ips)
	}
}
