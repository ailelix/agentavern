package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
)

const maxSSELineBytes = 1 << 20 // 1 MiB safety cap per SSE data line

type costCollectorKey struct{}

// CostCollector records per-request upstream costs in strict HTTP call order for a single Run.
type CostCollector struct {
	mu    sync.Mutex
	slots []*float64
}

func newCostCollector() *CostCollector {
	return &CostCollector{}
}

// WithCostCollector attaches c to ctx so OpenRouter transports can record per-step upstream costs.
func WithCostCollector(ctx context.Context, c *CostCollector) context.Context {
	if c == nil {
		return ctx
	}
	return context.WithValue(ctx, costCollectorKey{}, c)
}

// CostCollectorFromContext returns the CostCollector attached to ctx, or nil.
func CostCollectorFromContext(ctx context.Context) *CostCollector {
	if ctx == nil {
		return nil
	}
	c, _ := ctx.Value(costCollectorKey{}).(*CostCollector)
	return c
}

func (c *CostCollector) nextSlot() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	idx := len(c.slots)
	c.slots = append(c.slots, nil)
	return idx
}

func (c *CostCollector) setCost(slot int, cost float64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if slot < 0 || slot >= len(c.slots) {
		return
	}
	v := cost
	c.slots[slot] = &v
}

// CostAt returns a copy of the upstream USD cost recorded for slot (0-based), or nil if absent.
func (c *CostCollector) CostAt(slot int) *float64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	if slot < 0 || slot >= len(c.slots) || c.slots[slot] == nil {
		return nil
	}
	v := *c.slots[slot]
	return &v
}

func (c *CostCollector) allStepsCost(stepCount int) *float64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	if stepCount <= 0 || len(c.slots) < stepCount {
		return nil
	}
	var total float64
	for i := 0; i < stepCount; i++ {
		if c.slots[i] == nil {
			return nil
		}
		total += *c.slots[i]
	}
	return &total
}

type openRouterCostTransport struct {
	base http.RoundTripper
}

// NewOpenRouterCostTransport wraps base so OpenRouter SSE responses have usage.cost
// (and BYOK cost_details.upstream_inference_cost) recorded into the request context's
// CostCollector without buffering or delaying the stream.
func NewOpenRouterCostTransport(base http.RoundTripper) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	return &openRouterCostTransport{base: base}
}

func newOpenRouterHTTPClient() *http.Client {
	return &http.Client{
		Transport: NewOpenRouterCostTransport(http.DefaultTransport),
	}
}

func (t *openRouterCostTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	collector := CostCollectorFromContext(req.Context())
	resp, err := base.RoundTrip(req)
	if err != nil || collector == nil || resp == nil || resp.Body == nil {
		return resp, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp, nil
	}
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "text/event-stream") {
		slot := collector.nextSlot()
		resp.Body = &sseCostBody{
			inner:     resp.Body,
			collector: collector,
			slot:      slot,
		}
		return resp, nil
	}
	if strings.Contains(ct, "application/json") {
		slot := collector.nextSlot()
		resp.Body = &jsonCostBody{
			inner:     resp.Body,
			collector: collector,
			slot:      slot,
		}
		return resp, nil
	}
	return resp, nil
}

// sseCostBody passes every Read directly through to inner with zero buffering delay,
// inspecting complete SSE data lines for usage.cost as bytes flow past.
type sseCostBody struct {
	inner     io.ReadCloser
	collector *CostCollector
	slot      int
	buf       []byte
	overflow  bool
}

func (b *sseCostBody) Read(p []byte) (int, error) {
	n, err := b.inner.Read(p)
	if n > 0 {
		b.feed(p[:n])
	}
	if err == io.EOF {
		b.flush()
	}
	return n, err
}

func (b *sseCostBody) Close() error {
	b.flush()
	return b.inner.Close()
}

func (b *sseCostBody) feed(chunk []byte) {
	for len(chunk) > 0 {
		nl := bytes.IndexByte(chunk, '\n')
		if nl < 0 {
			b.appendLineBytes(chunk)
			return
		}
		b.appendLineBytes(chunk[:nl])
		b.flush()
		chunk = chunk[nl+1:]
	}
}

func (b *sseCostBody) appendLineBytes(part []byte) {
	if b.overflow {
		return
	}
	if len(b.buf)+len(part) > maxSSELineBytes {
		b.buf = b.buf[:0]
		b.overflow = true
		return
	}
	b.buf = append(b.buf, part...)
}

func (b *sseCostBody) flush() {
	if b.overflow {
		b.overflow = false
		b.buf = b.buf[:0]
		return
	}
	if len(b.buf) == 0 {
		return
	}
	line := bytes.TrimSpace(b.buf)
	b.buf = b.buf[:0]
	if !bytes.HasPrefix(line, []byte("data:")) {
		return
	}
	payload := bytes.TrimSpace(line[len("data:"):])
	if len(payload) == 0 || bytes.Equal(payload, []byte("[DONE]")) {
		return
	}
	if cost, ok := extractOpenRouterCost(payload); ok {
		b.collector.setCost(b.slot, cost)
	}
}

// jsonCostBody sniffs usage.cost from a non-streaming JSON body without delaying reads.
type jsonCostBody struct {
	inner     io.ReadCloser
	collector *CostCollector
	slot      int
	buf       []byte
	overflow  bool
	parsed    bool
}

func (b *jsonCostBody) Read(p []byte) (int, error) {
	n, err := b.inner.Read(p)
	if n > 0 && !b.overflow {
		if len(b.buf)+n > maxSSELineBytes {
			b.buf = nil
			b.overflow = true
		} else {
			b.buf = append(b.buf, p[:n]...)
		}
	}
	if err == io.EOF {
		b.parseOnce()
	}
	return n, err
}

func (b *jsonCostBody) Close() error {
	b.parseOnce()
	return b.inner.Close()
}

func (b *jsonCostBody) parseOnce() {
	if b.parsed || b.overflow || len(b.buf) == 0 {
		return
	}
	b.parsed = true
	if cost, ok := extractOpenRouterCost(b.buf); ok {
		b.collector.setCost(b.slot, cost)
	}
	b.buf = nil
}

// extractOpenRouterCost parses usage.cost (plus BYOK usage.cost_details.upstream_inference_cost)
// from a JSON payload. Returns (cost, true) only when at least one cost field is present.
func extractOpenRouterCost(payload []byte) (float64, bool) {
	if !bytes.Contains(payload, []byte(`"usage"`)) || !bytes.Contains(payload, []byte(`"cost"`)) {
		return 0, false
	}
	var doc struct {
		Usage *struct {
			Cost        *float64 `json:"cost"`
			CostDetails *struct {
				UpstreamInferenceCost *float64 `json:"upstream_inference_cost"`
			} `json:"cost_details"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(payload, &doc); err != nil || doc.Usage == nil {
		return 0, false
	}
	hasCost := false
	total := 0.0
	if doc.Usage.Cost != nil {
		total += *doc.Usage.Cost
		hasCost = true
	}
	if doc.Usage.CostDetails != nil && doc.Usage.CostDetails.UpstreamInferenceCost != nil {
		total += *doc.Usage.CostDetails.UpstreamInferenceCost
		hasCost = true
	}
	if !hasCost {
		return 0, false
	}
	return total, true
}
