package ddgs

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"
)

func TestHTMLToText(t *testing.T) {
	raw := `<!DOCTYPE html>
<html>
<head><title>Test Page Title</title></head>
<body>
  <nav>Menu Item 1 | Menu Item 2</nav>
  <header>Site Banner</header>
  <script>var secret = "ignore me";</script>
  <style>.hidden { display: none; }</style>
  <aside>Sidebar Noise</aside>
  <article>
    <h1>Main   Heading</h1>
    <p>First paragraph with <a href="https://example.com">a link</a> inside.</p>
    <h2>Details</h2>
    <ul>
      <li>Alpha item</li>
      <li>Beta   item</li>
    </ul>
    <table>
      <tr><th>Key</th><th>Value</th></tr>
      <tr><td>Faction</td><td>Rhodes Island</td></tr>
    </table>
    <noscript>Enable JS</noscript>
  </article>
  <footer>Copyright Notice</footer>
</body>
</html>`

	title, text, err := HTMLToText(strings.NewReader(raw))
	if err != nil {
		t.Fatalf("HTMLToText failed: %v", err)
	}
	if title != "Test Page Title" {
		t.Fatalf("title = %q, want %q", title, "Test Page Title")
	}

	for _, forbidden := range []string{"Menu Item", "Site Banner", "ignore me", "display: none", "Sidebar Noise", "Copyright Notice", "Enable JS", "https://example.com"} {
		if strings.Contains(text, forbidden) {
			t.Errorf("text unexpectedly contains %q:\n%s", forbidden, text)
		}
	}
	for _, wanted := range []string{
		"# Main Heading",
		"First paragraph with a link inside.",
		"## Details",
		"- Alpha item",
		"- Beta item",
		"Key | Value",
		"Faction | Rhodes Island",
	} {
		if !strings.Contains(text, wanted) {
			t.Errorf("text missing %q:\n%s", wanted, text)
		}
	}
}

func TestExtract(t *testing.T) {
	t.Run("gbk_encoding", func(t *testing.T) {
		utf8HTML := `<!DOCTYPE html><html><head><title>中文标题</title></head><body><main><p>明日方舟的阿米娅。</p></main></body></html>`
		gbkBytes, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(utf8HTML))
		if err != nil {
			t.Fatalf("encode gbk: %v", err)
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=gbk")
			_, _ = w.Write(gbkBytes)
		}))
		defer srv.Close()

		d := New(Options{})
		page, err := d.Extract(context.Background(), srv.URL, 0)
		if err != nil {
			t.Fatalf("Extract gbk failed: %v", err)
		}
		if page.Title != "中文标题" {
			t.Fatalf("Title = %q, want %q", page.Title, "中文标题")
		}
		if !strings.Contains(page.Text, "明日方舟的阿米娅。") {
			t.Fatalf("Text = %q, want substring %q", page.Text, "明日方舟的阿米娅。")
		}
	})

	t.Run("rejects_pdf", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/pdf")
			_, _ = w.Write([]byte("%PDF-1.7"))
		}))
		defer srv.Close()

		d := New(Options{})
		_, err := d.Extract(context.Background(), srv.URL, 0)
		if err == nil {
			t.Fatal("expected error for application/pdf, got nil")
		}
	})

	t.Run("caps_3mb_at_2mb", func(t *testing.T) {
		const threeMB = 3 << 20
		var buf bytes.Buffer
		buf.WriteString("<html><head><title>Big</title></head><body><p>START_MARK ")
		padding := bytes.Repeat([]byte("a"), threeMB)
		buf.Write(padding)
		buf.WriteString(" END_MARK</p></body></html>")
		payload := buf.Bytes()

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.Copy(w, bytes.NewReader(payload))
		}))
		defer srv.Close()

		d := New(Options{})
		page, err := d.Extract(context.Background(), srv.URL, 0)
		if err != nil {
			t.Fatalf("Extract 3MB failed: %v", err)
		}
		if !strings.Contains(page.Text, "START_MARK") {
			t.Fatal("expected START_MARK in extracted text")
		}
		if strings.Contains(page.Text, "END_MARK") {
			t.Fatal("did not expect END_MARK past 2MB cap")
		}
	})
}

func TestHTMLToTextMediaWiki(t *testing.T) {
	raw := `<!DOCTYPE html>
<html>
<head><title>阿米娅 - 萌娘百科</title></head>
<body>
  <header>顶部导航</header>
  <main>
    <div id="siteNotice">站点公告</div>
    <div id="mw-content-text">
      <div class="mw-parser-output">
        <div id="toc" class="toc">目录 1 简介</div>
        <h2>简介<span class="mw-editsection">[编辑]</span></h2>
        <p>阿米娅是罗德岛的公开领袖<sup class="reference"><a href="#cite_note-1">[1]</a></sup>。</p>
        <div class="mw-references-wrap"><ol><li>注释一</li></ol></div>
        <div class="navbox">导航模板内容</div>
      </div>
    </div>
  </main>
  <footer>底部版权</footer>
</body>
</html>`

	title, text, err := HTMLToText(strings.NewReader(raw))
	if err != nil {
		t.Fatalf("HTMLToText failed: %v", err)
	}
	if title != "阿米娅 - 萌娘百科" {
		t.Fatalf("title = %q, want %q", title, "阿米娅 - 萌娘百科")
	}
	for _, forbidden := range []string{"顶部导航", "站点公告", "目录 1 简介", "[编辑]", "[1]", "注释一", "导航模板内容", "底部版权"} {
		if strings.Contains(text, forbidden) {
			t.Errorf("text unexpectedly contains %q:\n%s", forbidden, text)
		}
	}
	for _, wanted := range []string{"## 简介", "阿米娅是罗德岛的公开领袖。"} {
		if !strings.Contains(text, wanted) {
			t.Errorf("text missing %q:\n%s", wanted, text)
		}
	}
}
