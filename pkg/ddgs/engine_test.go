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
				{Title: "Brave Result Two", Href: "https://example.com/brave-2", Body: "Second brave snippet text.", Engine: "brave"},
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
