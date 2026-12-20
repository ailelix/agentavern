package ddgs

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	utls "github.com/refraction-networking/utls"
	"golang.org/x/net/http2"
	"golang.org/x/net/proxy"
)

const defaultClientTimeout = 10 * time.Second

// ClientOptions configures the HTTP client created by NewHTTPClient.
type ClientOptions struct {
	Timeout     time.Duration                                  // default 10s
	Proxy       string                                         // http/https/socks5 URL; empty means direct
	Impersonate bool                                           // when true, use utls Chrome TLS fingerprint
	DialGuard   func(ctx context.Context, ip netip.Addr) error // called on each resolved IP before dialing

	rootCAs *x509.CertPool // test-only hook for httptest TLS servers
}

// NewHTTPClient returns an http.Client with optional browser TLS fingerprinting.
// When ALPN negotiates h2 it uses golang.org/x/net/http2; otherwise HTTP/1.1.
func NewHTTPClient(opts ClientOptions) *http.Client {
	if opts.Timeout <= 0 {
		opts.Timeout = defaultClientTimeout
	}

	rt := newFingerprintedTransport(opts)
	jar, _ := cookiejar.New(nil)
	return &http.Client{
		Timeout:   opts.Timeout,
		Transport: rt,
		Jar:       jar,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			return nil
		},
	}
}

