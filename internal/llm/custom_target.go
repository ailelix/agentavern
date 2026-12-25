package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/zendev-sh/goai/provider"
	"github.com/zendev-sh/goai/provider/anthropic"
	"github.com/zendev-sh/goai/provider/compat"
	"github.com/zendev-sh/goai/provider/google"

	"github.com/ailelix/AgenTavern/internal/model"
)

const (
	defaultCustomModelListTimeout = 15 * time.Second
	maxCustomModelListBytes       = 4 << 20
	safeGoogleBaseSentinel        = "https://custom-gemini-base.invalid"
	safeGoogleBaseSentinelHost    = "custom-gemini-base.invalid"
)

var (
	// ErrInvalidCustomAPI indicates a custom_api configuration failed validation.
	ErrInvalidCustomAPI = errors.New("llm: invalid custom API configuration")
	// ErrCustomAPIBlockedURL indicates a custom_api URL targets a disallowed host or IP range.
	ErrCustomAPIBlockedURL = errors.New("llm: blocked custom API URL")
)

// blockedMetadataPrefixes holds link-local and cloud instance metadata IP ranges.
var blockedMetadataPrefixes = []netip.Prefix{
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("fe80::/10"),
	netip.MustParsePrefix("fd00:ec2::254/128"),
}

// blockedMetadataHosts holds known cloud metadata hostnames (lowercased, no trailing dot).
var blockedMetadataHosts = map[string]struct{}{
	"metadata.google.internal": {},
	"metadata.goog":            {},
	"169.254.169.254":          {},
}

// forbiddenCustomHeaders holds HTTP header names that callers may not override.
var forbiddenCustomHeaders = map[string]struct{}{
	"host":                {},
	"content-length":      {},
	"transfer-encoding":   {},
	"connection":          {},
	"proxy-connection":    {},
	"proxy-authenticate":  {},
	"proxy-authorization": {},
	"keep-alive":          {},
	"te":                  {},
	"trailer":             {},
	"upgrade":             {},
}

// CustomAPIConfig represents per-request custom endpoint parameters supplied by compat clients.
type CustomAPIConfig struct {
	ProxyPreset          string            `json:"proxy_preset"`
	APIURL               string            `json:"apiurl"`
	Key                  string            `json:"key"`
	Model                string            `json:"model"`
	Source               string            `json:"source"`
	MaxTokens            int               `json:"max_tokens"`
	Temperature          *float64          `json:"temperature"`
	TopP                 *float64          `json:"top_p"`
	CustomIncludeBody    map[string]any    `json:"custom_include_body"`
	CustomExcludeBody    []string          `json:"custom_exclude_body"`
	CustomIncludeHeaders map[string]string `json:"custom_include_headers"`
}

