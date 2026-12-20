package ddgs

import (
	"context"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

const defaultMaxExtractBytes = 2 << 20 // 2 MB

// Page holds extracted readable text for a fetched URL.
type Page struct {
	URL   string
	Title string
	Text  string // markdown-style plain text
}

var skipTags = map[string]bool{
	"script":   true,
	"style":    true,
	"noscript": true,
	"nav":      true,
	"header":   true,
	"footer":   true,
	"aside":    true,
	"form":     true,
	"iframe":   true,
	"svg":      true,
}

// HTMLToText converts HTML into readable markdown-style plain text.
// It removes boilerplate elements and narrows to <article> or <main> when present.
func HTMLToText(r io.Reader) (title, text string, err error) {
	doc, err := html.Parse(r)
	if err != nil {
		return "", "", err
	}

	title = findTitle(doc)
	root := pickMainRoot(doc)

	var b strings.Builder
	renderNode(&b, root)
	return title, normalizeOutput(b.String()), nil
}

// Extract downloads rawURL and extracts readable text.
// It only accepts text/html, text/plain, and application/xhtml+xml, reads at most
// maxBytes (default 2 MB when <= 0), and transcodes charsets via html/charset.
func (d *DDGS) Extract(ctx context.Context, rawURL string, maxBytes int) (Page, error) {
	if maxBytes <= 0 {
		maxBytes = defaultMaxExtractBytes
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return Page{}, err
	}
	for k, vs := range BrowserHeaders() {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}

	resp, err := d.client.Do(req)
	if err != nil {
		return Page{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return Page{}, fmt.Errorf("ddgs: fetch %s: HTTP %d", rawURL, resp.StatusCode)
	}

	contentType := resp.Header.Get("Content-Type")
	mediaType, _, parseErr := mime.ParseMediaType(contentType)
	if parseErr != nil {
		mediaType = strings.TrimSpace(strings.Split(contentType, ";")[0])
	}
	mediaType = strings.ToLower(mediaType)
	switch mediaType {
	case "text/html", "text/plain", "application/xhtml+xml":
	default:
		return Page{}, fmt.Errorf("ddgs: unsupported content type %q", contentType)
	}

	limited := io.LimitReader(resp.Body, int64(maxBytes))
	decoded, err := charset.NewReader(limited, contentType)
	if err != nil {
		return Page{}, err
	}

	finalURL := rawURL
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}

	if mediaType == "text/plain" {
		raw, err := io.ReadAll(decoded)
		if err != nil {
			return Page{}, err
		}
		return Page{
			URL:  finalURL,
			Text: strings.TrimSpace(string(raw)),
		}, nil
	}

	title, text, err := HTMLToText(decoded)
	if err != nil {
		return Page{}, err
	}
	return Page{
		URL:   finalURL,
		Title: title,
		Text:  text,
	}, nil
}

func findTitle(root *html.Node) string {
	var title string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if title != "" {
			return
		}
		if n.Type == html.ElementNode && n.Data == "title" {
			title = collapseInline(collectText(n))
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return title
}

func pickMainRoot(doc *html.Node) *html.Node {
	var articles, mains, bodies []*html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			if skipTags[n.Data] {
				return
			}
			switch n.Data {
			case "article":
				articles = append(articles, n)
			case "main":
				mains = append(mains, n)
			case "body":
				bodies = append(bodies, n)
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)

	if len(articles) == 1 {
		return articles[0]
	}
	if len(mains) > 0 {
		return mains[0]
	}
	if len(articles) > 0 {
		return articles[0]
	}
	if len(bodies) > 0 {
		return bodies[0]
	}
	return doc
}

func renderNode(b *strings.Builder, n *html.Node) {
	if n == nil {
		return
	}
	if n.Type == html.TextNode {
		t := collapseInline(n.Data)
		if t != "" {
			writeInline(b, t)
		}
		return
	}
	if n.Type != html.ElementNode {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			renderNode(b, c)
		}
		return
	}

	if skipTags[n.Data] {
		return
	}

	switch n.Data {
	case "h1", "h2", "h3", "h4", "h5", "h6":
		level := int(n.Data[1] - '0')
		txt := collapseInline(collectText(n))
		if txt != "" {
			ensureBlankLine(b)
			b.WriteString(strings.Repeat("#", level))
			b.WriteByte(' ')
			b.WriteString(txt)
			b.WriteString("\n\n")
		}
		return
	case "p", "blockquote":
		txt := renderInlineChildren(n)
		if txt != "" {
			ensureBlankLine(b)
			b.WriteString(txt)
			b.WriteString("\n\n")
		}
		return
	case "pre":
		txt := strings.TrimSpace(collectRawText(n))
		if txt != "" {
			ensureBlankLine(b)
			b.WriteString(txt)
			b.WriteString("\n\n")
		}
		return
	case "li":
		txt := renderInlineChildren(n)
		if txt != "" {
			ensureNewline(b)
			b.WriteString("- ")
			b.WriteString(txt)
			b.WriteByte('\n')
		}
		return
	case "ul", "ol":
		ensureBlankLine(b)
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			renderNode(b, c)
		}
		ensureBlankLine(b)
		return
	case "tr":
		var cells []string
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == html.ElementNode && (c.Data == "td" || c.Data == "th") {
				cell := collapseInline(collectText(c))
				cells = append(cells, cell)
			}
		}
		if len(cells) > 0 {
			ensureNewline(b)
			b.WriteString(strings.Join(cells, " | "))
			b.WriteByte('\n')
		}
		return
	case "table":
		ensureBlankLine(b)
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			renderNode(b, c)
		}
		ensureBlankLine(b)
		return
	case "br":
		ensureNewline(b)
		return
	case "div", "section", "article", "main", "tbody", "thead", "tfoot":
		ensureNewline(b)
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			renderNode(b, c)
		}
		ensureNewline(b)
		return
	default:
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			renderNode(b, c)
		}
	}
}

