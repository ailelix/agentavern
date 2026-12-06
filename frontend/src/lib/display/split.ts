export interface ExtractedFrame {
	index: number;
	kind: 'html' | 'url';
	code: string;
	url?: string;
}

export interface SplitResult {
	text: string;
	frames: ExtractedFrame[];
}

const RE_FENCED_BLOCK = /(^|\r?\n)([ \t]*```([^\n]*)\r?\n([\s\S]*?)(?:\r?\n)?[ \t]*```)(?=[ \t]*(?:\r?\n|$))/g;
const RE_XB_SRC = /<!--\s*xb-src:\s*(https?:\/\/[^\s>]+)\s*-->/i;
const RE_ONLY_URL = /^https?:\/\/\S+$/i;
const RE_DOC_OR_SCRIPT = /<!doctype|<html|<script/i;
const RE_LEADING_COMMENTS = /^(?:\s|<!--[\s\S]*?-->)*/;
const RE_COMMON_HTML_START = /^<(?:div|style|svg|canvas|table|section|button|p|span|h[1-6])(?:\s|>|\/)/i;

export function classifyIframeCode(body: string): { kind: 'html' | 'url'; url?: string } | null {
	const xbMatch = RE_XB_SRC.exec(body);
	if (xbMatch) {
		return { kind: 'url', url: xbMatch[1] };
	}

	const trimmed = body.trim();
	if (!trimmed) return null;

	if (RE_ONLY_URL.test(trimmed)) {
		return { kind: 'url', url: trimmed };
	}

	if (RE_DOC_OR_SCRIPT.test(body)) {
		return { kind: 'html', code_check: true } as { kind: 'html' };
	}

	const afterComments = body.replace(RE_LEADING_COMMENTS, '');
	if (RE_COMMON_HTML_START.test(afterComments)) {
		return { kind: 'html' };
	}

	return null;
}

export function framePlaceholder(index: number): string {
	return `<div data-at-frame="${index}"></div>`;
}

/**
 * Extracts fenced code blocks matching the T2 iframe rules and replaces them
 * with `<div data-at-frame="N"></div>` placeholders.
 */
export function extractIframeBlocks(input: string): SplitResult {
	const frames: ExtractedFrame[] = [];
	const text = input.replace(
		RE_FENCED_BLOCK,
		(full, lead: string, _fenceBlock: string, _lang: string, body: string) => {
			const cls = classifyIframeCode(body);
			if (!cls) return full;

			const index = frames.length;
			frames.push({
				index,
				kind: cls.kind,
				code: body,
				url: cls.url
			});
			return `${lead}\n${framePlaceholder(index)}\n`;
		}
	);
	return { text, frames };
}