// SecretValues returns all non-empty secret strings from cfg (Key and every
// CustomIncludeHeaders value) for error redaction via SanitizeError.
func (cfg CustomAPIConfig) SecretValues() []string {
	out := make([]string, 0, 1+len(cfg.CustomIncludeHeaders))
	seen := make(map[string]struct{}, 1+len(cfg.CustomIncludeHeaders))
	add := func(v string) {
		if v == "" {
			return
		}
		if _, ok := seen[v]; ok {
			return
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	add(cfg.Key)
	for _, v := range cfg.CustomIncludeHeaders {
		add(v)
	}
	return out
}

// NormalizeCustomSource validates and normalizes custom_api.source to the
// allowlist: "openai" (default for ""), "anthropic", or "gemini".
// Sources that could read server environment credentials (bedrock, vertex, azure, etc.) are rejected.
func NormalizeCustomSource(source string) (string, error) {
	switch s := strings.ToLower(strings.TrimSpace(source)); s {
	case "", "openai":
		return "openai", nil
	case "anthropic":
		return "anthropic", nil
	case "gemini":
		return "gemini", nil
	default:
		return "", fmt.Errorf("%w: unsupported custom_api source %q", ErrInvalidCustomAPI, source)
	}
}

// ValidateCustomAPI enforces ADR-0001 and B2 safety invariants on cfg.
// hasPresetRef must be true when the request references a non-"in_use" backend profile.
func ValidateCustomAPI(cfg CustomAPIConfig, hasPresetRef bool) error {
	usePreset := strings.TrimSpace(cfg.ProxyPreset) != "" || hasPresetRef
	hasOverrides := strings.TrimSpace(cfg.APIURL) != "" ||
		strings.TrimSpace(cfg.Key) != "" ||
		strings.TrimSpace(cfg.Source) != "" ||
		len(cfg.CustomIncludeHeaders) > 0 ||
		len(cfg.CustomIncludeBody) > 0 ||
		len(cfg.CustomExcludeBody) > 0

	if usePreset {
		if hasOverrides {
			return fmt.Errorf("%w: proxy_preset cannot be combined with apiurl, key, source, custom_include_headers, custom_include_body, or custom_exclude_body", ErrInvalidCustomAPI)
		}
		return nil
	}

	if _, err := NormalizeCustomSource(cfg.Source); err != nil {
		return err
	}
	if err := ValidateCustomURL(cfg.APIURL); err != nil {
		return err
	}
	if _, err := FilterCustomHeaders(cfg.CustomIncludeHeaders); err != nil {
		return err
	}
	return nil
}

// ValidateCustomURL verifies rawURL is an http:// or https:// URL that does not
// target cloud metadata hostnames or link-local/metadata IP ranges.
// Loopback and RFC1918 LAN addresses are permitted for local services (e.g. Ollama).
func ValidateCustomURL(rawURL string) error {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return fmt.Errorf("%w: apiurl is required", ErrInvalidCustomAPI)
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("%w: invalid apiurl: %v", ErrInvalidCustomAPI, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("%w: apiurl scheme must be http or https", ErrInvalidCustomAPI)
	}
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("%w: apiurl host is required", ErrInvalidCustomAPI)
	}
	if isBlockedMetadataHost(host) {
		return fmt.Errorf("%w: host %q is not allowed", ErrCustomAPIBlockedURL, host)
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if isBlockedMetadataAddr(addr) {
			return fmt.Errorf("%w: address %q is not allowed", ErrCustomAPIBlockedURL, addr)
		}
	}
	return nil
}

// FilterCustomHeaders validates custom HTTP headers and rejects Host,
// Content-Length, hop-by-hop headers, empty names, and CRLF/NUL characters.
func FilterCustomHeaders(headers map[string]string) (map[string]string, error) {
	if len(headers) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(headers))
	for rawKey, val := range headers {
		key := strings.TrimSpace(rawKey)
		if key == "" {
			return nil, fmt.Errorf("%w: custom header name must not be empty", ErrInvalidCustomAPI)
		}
		if strings.ContainsAny(key, "\r\n\x00") || strings.ContainsAny(val, "\r\n\x00") {
			return nil, fmt.Errorf("%w: custom header %q contains invalid control characters", ErrInvalidCustomAPI, key)
		}
		if _, forbidden := forbiddenCustomHeaders[strings.ToLower(key)]; forbidden {
			return nil, fmt.Errorf("%w: custom header %q is forbidden", ErrInvalidCustomAPI, key)
		}
		out[key] = val
	}
	return out, nil
}

var (
	sharedSafeCustomTransportOnce sync.Once
	sharedSafeCustomTransportVal  *http.Transport
)

func sharedSafeCustomTransport() *http.Transport {
	sharedSafeCustomTransportOnce.Do(func() {
		dialer := &net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}
		sharedSafeCustomTransportVal = &http.Transport{
			Proxy: nil,
			DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
				return safeDialContext(ctx, dialer, network, address)
			},
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          64,
			IdleConnTimeout:       60 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ExpectContinueTimeout: 1 * time.Second,
		}
	})
	return sharedSafeCustomTransportVal
}

// NewSafeCustomHTTPClient returns an http.Client for untrusted custom endpoints.
// It shares a single safe base transport across requests (disabling environment
// proxy lookup and validating every resolved IP against cloud metadata ranges
// before dialing the resolved IP directly to prevent DNS rebinding) and refuses
// all HTTP redirects.
func NewSafeCustomHTTPClient(timeout time.Duration) *http.Client {
	return newSafeCustomHTTPClient(timeout, sharedSafeCustomTransport())
}

