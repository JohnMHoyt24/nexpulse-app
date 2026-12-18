package checker

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/JohnMHoyt24/nexpulse/backend/internal/db"
)

func TestIsBlockedAddr(t *testing.T) {
	tests := []struct {
		addr string
		want bool
	}{
		{"127.0.0.1", true},
		{"127.255.0.9", true},
		{"::1", true},
		{"::ffff:127.0.0.1", true}, // IPv4-mapped loopback
		{"10.1.2.3", true},
		{"172.16.0.1", true},
		{"192.168.1.1", true},
		{"169.254.169.254", true}, // cloud metadata
		{"fe80::1", true},
		{"fd00:ec2::254", true}, // AWS IPv6 metadata (unique local)
		{"0.0.0.0", true},
		{"::", true},
		{"100.100.100.200", true}, // carrier-grade NAT range
		{"224.0.0.1", true},
		{"255.255.255.255", true},
		{"64:ff9b::a00:1", true}, // NAT64 wrapping 10.0.0.1
		{"2002:a00:1::", true},   // 6to4 wrapping 10.0.0.1
		{"93.184.216.34", false},
		{"8.8.8.8", false},
		{"2606:4700:4700::1111", false},
	}

	for _, tt := range tests {
		t.Run(tt.addr, func(t *testing.T) {
			if got := IsBlockedAddr(netip.MustParseAddr(tt.addr)); got != tt.want {
				t.Errorf("IsBlockedAddr(%s) = %v, want %v", tt.addr, got, tt.want)
			}
		})
	}
}

// TestSafeClientBlocksLoopback checks the real dial-time guard: the safe
// client must refuse to reach a server on loopback whether it is named by IP
// or by a hostname that resolves to loopback.
func TestSafeClientBlocksLoopback(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(target.Close)

	port := target.URL[strings.LastIndex(target.URL, ":")+1:]

	tests := []struct {
		name string
		url  string
	}{
		{"loopback IP", target.URL},
		{"localhost hostname resolves to loopback", "http://localhost:" + port},
		{"IPv6 loopback", "http://[::1]:" + port},
	}

	client := NewSafeClient()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			req, err := http.NewRequestWithContext(ctx, http.MethodGet, tt.url, nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := client.Do(req)
			if err == nil {
				resp.Body.Close()
				t.Fatal("request succeeded, want it blocked")
			}
			if !errors.Is(err, ErrBlockedAddress) {
				t.Errorf("error = %v, want ErrBlockedAddress", err)
			}
		})
	}
}

func TestSafeClientIgnoresProxyEnv(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://proxy.invalid:3128")
	t.Setenv("HTTPS_PROXY", "http://proxy.invalid:3128")

	transport := NewSafeClient().Transport.(*http.Transport)
	if transport.Proxy != nil {
		t.Error("safe client must not use a proxy")
	}
}

func TestSafeClientStopsAfterMaxRedirects(t *testing.T) {
	client := NewSafeClient()
	via := make([]*http.Request, maxRedirects)
	if err := client.CheckRedirect(&http.Request{}, via); err == nil {
		t.Errorf("redirect %d was allowed, want it refused", maxRedirects+1)
	}
	if err := client.CheckRedirect(&http.Request{}, via[:maxRedirects-1]); err != nil {
		t.Errorf("redirect %d refused: %v", maxRedirects, err)
	}
}

