package ddgs

import (
	"context"
	"errors"
	"net/http"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

type fakeEngine struct {
	name     string
	provider string
	priority float64
	calls    atomic.Int32
	results  []Result
	err      error
}

func (f *fakeEngine) Name() string      { return f.name }
func (f *fakeEngine) Provider() string  { return f.provider }
func (f *fakeEngine) Priority() float64 { return f.priority }
func (f *fakeEngine) Search(ctx context.Context, c *http.Client, q Query) ([]Result, error) {
	f.calls.Add(1)
	if f.err != nil {
		return nil, f.err
	}
	out := make([]Result, len(f.results))
	copy(out, f.results)
	return out, nil
}

func TestTextAggregates(t *testing.T) {
	t.Run("dedup_and_cooldown", func(t *testing.T) {
		e1 := &fakeEngine{
			name:     "good1",
			provider: "p1",
			priority: 1,
			results: []Result{
				{Title: "First", Href: "https://example.com/1", Body: "alpha match"},
				{Title: "Dup", Href: "https://example.com/dup", Body: "alpha match"},
			},
		}
		e2 := &fakeEngine{
			name:     "good2",
			provider: "p2",
			priority: 1,
			results: []Result{
				{Title: "Dup 2", Href: "https://example.com/dup", Body: "alpha match"},
				{Title: "Third", Href: "https://example.com/3", Body: "alpha match"},
			},
		}
		bad := &fakeEngine{
			name:     "bad",
			provider: "p3",
			priority: 2,
			err:      errors.New("boom 403"),
		}

		d := New(Options{
			Cooldown: 5 * time.Minute,
			Engines:  []Engine{e1, e2, bad},
		})

		got, err := d.Text(context.Background(), "alpha", TextOptions{MaxResults: 10})
		if err != nil {
			t.Fatalf("Text failed: %v", err)
		}
		if len(got) != 3 {
			t.Fatalf("got %d results (%+v), want 3 deduplicated", len(got), got)
		}
		if bad.calls.Load() != 1 {
			t.Fatalf("bad engine calls = %d, want 1", bad.calls.Load())
		}

		// Second call should skip bad engine because it is in cooldown.
		got2, err := d.Text(context.Background(), "alpha", TextOptions{MaxResults: 10})
		if err != nil {
			t.Fatalf("second Text failed: %v", err)
		}
		if len(got2) != 3 {
			t.Fatalf("second got %d results, want 3", len(got2))
		}
		if bad.calls.Load() != 1 {
			t.Fatalf("bad engine called again during cooldown: calls = %d, want 1", bad.calls.Load())
		}
	})

	t.Run("all_fail_returns_ErrNoResults", func(t *testing.T) {
		sentinel := errors.New("upstream down")
		e1 := &fakeEngine{name: "f1", provider: "p1", priority: 1, err: sentinel}
		e2 := &fakeEngine{name: "f2", provider: "p2", priority: 1, err: sentinel}
		d := New(Options{Engines: []Engine{e1, e2}})

		_, err := d.Text(context.Background(), "alpha", TextOptions{MaxResults: 5})
		if !errors.Is(err, ErrNoResults) {
			t.Fatalf("err = %v, want errors.Is(_, ErrNoResults)", err)
		}
		if !errors.Is(err, sentinel) {
			t.Fatalf("err = %v, want wrapped sentinel %v", err, sentinel)
		}
	})
}

func TestRank(t *testing.T) {
	docs := []Result{
		{Title: "Category:Wikimedia Commons", Href: "https://commons.wikimedia.org/wiki/Category:X", Body: "Arknights"},
		{Title: "Random Page", Href: "https://example.com/none", Body: "unrelated text"},
		{Title: "Other", Href: "https://example.com/body", Body: "Amiya operator guide"},
		{Title: "Amiya Build", Href: "https://example.com/title", Body: "caster stats"},
		{Title: "Amiya", Href: "https://example.com/both", Body: "Amiya skills"},
		{Title: "Arknights", Href: "https://en.wikipedia.org/wiki/Arknights", Body: "mobile game"},
	}
	ranked := rankResults(docs, "Arknights Amiya")
	if len(ranked) != 5 {
		t.Fatalf("len(ranked) = %d, want 5 (category page skipped)", len(ranked))
	}
	wantOrder := []string{
		"https://en.wikipedia.org/wiki/Arknights",
		"https://example.com/both",
		"https://example.com/title",
		"https://example.com/body",
		"https://example.com/none",
	}
	for i, want := range wantOrder {
		if ranked[i].Href != want {
			t.Fatalf("ranked[%d].Href = %q, want %q (all: %+v)", i, ranked[i].Href, want, ranked)
		}
	}

	cjkDocs := []Result{
		{Title: "普通网页", Href: "https://example.com/cjk-none", Body: "没有关键词"},
		{Title: "明日方舟阿米娅资料", Href: "https://example.com/cjk-title", Body: "其他内容"},
		{Title: "游戏介绍", Href: "https://example.com/cjk-body", Body: "包含阿米娅和明日方舟"},
	}
	cjkRanked := rankResults(cjkDocs, "明日方舟 阿米娅")
	if cjkRanked[0].Href != "https://example.com/cjk-title" {
		t.Fatalf("CJK ranked[0] = %q, want title hit first (%+v)", cjkRanked[0].Href, cjkRanked)
	}
	if cjkRanked[1].Href != "https://example.com/cjk-body" {
		t.Fatalf("CJK ranked[1] = %q, want body hit second (%+v)", cjkRanked[1].Href, cjkRanked)
	}
}

func TestLiveText(t *testing.T) {
	if os.Getenv("AGENTAVERN_LIVE") != "1" {
		t.Skip("set AGENTAVERN_LIVE=1 to run live tests")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	d := New(Options{Client: ClientOptions{Timeout: 10 * time.Second, Impersonate: true}})
	var anyOK bool
	for _, eng := range DefaultEngines() {
		res, err := d.Text(ctx, "Arknights Amiya", TextOptions{MaxResults: 5, Backend: eng.Name()})
		if err != nil {
			t.Logf("[FAIL] engine=%s err=%v", eng.Name(), err)
			continue
		}
		anyOK = true
		t.Logf("[OK] engine=%s count=%d first=%q (%s)", eng.Name(), len(res), res[0].Title, res[0].Href)
	}
	if !anyOK {
		t.Fatal("all live search engines failed")
	}

	time.Sleep(1200 * time.Millisecond)
	res, err := d.Text(ctx, "Arknights Amiya", TextOptions{MaxResults: 5})
	if err != nil {
		t.Fatalf("auto Text failed: %v", err)
	}
	if len(res) < 1 {
		t.Fatal("expected at least 1 result from auto Text")
	}
	t.Logf("[OK] auto count=%d first=%q (%s)", len(res), res[0].Title, res[0].Href)
}
