package httpx

import (
	"bytes"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/basmanjacks/uaanime/internal/errs"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// bodyOfSize — відповідь 200 із тілом заданого розміру, без мережі.
func bodyOfSize(n int) http.RoundTripper {
	return roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(bytes.NewReader(bytes.Repeat([]byte("a"), n))),
			Header:     http.Header{},
		}, nil
	})
}

func mustRequest(t *testing.T, rawURL string) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, rawURL, nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	return req
}

func TestNewClientRejectsHTTPSRedirectToHTTP(t *testing.T) {
	var hit atomic.Bool
	destination := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		hit.Store(true)
	}))
	defer destination.Close()

	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Redirect(w, &http.Request{}, destination.URL+"/", http.StatusFound)
	}))
	defer origin.Close()

	res, err := NewClient(origin.Client().Transport).Get(origin.URL)
	if res != nil {
		_ = res.Body.Close()
	}
	if !errors.Is(err, errs.ErrProvider) {
		t.Fatalf("Get error = %v, want ErrProvider", err)
	}
	if hit.Load() {
		t.Fatal("redirect destination handler was hit")
	}
}

func TestNewClientRejectsRedirectToOtherHost(t *testing.T) {
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Redirect(w, &http.Request{}, "https://other.example/", http.StatusFound)
	}))
	defer origin.Close()

	res, err := NewClient(origin.Client().Transport).Get(origin.URL)
	if res != nil {
		_ = res.Body.Close()
	}
	if !errors.Is(err, errs.ErrProvider) {
		t.Fatalf("Get error = %v, want ErrProvider", err)
	}
}

func TestNewClientAllowsSameHostRelativeRedirect(t *testing.T) {
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/final" {
			_, _ = io.WriteString(w, "final body")
			return
		}
		http.Redirect(w, r, "/final", http.StatusFound)
	}))
	defer origin.Close()

	res, err := NewClient(origin.Client().Transport).Get(origin.URL)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if got := string(body); got != "final body" {
		t.Fatalf("body = %q, want %q", got, "final body")
	}
	if strings.TrimSpace(res.Request.URL.Path) != "/final" {
		t.Fatalf("final path = %q, want /final", res.Request.URL.Path)
	}
}

func TestDoRejectsOversizedBody(t *testing.T) {
	client := &http.Client{Transport: bodyOfSize(MaxBody + 1)}
	_, err := Do(client, mustRequest(t, "https://example.test/big"))
	if !errors.Is(err, errs.ErrProvider) {
		t.Fatalf("Do error = %v, want ErrProvider", err)
	}
	if !strings.Contains(err.Error(), "завелика") {
		t.Fatalf("Do error = %v, want повідомлення про завелику відповідь", err)
	}
}

func TestDoAcceptsBodyAtLimit(t *testing.T) {
	client := &http.Client{Transport: bodyOfSize(MaxBody)}
	body, err := Do(client, mustRequest(t, "https://example.test/limit"))
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	if len(body) != MaxBody {
		t.Fatalf("len(body) = %d, want %d", len(body), MaxBody)
	}
}

func TestDoClassifiesDialFailureAsOffline(t *testing.T) {
	// Закритий порт на loopback: помилка з'єднання без жодного зовнішнього запиту.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	_, err = Do(NewClient(nil), mustRequest(t, "http://"+addr+"/x"))
	if !errs.Offline(err) {
		t.Fatalf("Do error = %v, want offline", err)
	}
}

func TestDoClassifiesHTTPErrorAsProvider(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusServiceUnavailable,
			Body:       io.NopCloser(strings.NewReader("")),
			Header:     http.Header{},
		}, nil
	})}
	_, err := Do(client, mustRequest(t, "https://example.test/x"))
	if !errors.Is(err, errs.ErrProvider) {
		t.Fatalf("Do error = %v, want ErrProvider", err)
	}
	if errs.Offline(err) {
		t.Fatalf("503 класифіковано як офлайн: %v", err)
	}
	if reason, delay := errs.ReasonOf(err); reason != errs.ReasonUnknown || delay != 0 {
		t.Fatalf("ReasonOf(%v) = (%q, %v), очікував невідому причину без затримки", err, reason, delay)
	}
}

func TestDoReturnsStatusAndRetryAfter(t *testing.T) {
	const rawURL = "https://example.test/x"
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusTooManyRequests,
			Body:       http.NoBody,
			Header:     http.Header{"Retry-After": {"30"}},
		}, nil
	})}
	_, err := Do(client, mustRequest(t, rawURL))
	var status *StatusError
	if !errors.As(err, &status) || status.Code != 429 || status.URL != rawURL || status.RetryAfter != 30*time.Second {
		t.Fatalf("Do error = %v, StatusError = %+v, очікував %s, 429, 30 с", err, status, rawURL)
	}
	if want := rawURL + ": HTTP 429: " + errs.ErrProvider.Error(); err.Error() != want || !errors.Is(err, errs.ErrProvider) {
		t.Fatalf("Do error = %q, очікував %q і клас ErrProvider", err, want)
	}
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		value string
		want  time.Duration
	}{
		{"120", 120 * time.Second},
		{now.Add(90 * time.Second).Format(http.TimeFormat), 90 * time.Second},
		{now.Add(-time.Minute).Format(http.TimeFormat), 0},
		{now.Add(48 * time.Hour).Format(http.TimeFormat), 24 * time.Hour},
		{"abc", 0},
		{"-1", 0},
		{"999999", 24 * time.Hour},
		{"999999999999999999999999", 24 * time.Hour},
		{"999999999999999999999999abc", 0},
	}
	for _, tt := range tests {
		if got := ParseRetryAfter(tt.value, now); got != tt.want {
			t.Errorf("ParseRetryAfter(%q) = %v, очікував %v", tt.value, got, tt.want)
		}
	}
}

func TestMultiTransportSkipsToNext(t *testing.T) {
	var second atomic.Bool
	mt := MultiTransport{
		roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, ErrSkip }),
		roundTripFunc(func(*http.Request) (*http.Response, error) {
			second.Store(true)
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader("ok")),
				Header:     http.Header{},
			}, nil
		}),
	}
	body, err := Do(&http.Client{Transport: mt}, mustRequest(t, "https://example.test/x"))
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	if !second.Load() || string(body) != "ok" {
		t.Fatalf("body = %q, second hit = %v", body, second.Load())
	}
}

func TestMultiTransportFailsWhenNobodyHandles(t *testing.T) {
	mt := MultiTransport{
		roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, ErrSkip }),
		roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, ErrSkip }),
	}
	_, err := Do(&http.Client{Transport: mt}, mustRequest(t, "https://example.test/x"))
	if err == nil {
		t.Fatal("Do: очікував помилку, коли жоден транспорт не обробив запит")
	}
	if !errors.Is(err, errs.ErrProvider) {
		t.Fatalf("Do error = %v, want ErrProvider", err)
	}
}
