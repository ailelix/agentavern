/**
 * Escapes all HTML-significant characters so raw user or model text can never
 * inject elements, attributes, or event handlers when rendered into HTML.
 *
 * Security invariant: `renderMarkdown` MUST escape the entire input string
 * before introducing any trusted formatting tags (`<p>`, `<br>`, `<strong>`,
 * `<em>`, `<code>`, `<blockquote>`).
 */
export function escapeHtml(raw: string): string {
	return raw
		.replace(/&/g, '&amp;')
		.replace(/</g, '&lt;')
		.replace(/>/g, '&gt;')
		.replace(/"/g, '&quot;')
		.replace(/'/g, '&#39;');
}

function formatInlineEscaped(escapedLine: string): string {
	// Protect inline code spans first so `*` / `**` inside backticks stay literal.
	const codeTokens: string[] = [];
	const withPlaceholders = escapedLine.replace(/`([^`\n]+)`/g, (_m, inner: string) => {
		const idx = codeTokens.length;
		codeTokens.push(`<code>${inner}</code>`);
		return `\u0000CODE${idx}\u0000`;
	});

	const formatted = withPlaceholders
		.replace(/\*\*([^*\n]+?)\*\*/g, '<strong>$1</strong>')
		.replace(/\*([^*\n]+?)\*/g, '<em>$1</em>');

	return formatted.replace(/\u0000CODE(\d+)\u0000/g, (_m, idxStr: string) => {
		return codeTokens[Number(idxStr)] ?? '';
	});
}

/**
 * Minimal, XSS-safe Markdown renderer for Phase 4a:
 * 1. Escapes all HTML characters first (`escapeHtml`).
 * 2. Splits paragraphs on blank lines and turns single line breaks into `<br>`.
 * 3. Formats `> ` quote lines, `**bold**`, `*italic*`, and `` `inline code` ``.
 */
export function renderMarkdown(raw: string): string {
	if (!raw) return '';

	// Step 1: Escape all HTML first; every subsequent tag added below is static and trusted.
	const escaped = escapeHtml(raw.replace(/\r\n/g, '\n'));
	const blocks = escaped.split(/\n\s*\n/);
	const out: string[] = [];

	for (const block of blocks) {
		const trimmedBlock = block.trim();
		if (!trimmedBlock) continue;

		const lines = block.split('\n');
		let idx = 0;
		while (idx < lines.length) {
			if (lines[idx].startsWith('&gt;')) {
				const quoteLines: string[] = [];
				while (idx < lines.length && lines[idx].startsWith('&gt;')) {
					const stripped = lines[idx].slice(4).replace(/^ /, '');
					quoteLines.push(formatInlineEscaped(stripped));
					idx++;
				}
				out.push(`<blockquote>${quoteLines.join('<br>')}</blockquote>`);
			} else {
				const paraLines: string[] = [];
				while (idx < lines.length && !lines[idx].startsWith('&gt;')) {
					paraLines.push(formatInlineEscaped(lines[idx]));
					idx++;
				}
				const joined = paraLines.join('<br>');
				if (joined !== '') {
					out.push(`<p>${joined}</p>`);
				}
			}
		}
	}

	return out.join('');
}

/**
 * Same HTML-escaped Markdown renderer, additionally highlighting the first occurrence
 * of `highlight` (e.g. from `draft_edit`) with `<mark class="diff-flash">`.
 * Escaping still runs first on both `raw` and `highlight`.
 */
export function renderMarkdownWithHighlight(raw: string, highlight?: string): string {
	const html = renderMarkdown(raw);
	if (!highlight) return html;
	const escapedNeedle = formatInlineEscaped(escapeHtml(highlight.replace(/\r\n/g, '\n'))).replace(
		/\n/g,
		'<br>'
	);
	if (!escapedNeedle) return html;
	const idx = html.indexOf(escapedNeedle);
	if (idx === -1) return html;
	return (
		html.slice(0, idx) +
		`<mark class="diff-flash">${escapedNeedle}</mark>` +
		html.slice(idx + escapedNeedle.length)
	);
}
