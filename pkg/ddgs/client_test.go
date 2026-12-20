package ddgs

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func serverRootPool(t *testing.T, srv *httptest.Server) *x509.CertPool {
	t.Helper()
	pool := x509.NewCertPool()
	cert := srv.Certificate()
	if cert == nil {
		t.Fatal("server has no TLS certificate")
	}
	pool.AddCert(cert)
	return pool
}

func TestHTTPClientH2AndH1(t *testing.T) {
	t.Run("http2", func(t *testing.T) {
		var protoMajor atomic.Int32
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			protoMajor.Store(int32(r.ProtoMajor))
			_, _ = w.Write([]byte("ok-h2"))
		}))
		srv.EnableHTTP2 = true
		srv.StartTLS()
		defer srv.Close()

		client := NewHTTPClient(ClientOptions{
			Timeout:     5 * time.Second,
			Impersonate: true,
			rootCAs:     serverRootPool(t, srv),
		})

		resp, err := client.Get(srv.URL)
		if err != nil {
			t.Fatalf("GET h2 server failed: %v", err)
		}
		defer resp.Body.Close()

		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		if string(body) != "ok-h2" {
			t.Fatalf("body = %q, want %q", body, "ok-h2")
		}
		if got := protoMajor.Load(); got != 2 {
			t.Fatalf("ProtoMajor = %d, want 2", got)
		}
	})

	t.Run("http1", func(t *testing.T) {
		var protoMajor atomic.Int32
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			protoMajor.Store(int32(r.ProtoMajor))
			_, _ = w.Write([]byte("ok-h1"))
		}))
		srv.EnableHTTP2 = false
		srv.StartTLS()
		defer srv.Close()

		client := NewHTTPClient(ClientOptions{
			Timeout:     5 * time.Second,
			Impersonate: true,
			rootCAs:     serverRootPool(t, srv),
		})

		resp, err := client.Get(srv.URL)
		if err != nil {
			t.Fatalf("GET h1 server failed: %v", err)
		}
		defer resp.Body.Close()

		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		if string(body) != "ok-h1" {
			t.Fatalf("body = %q, want %q", body, "ok-h1")
		}
		if got := protoMajor.Load(); got != 1 {
			t.Fatalf("ProtoMajor = %d, want 1", got)
		}
	})
}

func TestHTTPClientDialGuard(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("should-not-reach"))
	}))
	defer srv.Close()

	guardErr := errors.New("blocked loopback address")
	client := NewHTTPClient(ClientOptions{
		Timeout: 5 * time.Second,
		DialGuard: func(ctx context.Context, ip netip.Addr) error {
			if ip.IsLoopback() {
				return fmt.Errorf("%w: %s", guardErr, ip)
			}
			return nil
		},
	})

	resp, err := client.Get(srv.URL)
	if err == nil {
		resp.Body.Close()
		t.Fatal("expected error from DialGuard, got nil")
	}
	if !strings.Contains(err.Error(), guardErr.Error()) {
		t.Fatalf("error = %q, want substring %q", err.Error(), guardErr.Error())
	}
}

func TestHTTPClientRedirectLimitAndGuard(t *testing.T) {
	var hops atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hops.Add(1)
		http.Redirect(w, r, fmt.Sprintf("/hop/%d", n), http.StatusFound)
	}))
	defer srv.Close()

	client := NewHTTPClient(ClientOptions{Timeout: 5 * time.Second})
	resp, err := client.Get(srv.URL)
	if err == nil {
		resp.Body.Close()
		t.Fatal("expected redirect limit error, got nil")
	}
	if !strings.Contains(err.Error(), "stopped after 5 redirects") {
		t.Fatalf("error = %q, want substring %q", err.Error(), "stopped after 5 redirects")
	}
}

func TestBrowserHeaders(t *testing.T) {
	h := BrowserHeaders()
	for _, key := range []string{"User-Agent", "Accept", "Accept-Language", "Sec-Ch-Ua"} {
		if h.Get(key) == "" {
			t.Errorf("BrowserHeaders missing %s", key)
		}
	}
}