func renderInlineChildren(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(cur *html.Node) {
		if cur.Type == html.TextNode {
			b.WriteString(cur.Data)
			return
		}
		if cur.Type != html.ElementNode {
			return
		}
		if skipTags[cur.Data] {
			return
		}
		if cur.Data == "br" {
			b.WriteByte('\n')
			return
		}
		for c := cur.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		walk(c)
	}
	return normalizeParagraph(b.String())
}

func collectText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(cur *html.Node) {
		if cur.Type == html.TextNode {
			b.WriteString(cur.Data)
			return
		}
		if cur.Type != html.ElementNode || skipTags[cur.Data] {
			return
		}
		for c := cur.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

func collectRawText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(cur *html.Node) {
		if cur.Type == html.TextNode {
			b.WriteString(cur.Data)
			return
		}
		if cur.Type != html.ElementNode || skipTags[cur.Data] {
			return
		}
		for c := cur.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

func collapseInline(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func normalizeParagraph(s string) string {
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		c := collapseInline(line)
		if c != "" {
			out = append(out, c)
		}
	}
	return strings.Join(out, "\n")
}

func writeInline(b *strings.Builder, s string) {
	if b.Len() > 0 {
		last := b.String()[b.Len()-1]
		if last != '\n' && last != ' ' {
			b.WriteByte(' ')
		}
	}
	b.WriteString(s)
}

func ensureNewline(b *strings.Builder) {
	if b.Len() == 0 {
		return
	}
	if b.String()[b.Len()-1] != '\n' {
		b.WriteByte('\n')
	}
}

func ensureBlankLine(b *strings.Builder) {
	if b.Len() == 0 {
		return
	}
	s := b.String()
	if strings.HasSuffix(s, "\n\n") {
		return
	}
	if strings.HasSuffix(s, "\n") {
		b.WriteByte('\n')
		return
	}
	b.WriteString("\n\n")
}

func normalizeOutput(s string) string {
	rawLines := strings.Split(s, "\n")
	var out []string
	blank := false
	for _, line := range rawLines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			if len(out) > 0 && !blank {
				out = append(out, "")
				blank = true
			}
			continue
		}
		out = append(out, trimmed)
		blank = false
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}
