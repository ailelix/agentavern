package ddgs

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestEngineParsers(t *testing.T) {
	tests := []struct {
		name string
		file string
		want []Result
	}{
		{
			name: "duckduckgo",
			file: "duckduckgo.html",
			want: []Result{
				{Title: "Amiya Profile", Href: "https://example.com/ami", Body: "Leader of Rhodes Island.", Engine: "duckduckgo"},
				{Title: "Amiya - Wiki", Href: "https://arknights.wiki.gg/wiki/Amiya", Body: "Five-star Caster operator.", Engine: "duckduckgo"},
			},
		},
		{
			name: "brave",
			file: "brave.html",
			want: []Result{
				{Title: "Brave Result One", Href: "https://example.com/brave-1", Body: "First brave snippet text.", Engine: "brave"},
				{Title: "Brave Cite Target", Href: "https://arknights.wiki.gg/wiki/Amiya", Body: "Uses real target URL from cite.", Engine: "brave"},
				{Title: "Brave Relative Fallback", Href: "https://search.brave.com/go/v1/token-truncated", Body: "Falls back to absolute redirect URL.", Engine: "brave"},
			},
		},
		{
			name: "mojeek",
			file: "mojeek.html",
			want: []Result{
				{Title: "Mojeek One", Href: "https://example.com/mojeek-1", Body: "Snippet from Mojeek one.", Engine: "mojeek"},
				{Title: "Mojeek Two", Href: "https://example.com/mojeek-2", Body: "Snippet from Mojeek two.", Engine: "mojeek"},
			},
		},
		{
			name: "yahoo",
			file: "yahoo.html",
			want: []Result{
				{Title: "Yahoo One", Href: "https://example.com/yahoo-1?a=1", Body: "First yahoo snippet.", Engine: "yahoo"},
				{Title: "Yahoo Two", Href: "https://example.com/yahoo-2", Body: "Second yahoo snippet.", Engine: "yahoo"},
			},
		},
		{
			name: "startpage",
			file: "startpage.html",
			want: []Result{
				{Title: "Startpage One", Href: "https://example.com/sp-1", Body: "First startpage snippet.", Engine: "startpage"},
				{Title: "Startpage Two", Href: "https://example.com/sp-2", Body: "Second startpage snippet.", Engine: "startpage"},
			},
		},
	}

	byName := make(map[string]Engine)
	for _, e := range DefaultEngines() {
		byName[e.Name()] = e
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join("testdata", tc.file))
			if err != nil {
				t.Fatalf("read testdata: %v", err)
			}
			eng := byName[tc.name]
			xe, ok := eng.(*xpathEngine)
			if !ok {
				t.Fatalf("engine %q is not *xpathEngine", tc.name)
			}
			got, err := xe.parseHTML(string(raw))
			if err != nil {
				t.Fatalf("parseHTML: %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got:\n%+v\nwant:\n%+v", got, tc.want)
			}
		})
	}

	t.Run("wikipedia", func(t *testing.T) {
		raw, err := os.ReadFile(filepath.Join("testdata", "wikipedia.json"))
		if err != nil {
			t.Fatalf("read testdata: %v", err)
		}
		got, err := parseWikipediaOpenSearch(raw)
		if err != nil {
			t.Fatalf("parseWikipediaOpenSearch: %v", err)
		}
		want := []Result{
			{
				Title:  "Arknights",
				Href:   "https://en.wikipedia.org/wiki/Arknights",
				Body:   "Tower defense mobile game developed by Hypergryph.",
				Engine: "wikipedia",
			},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got:\n%+v\nwant:\n%+v", got, want)
		}
	})
}

func TestResolveRelativeAndFilterNonHTTP(t *testing.T) {
	eng := &xpathEngine{
		name:       "generic",
		searchURL:  "https://example.org/search",
		itemsXPath: "//div[@class='item']",
		elementsXPath: map[string]string{
			"title": ".//a//text()",
			"href":  ".//a/@href",
		},
	}
	raw := `<html><body>
		<div class="item"><a href="/page/1">Rel</a></div>
		<div class="item"><a href="javascript:alert(1)">JS</a></div>
		<div class="item"><a href="mailto:test@example.org">Mail</a></div>
		<div class="item"><a href="https://other.example/2">Abs</a></div>
	</body></html>`
	got, err := eng.parseHTML(raw)
	if err != nil {
		t.Fatalf("parseHTML: %v", err)
	}
	want := []Result{
		{Title: "Rel", Href: "https://example.org/page/1", Engine: "generic"},
		{Title: "Abs", Href: "https://other.example/2", Engine: "generic"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got:\n%+v\nwant:\n%+v", got, want)
	}
}
