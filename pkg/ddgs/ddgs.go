// Ported from github.com/deedy5/ddgs (MIT License, Copyright (c) deedy5).
package ddgs

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	defaultCooldown   = 5 * time.Minute
	defaultMaxResults = 10
)

// ErrNoResults is returned when all engines fail or produce no results.
var ErrNoResults = errors.New("ddgs: no results")

// Options configures a DDGS client.
type Options struct {
	Client   ClientOptions
	Cooldown time.Duration // engine cooldown after failure; default 5 minutes
	Engines  []Engine      // defaults to DefaultEngines()
}

// TextOptions configures a single Text search call.
type TextOptions struct {
	Region     string
	TimeLimit  string
	MaxResults int    // default 10
	Backend    string // "auto" (default) or comma-separated engine names
}

// DDGS aggregates results from multiple search engines and fetches web pages.
type DDGS struct {
	client   *http.Client
	engines  []Engine
	cooldown time.Duration

	mu            sync.Mutex
	cooldownUntil map[string]time.Time
}

// New constructs a DDGS instance.
func New(opts Options) *DDGS {
	cooldown := opts.Cooldown
	if cooldown <= 0 {
		cooldown = defaultCooldown
	}
	engines := opts.Engines
	if len(engines) == 0 {
		engines = DefaultEngines()
	} else {
		copied := make([]Engine, len(engines))
		copy(copied, engines)
		engines = copied
	}
	return &DDGS{
		client:        NewHTTPClient(opts.Client),
		engines:       engines,
		cooldown:      cooldown,
		cooldownUntil: make(map[string]time.Time),
	}
}

// Text performs a metasearch across configured engines, deduplicates, and ranks results.
func (d *DDGS) Text(ctx context.Context, query string, o TextOptions) ([]Result, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, errors.New("ddgs: query is required")
	}
	if o.Region == "" {
		o.Region = "wt-wt"
	}
	if o.MaxResults <= 0 {
		o.MaxResults = defaultMaxResults
	}

	candidates := d.selectEngines(o.Backend)
	if len(candidates) == 0 {
		return nil, ErrNoResults
	}

	providers := make(map[string]struct{}, len(candidates))
	for _, e := range candidates {
		providers[e.Provider()] = struct{}{}
	}
	maxWorkers := min(len(providers), int(math.Ceil(float64(o.MaxResults)/10.0))+1)
	if maxWorkers < 1 {
		maxWorkers = 1
	}

	seenProviders := make(map[string]struct{})
	seenHref := make(map[string]struct{})
	var aggregated []Result
	var lastErr error

	q := Query{
		Text:      query,
		Region:    o.Region,
		TimeLimit: o.TimeLimit,
		Page:      1,
	}

	type engineOutcome struct {
		engine  Engine
		results []Result
		err     error
	}

	remaining := append([]Engine(nil), candidates...)
	for len(remaining) > 0 && len(aggregated) < o.MaxResults {
		var batch []Engine
		var deferred []Engine
		batchProviders := make(map[string]struct{})
		for _, eng := range remaining {
			prov := eng.Provider()
			if _, ok := seenProviders[prov]; ok {
				continue
			}
			if _, ok := batchProviders[prov]; ok || len(batch) >= maxWorkers {
				deferred = append(deferred, eng)
				continue
			}
			batchProviders[prov] = struct{}{}
			batch = append(batch, eng)
		}
		remaining = deferred
		if len(batch) == 0 {
			break
		}

		outcomes := make([]engineOutcome, len(batch))
		var wg sync.WaitGroup
		for idx, eng := range batch {
			wg.Add(1)
			go func(idx int, eng Engine) {
				defer wg.Done()
				res, err := eng.Search(ctx, d.client, q)
				outcomes[idx] = engineOutcome{engine: eng, results: res, err: err}
			}(idx, eng)
		}
		wg.Wait()

		for _, out := range outcomes {
			if out.err != nil {
				lastErr = out.err
				d.markCooldown(out.engine.Name())
				continue
			}
			if len(out.results) == 0 {
				d.markCooldown(out.engine.Name())
				continue
			}
			seenProviders[out.engine.Provider()] = struct{}{}
			for _, r := range out.results {
				if r.Href == "" {
					continue
				}
				if _, dup := seenHref[r.Href]; dup {
					continue
				}
				seenHref[r.Href] = struct{}{}
				if r.Engine == "" {
					r.Engine = out.engine.Name()
				}
				aggregated = append(aggregated, r)
			}
		}
	}

	ranked := rankResults(aggregated, query)
	if len(ranked) == 0 {
		if lastErr != nil {
			return nil, fmt.Errorf("%w: %w", ErrNoResults, lastErr)
		}
		return nil, ErrNoResults
	}
	if len(ranked) > o.MaxResults {
		ranked = ranked[:o.MaxResults]
	}
	return ranked, nil
}

func (d *DDGS) selectEngines(backend string) []Engine {
	now := time.Now()
	d.mu.Lock()
	active := make([]Engine, 0, len(d.engines))
	for _, e := range d.engines {
		if until, ok := d.cooldownUntil[e.Name()]; ok && now.Before(until) {
			continue
		}
		active = append(active, e)
	}
	d.mu.Unlock()

	backend = strings.TrimSpace(backend)
	if backend == "" || strings.EqualFold(backend, "auto") {
		rand.Shuffle(len(active), func(i, j int) {
			active[i], active[j] = active[j], active[i]
		})
		// Move wikipedia to the front before stable priority sort.
		for i, e := range active {
			if e.Name() == "wikipedia" && i > 0 {
				active[0], active[i] = active[i], active[0]
				break
			}
		}
		sort.SliceStable(active, func(i, j int) bool {
			return active[i].Priority() > active[j].Priority()
		})
		return active
	}

	byName := make(map[string]Engine, len(active))
	for _, e := range active {
		byName[strings.ToLower(e.Name())] = e
	}
	var chosen []Engine
	seen := make(map[string]struct{})
	for _, part := range strings.Split(backend, ",") {
		name := strings.ToLower(strings.TrimSpace(part))
		if name == "" {
			continue
		}
		if _, dup := seen[name]; dup {
			continue
		}
		if e, ok := byName[name]; ok {
			seen[name] = struct{}{}
			chosen = append(chosen, e)
		}
	}
	sort.SliceStable(chosen, func(i, j int) bool {
		return chosen[i].Priority() > chosen[j].Priority()
	})
	return chosen
}

func (d *DDGS) markCooldown(name string) {
	d.mu.Lock()
	d.cooldownUntil[name] = time.Now().Add(d.cooldown)
	d.mu.Unlock()
}