// TestCheck runs check against local test servers. It uses a plain client
// because the safe client would (correctly) refuse to reach them.
func TestCheck(t *testing.T) {
	tests := []struct {
		name           string
		handler        http.HandlerFunc
		method         string
		expectedStatus int32
		timeoutSeconds int32
		wantUp         bool
		wantStatus     int32 // 0 means no status code is expected
		wantErrContain string
	}{
		{
			name:           "expected status is up",
			handler:        func(w http.ResponseWriter, r *http.Request) {},
			expectedStatus: http.StatusOK,
			wantUp:         true,
			wantStatus:     http.StatusOK,
		},
		{
			name:           "unexpected status is down",
			handler:        func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) },
			expectedStatus: http.StatusOK,
			wantStatus:     http.StatusServiceUnavailable,
			wantErrContain: "expected status 200, got 503",
		},
		{
			name:           "custom expected status",
			handler:        func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) },
			expectedStatus: http.StatusNoContent,
			wantUp:         true,
			wantStatus:     http.StatusNoContent,
		},
		{
			name: "HEAD method is sent",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodHead {
					w.WriteHeader(http.StatusMethodNotAllowed)
				}
			},
			method:         http.MethodHead,
			expectedStatus: http.StatusOK,
			wantUp:         true,
			wantStatus:     http.StatusOK,
		},
		{
			name: "slow response times out",
			handler: func(w http.ResponseWriter, r *http.Request) {
				select {
				case <-time.After(3 * time.Second):
				case <-r.Context().Done():
				}
			},
			expectedStatus: http.StatusOK,
			timeoutSeconds: 1,
			wantErrContain: "timed out",
		},
		{
			name: "huge body is not read in full",
			handler: func(w http.ResponseWriter, r *http.Request) {
				chunk := strings.Repeat("x", 32<<10)
				for i := 0; i < 1024; i++ { // 32 MiB
					if _, err := w.Write([]byte(chunk)); err != nil {
						return
					}
				}
			},
			expectedStatus: http.StatusOK,
			wantUp:         true,
			wantStatus:     http.StatusOK,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(tt.handler)
			t.Cleanup(srv.Close)

			m := db.Monitor{
				ID:             1,
				URL:            srv.URL,
				Method:         http.MethodGet,
				TimeoutSeconds: 5,
				ExpectedStatus: tt.expectedStatus,
			}
			if tt.method != "" {
				m.Method = tt.method
			}
			if tt.timeoutSeconds != 0 {
				m.TimeoutSeconds = tt.timeoutSeconds
			}

			got := New(nil, srv.Client()).check(context.Background(), m)

			if got.MonitorID != m.ID {
				t.Errorf("MonitorID = %d, want %d", got.MonitorID, m.ID)
			}
			if got.IsUp != tt.wantUp {
				t.Errorf("IsUp = %v, want %v (error: %q)", got.IsUp, tt.wantUp, got.ErrorMessage.String)
			}
			if tt.wantStatus == 0 {
				if got.StatusCode.Valid {
					t.Errorf("StatusCode = %d, want none", got.StatusCode.Int32)
				}
			} else if got.StatusCode.Int32 != tt.wantStatus {
				t.Errorf("StatusCode = %d, want %d", got.StatusCode.Int32, tt.wantStatus)
			}
			if got.StatusCode.Valid != got.ResponseTimeMs.Valid {
				t.Error("response time should be set exactly when a status code is")
			}
			if tt.wantErrContain == "" && got.ErrorMessage.Valid {
				t.Errorf("ErrorMessage = %q, want none", got.ErrorMessage.String)
			}
			if !strings.Contains(got.ErrorMessage.String, tt.wantErrContain) {
				t.Errorf("ErrorMessage = %q, want it to contain %q", got.ErrorMessage.String, tt.wantErrContain)
			}
		})
	}
}

func TestCheckBlockedAddressIsDown(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	t.Cleanup(srv.Close)

	m := db.Monitor{ID: 1, URL: srv.URL, Method: http.MethodGet, TimeoutSeconds: 5, ExpectedStatus: http.StatusOK}
	got := New(nil, NewSafeClient()).check(context.Background(), m)

	if got.IsUp {
		t.Error("IsUp = true, want false")
	}
	if got.ErrorMessage.String != ErrBlockedAddress.Error() {
		t.Errorf("ErrorMessage = %q, want %q", got.ErrorMessage.String, ErrBlockedAddress.Error())
	}
}