func newSafeCustomHTTPClient(timeout time.Duration, transport http.RoundTripper) *http.Client {
	if transport == nil {
		transport = sharedSafeCustomTransport()
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return fmt.Errorf("%w: redirects are not allowed for custom API requests", ErrCustomAPIBlockedURL)
		},
	}
}

type baseURLRewriteRoundTripper struct {
	base      http.RoundTripper
	matchHost string
	target    *url.URL
}

func (rt *baseURLRewriteRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL == nil || !strings.EqualFold(req.URL.Host, rt.matchHost) {
		return rt.base.RoundTrip(req)
	}
	out := req.Clone(req.Context())
	out.URL.Scheme = rt.target.Scheme
	out.URL.Host = rt.target.Host
	out.Host = rt.target.Host
	targetPath := strings.TrimRight(rt.target.Path, "/")
	if targetPath != "" {
		suffixPath := out.URL.Path
		suffixRawPath := out.URL.EscapedPath()
		out.URL.Path = targetPath + suffixPath
		if rt.target.RawPath != "" || req.URL.RawPath != "" {
			out.URL.RawPath = strings.TrimRight(rt.target.EscapedPath(), "/") + suffixRawPath
		}
	}
	if rt.target.RawQuery != "" {
		if out.URL.RawQuery != "" {
			out.URL.RawQuery = rt.target.RawQuery + "&" + out.URL.RawQuery
		} else {
			out.URL.RawQuery = rt.target.RawQuery
		}
	}
	return rt.base.RoundTrip(out)
}

type bodyPatchRoundTripper struct {
	base    http.RoundTripper
	include map[string]any
	exclude []string
}

func (rt *bodyPatchRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body == nil || (len(rt.include) == 0 && len(rt.exclude) == 0) {
		return rt.base.RoundTrip(req)
	}
	if ct := strings.ToLower(strings.TrimSpace(req.Header.Get("Content-Type"))); ct != "" && !strings.Contains(ct, "json") {
		return rt.base.RoundTrip(req)
	}
	raw, err := io.ReadAll(req.Body)
	_ = req.Body.Close()
	if err != nil {
		return nil, err
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil || payload == nil {
		out := req.Clone(req.Context())
		out.Body = io.NopCloser(bytes.NewReader(raw))
		out.ContentLength = int64(len(raw))
		out.GetBody = func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(raw)), nil
		}
		return rt.base.RoundTrip(out)
	}
	for _, k := range rt.exclude {
		if trimmed := strings.TrimSpace(k); trimmed != "" {
			delete(payload, trimmed)
		}
	}
	for k, v := range rt.include {
		payload[k] = v
	}
	patched, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	out := req.Clone(req.Context())
	out.Body = io.NopCloser(bytes.NewReader(patched))
	out.ContentLength = int64(len(patched))
	out.Header.Del("Content-Length")
	out.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(patched)), nil
	}
	return rt.base.RoundTrip(out)
}

func cloneIncludeBody(src map[string]any) (map[string]any, error) {
	if len(src) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(src)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid custom_include_body: %v", ErrInvalidCustomAPI, err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("%w: invalid custom_include_body: %v", ErrInvalidCustomAPI, err)
	}
	return out, nil
}

func safeDialContext(ctx context.Context, dialer *net.Dialer, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid dial address: %v", ErrCustomAPIBlockedURL, err)
	}
	if isBlockedMetadataHost(host) {
		return nil, fmt.Errorf("%w: host %q is not allowed", ErrCustomAPIBlockedURL, host)
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if isBlockedMetadataAddr(addr) {
			return nil, fmt.Errorf("%w: address %q is not allowed", ErrCustomAPIBlockedURL, addr)
		}
		return dialer.DialContext(ctx, network, net.JoinHostPort(host, port))
	}

	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("%w: host %q did not resolve to any address", ErrCustomAPIBlockedURL, host)
	}
	for _, addr := range addrs {
		if isBlockedMetadataAddr(addr) {
			return nil, fmt.Errorf("%w: host %q resolved to blocked address %q", ErrCustomAPIBlockedURL, host, addr)
		}
	}

	// Dial the validated IP literal directly so a second DNS lookup cannot rebind.
	var lastErr error
	for _, addr := range addrs {
		conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(addr.String(), port))
		if dialErr == nil {
			return conn, nil
		}
		lastErr = dialErr
	}
	return nil, lastErr
}