// BrowserHeaders returns Chrome-consistent request headers matching the TLS fingerprint.
// Accept-Encoding is intentionally omitted so Go's transport requests and decodes gzip transparently.
func BrowserHeaders() http.Header {
	h := make(http.Header)
	h.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	h.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,image/apng,*/*;q=0.8")
	h.Set("Accept-Language", "en-US,en;q=0.9,zh-CN;q=0.8,zh;q=0.7")
	h.Set("Sec-Ch-Ua", `"Google Chrome";v="131", "Chromium";v="131", "Not_A Brand";v="24"`)
	h.Set("Sec-Ch-Ua-Mobile", "?0")
	h.Set("Sec-Ch-Ua-Platform", `"Windows"`)
	h.Set("Sec-Fetch-Dest", "document")
	h.Set("Sec-Fetch-Mode", "navigate")
	h.Set("Sec-Fetch-Site", "none")
	h.Set("Sec-Fetch-User", "?1")
	h.Set("Upgrade-Insecure-Requests", "1")
	return h
}

type preDialedConnKey struct{}

type preDialedConnBox struct {
	mu   sync.Mutex
	conn net.Conn
}

func (b *preDialedConnBox) take() net.Conn {
	b.mu.Lock()
	defer b.mu.Unlock()
	c := b.conn
	b.conn = nil
	return c
}

func (b *preDialedConnBox) closeUnused() {
	b.mu.Lock()
	c := b.conn
	b.conn = nil
	b.mu.Unlock()
	if c != nil {
		_ = c.Close()
	}
}

type fingerprintedTransport struct {
	opts     ClientOptions
	proxyURL *url.URL
	dialer   *net.Dialer

	plainTransport *http.Transport
	h1Transport    *http.Transport
	h2Transport    *http2.Transport

	mu        sync.Mutex
	h2Conns   map[string]*http2.ClientConn
	hostProto map[string]string // addr -> "h2" | "h1"
}

func newFingerprintedTransport(opts ClientOptions) *fingerprintedTransport {
	var parsedProxy *url.URL
	if strings.TrimSpace(opts.Proxy) != "" {
		if u, err := url.Parse(strings.TrimSpace(opts.Proxy)); err == nil {
			parsedProxy = u
		}
	}

	ft := &fingerprintedTransport{
		opts:     opts,
		proxyURL: parsedProxy,
		dialer: &net.Dialer{
			Timeout:   opts.Timeout,
			KeepAlive: 30 * time.Second,
		},
		h2Transport: &http2.Transport{},
		h2Conns:     make(map[string]*http2.ClientConn),
		hostProto:   make(map[string]string),
	}

	baseTLS := &tls.Config{RootCAs: opts.rootCAs}
	ft.plainTransport = &http.Transport{
		Proxy:                 ft.httpProxyFunc(),
		DialContext:           ft.dialContext,
		TLSClientConfig:       baseTLS,
		ForceAttemptHTTP2:     !opts.Impersonate,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}

	ft.h1Transport = &http.Transport{
		DialTLSContext:        ft.dialTLSForH1,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}

	return ft
}

func (ft *fingerprintedTransport) httpProxyFunc() func(*http.Request) (*url.URL, error) {
	if ft.proxyURL == nil {
		return nil
	}
	scheme := strings.ToLower(ft.proxyURL.Scheme)
	if scheme == "http" || scheme == "https" {
		return http.ProxyURL(ft.proxyURL)
	}
	return nil
}

func (ft *fingerprintedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL == nil {
		return nil, errors.New("ddgs: nil request URL")
	}
	if !ft.opts.Impersonate || !strings.EqualFold(req.URL.Scheme, "https") {
		return ft.plainTransport.RoundTrip(req)
	}
	if strings.TrimSpace(ft.opts.Proxy) != "" && ft.proxyURL == nil {
		return nil, fmt.Errorf("ddgs: invalid proxy URL %q", ft.opts.Proxy)
	}

	addr := canonicalAddr(req.URL)
	host := req.URL.Hostname()

	ft.mu.Lock()
	proto := ft.hostProto[addr]
	cc := ft.h2Conns[addr]
	ft.mu.Unlock()

	if proto == "h1" {
		return ft.h1Transport.RoundTrip(req)
	}
	if cc != nil && cc.CanTakeNewRequest() {
		return cc.RoundTrip(req)
	}

	uconn, negProto, err := ft.dialUTLS(req.Context(), addr, host, nil)
	if err != nil {
		return nil, err
	}

	if negProto == "h2" {
		newCC, err := ft.h2Transport.NewClientConn(uconn)
		if err != nil {
			_ = uconn.Close()
			return nil, err
		}
		ft.mu.Lock()
		ft.hostProto[addr] = "h2"
		ft.h2Conns[addr] = newCC
		ft.mu.Unlock()
		return newCC.RoundTrip(req)
	}

	ft.mu.Lock()
	ft.hostProto[addr] = "h1"
	ft.mu.Unlock()

	box := &preDialedConnBox{conn: uconn}
	defer box.closeUnused()
	ctx := context.WithValue(req.Context(), preDialedConnKey{}, box)
	return ft.h1Transport.RoundTrip(req.Clone(ctx))
}

func (ft *fingerprintedTransport) dialTLSForH1(ctx context.Context, _, addr string) (net.Conn, error) {
	if box, ok := ctx.Value(preDialedConnKey{}).(*preDialedConnBox); ok && box != nil {
		if c := box.take(); c != nil {
			return c, nil
		}
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	uconn, _, err := ft.dialUTLS(ctx, addr, host, []string{"http/1.1"})
	return uconn, err
}

func (ft *fingerprintedTransport) dialUTLS(ctx context.Context, addr, serverName string, forceALPN []string) (*utls.UConn, string, error) {
	rawConn, err := ft.dialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, "", err
	}

	cfg := &utls.Config{
		ServerName: serverName,
		RootCAs:    ft.opts.rootCAs,
	}

	var uconn *utls.UConn
	if len(forceALPN) > 0 {
		spec, err := utls.UTLSIdToSpec(utls.HelloChrome_Auto)
		if err != nil {
			_ = rawConn.Close()
			return nil, "", err
		}
		for _, ext := range spec.Extensions {
			if alpn, ok := ext.(*utls.ALPNExtension); ok {
				alpn.AlpnProtocols = forceALPN
			}
		}
		uconn = utls.UClient(rawConn, cfg, utls.HelloCustom)
		if err := uconn.ApplyPreset(&spec); err != nil {
			_ = rawConn.Close()
			return nil, "", err
		}
	} else {
		uconn = utls.UClient(rawConn, cfg, utls.HelloChrome_Auto)
	}

	if err := uconn.HandshakeContext(ctx); err != nil {
		_ = rawConn.Close()
		return nil, "", err
	}
	return uconn, uconn.ConnectionState().NegotiatedProtocol, nil
}

func (ft *fingerprintedTransport) dialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if strings.TrimSpace(ft.opts.Proxy) != "" && ft.proxyURL == nil {
		return nil, fmt.Errorf("ddgs: invalid proxy URL %q", ft.opts.Proxy)
	}
	if ft.proxyURL != nil {
		scheme := strings.ToLower(ft.proxyURL.Scheme)
		switch scheme {
		case "socks5", "socks5h":
			d, err := proxy.FromURL(ft.proxyURL, &guardedNetDialer{ft: ft, ctx: ctx})
			if err != nil {
				return nil, err
			}
			if cd, ok := d.(proxy.ContextDialer); ok {
				return cd.DialContext(ctx, network, addr)
			}
			return d.Dial(network, addr)
		case "http", "https":
			if ft.opts.Impersonate {
				return ft.dialViaHTTPProxy(ctx, addr)
			}
		default:
			return nil, fmt.Errorf("ddgs: unsupported proxy scheme %q", ft.proxyURL.Scheme)
		}
	}
	return ft.guardedDial(ctx, network, addr)
}

func (ft *fingerprintedTransport) dialViaHTTPProxy(ctx context.Context, targetAddr string) (net.Conn, error) {
	proxyAddr := canonicalAddr(ft.proxyURL)
	conn, err := ft.guardedDial(ctx, "tcp", proxyAddr)
	if err != nil {
		return nil, err
	}
	if strings.EqualFold(ft.proxyURL.Scheme, "https") {
		tlsConn := tls.Client(conn, &tls.Config{
			ServerName: ft.proxyURL.Hostname(),
			RootCAs:    ft.opts.rootCAs,
		})
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			_ = conn.Close()
			return nil, err
		}
		conn = tlsConn
	}

	req := &http.Request{
		Method: http.MethodConnect,
		URL:    &url.URL{Opaque: targetAddr},
		Host:   targetAddr,
		Header: make(http.Header),
	}
	if ft.proxyURL.User != nil {
		if pw, ok := ft.proxyURL.User.Password(); ok {
			req.SetBasicAuth(ft.proxyURL.User.Username(), pw)
			req.Header.Set("Proxy-Authorization", req.Header.Get("Authorization"))
			req.Header.Del("Authorization")
		}
	}
	if err := req.Write(conn); err != nil {
		_ = conn.Close()
		return nil, err
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_ = conn.Close()
		return nil, fmt.Errorf("ddgs: proxy CONNECT %s failed: %s", targetAddr, resp.Status)
	}
	if br.Buffered() > 0 {
		return &bufferedConn{Conn: conn, br: br}, nil
	}
	return conn, nil
}

func (ft *fingerprintedTransport) guardedDial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}

	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()
		if ft.opts.DialGuard != nil {
			if err := ft.opts.DialGuard(ctx, ip); err != nil {
				return nil, err
			}
		}
		return ft.dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
	}

	ipNet := "ip"
	switch network {
	case "tcp4":
		ipNet = "ip4"
	case "tcp6":
		ipNet = "ip6"
	}

	ips, err := net.DefaultResolver.LookupNetIP(ctx, ipNet, host)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("ddgs: no IP addresses resolved for %s", host)
	}

	if ft.opts.DialGuard != nil {
		for _, ip := range ips {
			if err := ft.opts.DialGuard(ctx, ip.Unmap()); err != nil {
				return nil, err
			}
		}
	}

	var lastErr error
	for _, ip := range ips {
		conn, err := ft.dialer.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

type guardedNetDialer struct {
	ft  *fingerprintedTransport
	ctx context.Context
}

func (g *guardedNetDialer) Dial(network, addr string) (net.Conn, error) {
	return g.ft.guardedDial(g.ctx, network, addr)
}

type bufferedConn struct {
	net.Conn
	br *bufio.Reader
}

func (b *bufferedConn) Read(p []byte) (int, error) {
	return b.br.Read(p)
}

func canonicalAddr(u *url.URL) string {
	host := u.Hostname()
	port := u.Port()
	if port == "" {
		if strings.EqualFold(u.Scheme, "https") {
			port = "443"
		} else {
			port = "80"
		}
	}
	return net.JoinHostPort(host, port)
}
