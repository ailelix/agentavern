package ejs

import (
	"errors"
	"testing"
	"time"
)

func TestTagsTrimmingAndEscaping(t *testing.T) {
	r, err := NewRenderer(Env{})
	if err != nil {
		t.Fatalf("NewRenderer: %v", err)
	}

	tpl := `A<%# ignored comment %>B<%%raw%%><% print("!", 42) %>`
	got, err := r.Render(tpl)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if got != "AB<%raw%>!42" {
		t.Fatalf("got %q, want %q", got, "AB<%raw%>!42")
	}

	escTpl := `<%= "<div class=\"x\" data-k='a&b'>" %>|<%- "<b>ok</b>" %>`
	gotEsc, err := r.Render(escTpl)
	if err != nil {
		t.Fatalf("Render escape: %v", err)
	}
	wantEsc := `&lt;div class=&quot;x&quot; data-k=&#39;a&amp;b&#39;&gt;|<b>ok</b>`
	if gotEsc != wantEsc {
		t.Fatalf("got %q, want %q", gotEsc, wantEsc)
	}

	trimTpl := "hello   \n  <%_ var x = 'world'; _%>   \n  <%= x -%>\n!"
	gotTrim, err := r.Render(trimTpl)
	if err != nil {
		t.Fatalf("Render trim: %v", err)
	}
	if gotTrim != "helloworld!" {
		t.Fatalf("got %q, want %q", gotTrim, "helloworld!")
	}
}

func TestGetvarAndLodash(t *testing.T) {
	env := Env{
		Message: map[string]any{
			"stat_data": map[string]any{
				"理": map[string]any{
					"好感度": []any{33, "角色对user的好感"},
				},
			},
		},
		Chat: map[string]any{
			"weather": "rainy",
		},
	}
	r, err := NewRenderer(env)
	if err != nil {
		t.Fatalf("NewRenderer: %v", err)
	}

	tpl := `<%- _.VERSION %>|<%- getvar("stat_data").理.好感度[0] %>|<%- getvar("stat_data.理.好感度")[1] %>|<%- _.get(getvar("stat_data"), "理.好感度[0]") %>|<%- getvar("weather") %>|<%- getvar("missing", {defaults: "none"}) %>`
	got, err := r.Render(tpl)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	want := "4.17.21|33|角色对user的好感|33|rainy|none"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestSetvarNotPersistentAndUndefinedError(t *testing.T) {
	origMsg := map[string]any{"score": 10}
	origChat := map[string]any{"mode": "story"}

	r1, err := NewRenderer(Env{Message: origMsg, Chat: origChat})
	if err != nil {
		t.Fatalf("NewRenderer 1: %v", err)
	}

	out, err := r1.Render(`<% setvar("score", 99); incvar("score", 1); decvar("score", 5); %><%= getvar("score") %>`)
	if err != nil {
		t.Fatalf("Render setvar: %v", err)
	}
	if out != "95" {
		t.Fatalf("expected 95 inside render, got %q", out)
	}
	if origMsg["score"] != 10 {
		t.Fatalf("original Go Message map was mutated: %+v", origMsg)
	}

	// Fresh renderer sees original unmutated values.
	r2, err := NewRenderer(Env{Message: origMsg, Chat: origChat})
	if err != nil {
		t.Fatalf("NewRenderer 2: %v", err)
	}
	out2, err := r2.Render(`<%= getvar("score") %>`)
	if err != nil {
		t.Fatalf("Render r2: %v", err)
	}
	if out2 != "10" {
		t.Fatalf("expected unpersisted original value 10, got %q", out2)
	}

	if _, err := r2.Render(`<%= noSuchFunction() %>`); err == nil {
		t.Fatalf("expected error for undefined function")
	}
}

func TestTimeoutInterruptAndOutputLimit(t *testing.T) {
	r, err := NewRenderer(Env{})
	if err != nil {
		t.Fatalf("NewRenderer: %v", err)
	}

	start := time.Now()
	_, err = r.Render(`<% while (true) {} %>`)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatalf("expected timeout error on infinite loop")
	}
	if elapsed > 2*time.Second {
		t.Fatalf("timeout interrupt took too long: %v", elapsed)
	}

	// Renderer remains usable after interrupt is cleared.
	okOut, err := r.Render(`<%= 1 + 2 %>`)
	if err != nil || okOut != "3" {
		t.Fatalf("renderer broken after timeout: out=%q err=%v", okOut, err)
	}

	// Output > 64KB fails with ErrOutputLimitExceeded.
	_, err = r.Render(`<% for (var i = 0; i < 7000; i++) { print("0123456789"); } %>`)
	if !errors.Is(err, ErrOutputLimitExceeded) {
		t.Fatalf("expected ErrOutputLimitExceeded, got %v", err)
	}
}