func isBlockedMetadataHost(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	_, blocked := blockedMetadataHosts[h]
	return blocked
}

func isBlockedMetadataAddr(addr netip.Addr) bool {
	clean := addr.WithZone("").Unmap()
	for _, p := range blockedMetadataPrefixes {
		if p.Contains(clean) {
			return true
		}
	}
	return false
}

// BuildCustomTarget validates cfg and constructs a database-free Target mapped
// to AgenTavern's custom_openai_chat, custom_anthropic, or custom_gemini source.
func BuildCustomTarget(cfg CustomAPIConfig) (*Target, error) {
	if strings.TrimSpace(cfg.ProxyPreset) != "" {
		return nil, fmt.Errorf("%w: proxy_preset must be resolved from server store, not BuildCustomTarget", ErrInvalidCustomAPI)
	}
	if err := ValidateCustomAPI(cfg, false); err != nil {
		return nil, err
	}
	normSource, err := NormalizeCustomSource(cfg.Source)
	if err != nil {
		return nil, err
	}
	var targetSource string
	switch normSource {
	case "openai":
		targetSource = model.SourceCustomOpenAIChat
	case "anthropic":
		targetSource = model.SourceCustomAnthropic
	case "gemini":
		targetSource = model.SourceCustomGemini
	}
	t := &Target{
		Source:      targetSource,
		BaseURL:     strings.TrimRight(strings.TrimSpace(cfg.APIURL), "/"),
		Secrets:     model.ProviderSecrets{APIKey: cfg.Key},
		Model:       strings.TrimSpace(cfg.Model),
		Temperature: copyFloatPtr(cfg.Temperature),
		TopP:        copyFloatPtr(cfg.TopP),
	}
	if cfg.MaxTokens > 0 {
		maxTok := cfg.MaxTokens
		t.MaxOutputTokens = &maxTok
	}
	return t, nil
}

// BuildCustomLanguageModel builds a GoAI LanguageModel for cfg using the safe
// shared HTTP transport (no redirects, metadata ranges blocked) and explicit
// credentials/URL guards so goai never falls back to server environment variables
// (including OPENAI_BASE_URL, ANTHROPIC_BASE_URL, GOOGLE_GENERATIVE_AI_BASE_URL,
// or any API key env vars) even when key is empty or apiurl matches a default URL.
func BuildCustomLanguageModel(_ context.Context, cfg CustomAPIConfig) (provider.LanguageModel, map[string]any, error) {
	return buildCustomLanguageModel(cfg, sharedSafeCustomTransport())
}