func TestErrorText(t *testing.T) {
	tests := []struct {
		name string
		msg  string
	}{
		{"short message kept", "boom"},
		{"long ASCII truncated", strings.Repeat("a", maxErrorMessageBytes*2)},
		{"multibyte cut at boundary", strings.Repeat("é", maxErrorMessageBytes)},
		{"invalid UTF-8 replaced", "bad \xff\xfe bytes"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := errorText(errors.New(tt.msg))
			if !got.Valid {
				t.Fatal("Valid = false")
			}
			if len(got.String) > maxErrorMessageBytes {
				t.Errorf("len = %d, want at most %d", len(got.String), maxErrorMessageBytes)
			}
			if !utf8.ValidString(got.String) {
				t.Error("result is not valid UTF-8")
			}
			if len(tt.msg) <= maxErrorMessageBytes && utf8.ValidString(tt.msg) && got.String != tt.msg {
				t.Errorf("got %q, want %q unchanged", got.String, tt.msg)
			}
		})
	}
}

// fakeStore is an in-memory Store. ListDueMonitors always returns the
// configured monitors; CreateCheckResult records what it was given.
type fakeStore struct {
	mu       sync.Mutex
	due      []db.Monitor
	listErr  error
	recorded []db.CreateCheckResultParams
}

func (f *fakeStore) ListDueMonitors(ctx context.Context) ([]db.Monitor, error) {
	return f.due, f.listErr
}

func (f *fakeStore) CreateCheckResult(ctx context.Context, arg db.CreateCheckResultParams) (db.CheckResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.recorded = append(f.recorded, arg)
	return db.CheckResult{}, nil
}

func TestStartDueChecksRecordsResults(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	t.Cleanup(srv.Close)

	store := &fakeStore{due: []db.Monitor{
		{ID: 1, URL: srv.URL, Method: http.MethodGet, TimeoutSeconds: 5, ExpectedStatus: http.StatusOK},
		{ID: 2, URL: srv.URL, Method: http.MethodGet, TimeoutSeconds: 5, ExpectedStatus: http.StatusTeapot},
	}}
	c := New(store, srv.Client())

	c.startDueChecks(context.Background())
	c.wg.Wait()

	if len(store.recorded) != 2 {
		t.Fatalf("recorded %d results, want 2", len(store.recorded))
	}
	upByID := map[int64]bool{}
	for _, r := range store.recorded {
		upByID[r.MonitorID] = r.IsUp
	}
	if !upByID[1] || upByID[2] {
		t.Errorf("up by monitor = %v, want 1 up and 2 down", upByID)
	}
}

// TestStartDueChecksSkipsInFlight checks that a monitor whose previous check
// is still running is not checked a second time in parallel.
func TestStartDueChecksSkipsInFlight(t *testing.T) {
	var (
		mu       sync.Mutex
		requests int
	)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		mu.Unlock()
		<-release
	}))
	t.Cleanup(srv.Close)

	store := &fakeStore{due: []db.Monitor{
		{ID: 1, URL: srv.URL, Method: http.MethodGet, TimeoutSeconds: 5, ExpectedStatus: http.StatusOK},
	}}
	c := New(store, srv.Client())

	c.startDueChecks(context.Background())
	c.startDueChecks(context.Background()) // first check still blocked
	close(release)
	c.wg.Wait()

	if requests != 1 {
		t.Errorf("site received %d requests, want 1", requests)
	}
	if len(store.recorded) != 1 {
		t.Errorf("recorded %d results, want 1", len(store.recorded))
	}
}

func TestCheckInterruptedByShutdownIsNotRecorded(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)

	store := &fakeStore{}
	c := New(store, srv.Client())
	m := db.Monitor{ID: 1, URL: srv.URL, Method: http.MethodGet, TimeoutSeconds: 5, ExpectedStatus: http.StatusOK}

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	c.checkAndRecord(ctx, m)

	if len(store.recorded) != 0 {
		t.Errorf("recorded %d results, want 0", len(store.recorded))
	}
}

func TestRunStopsOnCancel(t *testing.T) {
	store := &fakeStore{listErr: errors.New("database down")}
	c := New(store, http.DefaultClient)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		c.Run(ctx)
		close(done)
	}()
	cancel()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
}