func buildCustomLanguageModel(cfg CustomAPIConfig, baseTransport http.RoundTripper) (provider.LanguageModel, map[string]any, error) {
	if strings.TrimSpace(cfg.ProxyPreset) != "" {
		return nil, nil, fmt.Errorf("%w: proxy_preset must be resolved from server store, not BuildCustomLanguageModel", ErrInvalidCustomAPI)
	}
	if err := ValidateCustomAPI(cfg, false); err != nil {
		return nil, nil, err
	}
	normSource, err := NormalizeCustomSource(cfg.Source)
	if err != nil {
		return nil, nil, err
	}
	filteredHeaders, err := FilterCustomHeaders(cfg.CustomIncludeHeaders)
	if err != nil {
		return nil, nil, err
	}
	includeBody, err := cloneIncludeBody(cfg.CustomIncludeBody)
	if err != nil {
		return nil, nil, err
	}

	baseURL := strings.TrimRight(strings.TrimSpace(cfg.APIURL), "/")
	modelID := strings.TrimSpace(cfg.Model)
	if baseTransport == nil {
		baseTransport = sharedSafeCustomTransport()
	}
	transport := baseTransport

	switch normSource {
	case "openai":
		// Always route through compat.Chat so goai never resolves OPENAI_API_KEY
		// or OPENAI_BASE_URL (even when apiurl equals https://api.openai.com/v1).
		if len(includeBody) > 0 || len(cfg.CustomExcludeBody) > 0 {
			transport = &bodyPatchRoundTripper{
				base:    transport,
				include: includeBody,
				exclude: append([]string(nil), cfg.CustomExcludeBody...),
			}
		}
		httpClient := newSafeCustomHTTPClient(0, transport)
		opts := []compat.Option{
			compat.WithAPIKey(cfg.Key),
			compat.WithBaseURL(baseURL),
			compat.WithHTTPClient(httpClient),
		}
		if len(filteredHeaders) > 0 {
			opts = append(opts, compat.WithHeaders(filteredHeaders))
		}
		return compat.Chat(modelID, opts...), nil, nil

	case "anthropic":
		if len(includeBody) > 0 || len(cfg.CustomExcludeBody) > 0 {
			transport = &bodyPatchRoundTripper{
				base:    transport,
				include: includeBody,
				exclude: append([]string(nil), cfg.CustomExcludeBody...),
			}
		}
		httpClient := newSafeCustomHTTPClient(0, transport)
		opts := []anthropic.Option{
			anthropic.WithAPIKey(cfg.Key),
			anthropic.WithSkipEnvResolve(),
			anthropic.WithBaseURL(baseURL),
			anthropic.WithHTTPClient(httpClient),
		}
		if len(filteredHeaders) > 0 {
			opts = append(opts, anthropic.WithHeaders(filteredHeaders))
		}
		return anthropic.Chat(modelID, opts...), nil, nil

	case "gemini":
		targetURL, err := url.Parse(strings.TrimSpace(cfg.APIURL))
		if err != nil {
			return nil, nil, fmt.Errorf("%w: invalid apiurl: %v", ErrInvalidCustomAPI, err)
		}
		// Always pass a non-default sentinel URL to google.Chat so goai never
		// overrides it with GOOGLE_GENERATIVE_AI_BASE_URL, then rewrite back to
		// the caller's validated target URL inside the transport.
		transport = &baseURLRewriteRoundTripper{
			base:      transport,
			matchHost: safeGoogleBaseSentinelHost,
			target:    targetURL,
		}
		transport = &geminiThoughtSignatureTransport{base: transport}
		if len(includeBody) > 0 || len(cfg.CustomExcludeBody) > 0 {
			transport = &bodyPatchRoundTripper{
				base:    transport,
				include: includeBody,
				exclude: append([]string(nil), cfg.CustomExcludeBody...),
			}
		}
		httpClient := newSafeCustomHTTPClient(0, transport)
		opts := []google.Option{
			google.WithAPIKey(cfg.Key),
			google.WithBaseURL(safeGoogleBaseSentinel),
			google.WithHTTPClient(httpClient),
		}
		if len(filteredHeaders) > 0 {
			opts = append(opts, google.WithHeaders(filteredHeaders))
		}
		return google.Chat(modelID, opts...), nil, nil

	default:
		return nil, nil, fmt.Errorf("%w: unsupported custom_api source %q", ErrInvalidCustomAPI, normSource)
	}
}

// URLSecrets extracts sensitive substrings from rawURL (userinfo credentials and
// sensitive query parameter values) so callers can redact them from error messages.
func URLSecrets(rawURL string) []string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil
	}
	var out []string
	seen := make(map[string]struct{})
	add := func(v string) {
		if v == "" {
			return
		}
		if _, ok := seen[v]; ok {
			return
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	if u.User != nil {
		add(u.User.String())
		if pw, ok := u.User.Password(); ok && pw != "" {
			add(pw)
			add(url.QueryEscape(pw))
		} else if user := u.User.Username(); user != "" {
			add(user)
			add(url.QueryEscape(user))
		}
	}
	if u.RawQuery != "" {
		if vals, qErr := url.ParseQuery(u.RawQuery); qErr == nil {
			for k, list := range vals {
				if !isSensitiveQueryParam(k) {
					continue
				}
				for _, v := range list {
					add(v)
					add(url.QueryEscape(v))
				}
			}
		}
	}
	return out
}

func isSensitiveQueryParam(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "key", "api_key", "apikey", "api-key", "x-api-key", "x-goog-api-key",
		"token", "access_token", "id_token", "refresh_token",
		"auth", "authorization", "secret", "client_secret",
		"password", "passwd", "pwd", "sig", "signature":
		return true
	default:
		return false
	}
}

func joinModelsEndpoint(rawAPIURL string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(rawAPIURL))
	if err != nil {
		return "", err
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/models"
	if u.RawPath != "" {
		u.RawPath = strings.TrimRight(u.RawPath, "/") + "/models"
	}
	return u.String(), nil
}

// FetchCustomModelList queries GET {apiURL_path}/models (preserving any query string)
// using the safe shared custom HTTP transport (no redirects, metadata blocked,
// no environment credentials). It parses OpenAI { "data": [{ "id": ... }] } or
// { "models": [...] } payloads and redacts apiKey and URL secrets from all errors.
func FetchCustomModelList(ctx context.Context, apiURL, apiKey string) ([]string, error) {
	secrets := make([]string, 0, 4)
	if apiKey != "" {
		secrets = append(secrets, apiKey)
	}
	secrets = append(secrets, URLSecrets(apiURL)...)

	if err := ValidateCustomURL(apiURL); err != nil {
		return nil, sanitizeWithSentinel(err, secrets...)
	}
	endpoint, err := joinModelsEndpoint(apiURL)
	if err != nil {
		return nil, sanitizeWithSentinel(fmt.Errorf("%w: invalid apiurl: %v", ErrInvalidCustomAPI, err), secrets...)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, SanitizeError(fmt.Errorf("%w: %v", ErrInvalidCustomAPI, err), secrets...)
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}

	client := NewSafeCustomHTTPClient(defaultCustomModelListTimeout)
	resp, err := client.Do(req)
	if err != nil {
		return nil, SanitizeError(err, secrets...)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxCustomModelListBytes))
	if err != nil {
		return nil, SanitizeError(err, secrets...)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, SanitizeError(fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body))), secrets...)
	}

	return parseCustomModelList(body, secrets...)
}

func sanitizeWithSentinel(err error, secrets ...string) error {
	redacted := SanitizeString(err.Error(), secrets...)
	if redacted == err.Error() {
		return err
	}
	switch {
	case errors.Is(err, ErrCustomAPIBlockedURL):
		return fmt.Errorf("%w: %s", ErrCustomAPIBlockedURL, strings.TrimPrefix(redacted, ErrCustomAPIBlockedURL.Error()+": "))
	case errors.Is(err, ErrInvalidCustomAPI):
		return fmt.Errorf("%w: %s", ErrInvalidCustomAPI, strings.TrimPrefix(redacted, ErrInvalidCustomAPI.Error()+": "))
	default:
		return errors.New(redacted)
	}
}

func parseCustomModelList(body []byte, secrets ...string) ([]string, error) {
	var raw struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
		Models []json.RawMessage `json:"models"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, SanitizeError(fmt.Errorf("decode models response: %w", err), secrets...)
	}

	out := make([]string, 0, len(raw.Data)+len(raw.Models))
	seen := make(map[string]struct{}, len(raw.Data)+len(raw.Models))
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}

	for _, m := range raw.Data {
		add(m.ID)
	}
	for _, entry := range raw.Models {
		var s string
		if err := json.Unmarshal(entry, &s); err == nil {
			add(s)
			continue
		}
		var obj struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		if err := json.Unmarshal(entry, &obj); err == nil {
			if strings.TrimSpace(obj.ID) != "" {
				add(obj.ID)
			} else {
				add(strings.TrimPrefix(strings.TrimSpace(obj.Name), "models/"))
			}
		}
	}
	return out, nil
}
