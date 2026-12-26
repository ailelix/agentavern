import DOMPurify from 'dompurify';
import { escapeHtml } from '../markdown.ts';
import type { RegexScript } from '../types.ts';
import {
	applyDisplayMacros,
	applyDisplayRegexes,
	applyFooterWidgetRegexes,
	stripEJSTags,
	stripThinkingTags,
	type DisplayMacros
} from './regex.ts';
import { extractIframeBlocks, type ExtractedFrame } from './split.ts';
import { substituteEraMacros } from './eraMacros.ts';

export type DisplaySegment =
	{ kind: 'html'; html: string } | { kind: 'frame'; frame: ExtractedFrame };

export interface DisplayPTRender {
	before?: string;
	after?: string;
	messageFormatting?: boolean;
	isIframe?: boolean;
}

export interface DisplayPipelineOptions {
	role: 'user' | 'assistant' | 'system';
	isStreaming?: boolean;
	depth: number;
	macros: DisplayMacros;
	footerWidget?: string;
	regexes: RegexScript[];
	ptRender?: DisplayPTRender;
	isEraCard?: boolean;
	eraStat?: unknown;
}

const RE_OTHER_FENCE =
	/(^|\r?\n)[ \t]*```[^\n]*\r?\n([\s\S]*?)(?:\r?\n)?[ \t]*```(?=[ \t]*(?:\r?\n|$))/g;
const RE_STYLE_BLOCK = /<style\b[^>]*>[\s\S]*?<\/style>/gi;
const RE_INLINE_CODE_OR_RAW_BLOCK =
	/`[^`\n]+`|(<textarea\b[^>]*>[\s\S]*?<\/textarea>|<pre\b[^>]*>[\s\S]*?<\/pre>)/gi;
const RE_FRAME_MARKER = /<div data-at-frame="(\d+)"><\/div>/g;

export function hasInlineStyleTag(html: string): boolean {
	return /<style\b/i.test(html);
}

function formatInlineAllowingHtml(line: string): string {
	const codeTokens: string[] = [];
	const withPlaceholders = line.replace(/`([^`\n]+)`/g, (_m, inner: string) => {
		const idx = codeTokens.length;
		codeTokens.push(`<code>${escapeHtml(inner)}</code>`);
		return `\u0000ICODE${idx}\u0000`;
	});

	const formatted = withPlaceholders
		.replace(/\*\*([^*\n]+?)\*\*/g, '<strong>$1</strong>')
		.replace(/\*([^*\n]+?)\*/g, '<em>$1</em>');

	return formatted.replace(/\u0000ICODE(\d+)\u0000/g, (_m, idxStr: string) => {
		return codeTokens[Number(idxStr)] ?? '';
	});
}

export function renderHtmlMarkdown(input: string): string {
	if (!input) return '';

	const protectedBlocks: string[] = [];
	const protect = (html: string): string => {
		const idx = protectedBlocks.length;
		protectedBlocks.push(html);
		return `\n\n\u0000PBLK${idx}\u0000\n\n`;
	};

	const protectedInline: string[] = [];
	const protectInline = (html: string): string => {
		const idx = protectedInline.length;
		protectedInline.push(html);
		return `\u0000PRAW${idx}\u0000`;
	};

	// Protect non-iframe fenced code blocks (escaped) and <style> blocks verbatim,
	// and protect <textarea>/<pre> blocks inline so enclosing HTML elements stay intact
	// without mangling internal newlines or markdown punctuation.
	let text = input.replace(/\r\n/g, '\n');
	text = text.replace(RE_OTHER_FENCE, (_m, lead: string, code: string) => {
		return `${lead}${protect(`<pre><code>${escapeHtml(code)}</code></pre>`)}`;
	});
	text = text.replace(RE_STYLE_BLOCK, (styleTag: string) => protect(styleTag));
	// Match inline code first so backtick-quoted tags like `<pre>` stay escaped as code.
	text = text.replace(RE_INLINE_CODE_OR_RAW_BLOCK, (match: string, rawTag?: string) => {
		return rawTag ? protectInline(rawTag) : match;
	});

	const blocks = text.split(/\n\s*\n/);
	const out: string[] = [];

	for (const block of blocks) {
		const trimmed = block.trim();
		if (!trimmed) continue;

		if (/^\u0000PBLK\d+\u0000$/.test(trimmed)) {
			out.push(trimmed);
			continue;
		}
		if (/^\u0000PRAW\d+\u0000$/.test(trimmed)) {
			out.push(trimmed);
			continue;
		}
		if (/^<div data-at-frame="\d+"><\/div>$/.test(trimmed)) {
			out.push(trimmed);
			continue;
		}

		const lines = block.split('\n');
		let idx = 0;
		while (idx < lines.length) {
			if (lines[idx].startsWith('>')) {
				const quoteLines: string[] = [];
				while (idx < lines.length && lines[idx].startsWith('>')) {
					quoteLines.push(formatInlineAllowingHtml(lines[idx].slice(1).replace(/^ /, '')));
					idx++;
				}
				out.push(`<blockquote>${quoteLines.join('<br>')}</blockquote>`);
			} else {
				const paraLines: string[] = [];
				while (idx < lines.length && !lines[idx].startsWith('>')) {
					paraLines.push(formatInlineAllowingHtml(lines[idx]));
					idx++;
				}
				const rawJoined = paraLines.join('\n').trim();
				if (!rawJoined) continue;
				// If a block is structured HTML (starts with `<` and ends with `>`), keep tag structure without injecting <br> between tags.
				if (rawJoined.startsWith('<') && rawJoined.endsWith('>')) {
					out.push(
						rawJoined
							.replace(/(>|(?:\u0000PRAW\d+\u0000))\s*\n\s*(?=<|\u0000PRAW\d+\u0000)/g, '$1')
							.replace(/\n/g, '<br>')
					);
				} else {
					out.push(`<p>${paraLines.join('<br>')}</p>`);
				}
			}
		}
	}

	let joined = out.join('');
	joined = joined.replace(/\u0000PRAW(\d+)\u0000/g, (_m, idxStr: string) => {
		return protectedInline[Number(idxStr)] ?? '';
	});
	joined = joined.replace(/\u0000PBLK(\d+)\u0000/g, (_m, idxStr: string) => {
		return protectedBlocks[Number(idxStr)] ?? '';
	});
	return joined;
}

export function sanitizeDisplayHtml(dirty: string): string {
	return DOMPurify.sanitize(dirty, {
		FORCE_BODY: true,
		ADD_TAGS: ['style', 'details', 'summary'],
		ADD_ATTR: ['class', 'style', 'open', 'data-at-frame'],
		FORBID_TAGS: ['script', 'iframe', 'object', 'embed', 'form'],
		ALLOW_UNKNOWN_PROTOCOLS: false
	});
}

export function splitSanitizedSegments(
	sanitized: string,
	frames: ExtractedFrame[]
): DisplaySegment[] {
	const segments: DisplaySegment[] = [];
	let lastIdx = 0;

	RE_FRAME_MARKER.lastIndex = 0;
	let m: RegExpExecArray | null;
	while ((m = RE_FRAME_MARKER.exec(sanitized)) !== null) {
		if (m.index > lastIdx) {
			const htmlChunk = sanitized.slice(lastIdx, m.index);
			if (htmlChunk.trim()) {
				segments.push({ kind: 'html', html: htmlChunk });
			}
		}
		const frameIdx = Number(m[1]);
		const frame = frames[frameIdx];
		if (frame) {
			segments.push({ kind: 'frame', frame });
		}
		lastIdx = m.index + m[0].length;
	}

	if (lastIdx < sanitized.length) {
		const tail = sanitized.slice(lastIdx);
		if (tail.trim()) {
			segments.push({ kind: 'html', html: tail });
		}
	}

	return segments;
}

function wrapPtFragmentForIframe(fragment: string): string {
	const trimmed = fragment.trim();
	if (!trimmed) return '';
	// Already contains a fenced iframe block — avoid double-wrapping.
	if (extractIframeBlocks(trimmed).frames.length > 0) {
		return fragment;
	}
	if (/<!doctype|<html/i.test(trimmed)) {
		return `\`\`\`html\n${trimmed}\n\`\`\``;
	}
	return `\`\`\`html\n<!DOCTYPE html><html><body>${trimmed}</body></html>\n\`\`\``;
}

function splicePtFragments(before: string, body: string, after: string): string {
	let out = body;
	if (before) out = out ? `${before}\n${out}` : before;
	if (after) out = out ? `${out}\n${after}` : after;
	return out;
}

function prepareDisplayParts(
	rawText: string,
	opts: DisplayPipelineOptions,
	wrapIframes: boolean
): string {
	// 1. Macro replacement
	let text = applyDisplayMacros(rawText, opts.macros);

	// 2. Append footer_widget on completed AI messages
	if (opts.role === 'assistant' && !opts.isStreaming && opts.footerWidget) {
		if (!text.includes(opts.footerWidget)) {
			const widget = applyFooterWidgetRegexes(
				opts.regexes,
				opts.footerWidget,
				opts.depth,
				opts.macros
			);
			text = text ? `${text}\n${widget}` : widget;
		}
	}

	// 2.5. Strip inline thinking tags and <% ... %> from assistant messages outside code blocks before display regexes
	if (opts.role === 'assistant') {
		text = stripThinkingTags(text);
		text = stripEJSTags(text);
	}

	// 2.6. Splice pre-rendered card-author [RENDER:BEFORE/AFTER] fragments (Scheme 3)
	// and apply display regexes according to ptRender.messageFormatting / isIframe.
	const pt = opts.ptRender;
	const ptBefore = pt?.before ?? '';
	const ptAfter = pt?.after ?? '';
	const hasPt = Boolean(ptBefore || ptAfter);
	const shouldWrapIframes = Boolean(wrapIframes && pt?.isIframe);

	if (!hasPt) {
		const rendered = applyDisplayRegexes(opts.regexes, text, opts.role, opts.depth, opts.macros);
		return opts.isEraCard ? substituteEraMacros(rendered, opts.eraStat) : rendered;
	}

	// Explicit messageFormatting: false keeps card-author HTML untouched by body display regexes.
	if (pt?.messageFormatting === false) {
		const formattedBody = applyDisplayRegexes(
			opts.regexes,
			text,
			opts.role,
			opts.depth,
			opts.macros
		);
		const before = shouldWrapIframes ? wrapPtFragmentForIframe(ptBefore) : ptBefore;
		const after = shouldWrapIframes ? wrapPtFragmentForIframe(ptAfter) : ptAfter;
		const rendered = splicePtFragments(before, formattedBody, after);
		return opts.isEraCard ? substituteEraMacros(rendered, opts.eraStat) : rendered;
	}

	if (shouldWrapIframes) {
		const formattedBefore = ptBefore
			? applyDisplayRegexes(opts.regexes, ptBefore, opts.role, opts.depth, opts.macros)
			: '';
		const formattedAfter = ptAfter
			? applyDisplayRegexes(opts.regexes, ptAfter, opts.role, opts.depth, opts.macros)
			: '';
		const formattedBody = applyDisplayRegexes(
			opts.regexes,
			text,
			opts.role,
			opts.depth,
			opts.macros
		);
		const rendered = splicePtFragments(
			wrapPtFragmentForIframe(formattedBefore),
			formattedBody,
			wrapPtFragmentForIframe(formattedAfter)
		);
		return opts.isEraCard ? substituteEraMacros(rendered, opts.eraStat) : rendered;
	}

	const spliced = splicePtFragments(ptBefore, text, ptAfter);
	const rendered = applyDisplayRegexes(opts.regexes, spliced, opts.role, opts.depth, opts.macros);
	return opts.isEraCard ? substituteEraMacros(rendered, opts.eraStat) : rendered;
}

/**
 * Synchronous steps 1–3 of the display pipeline: macro substitution, footer widget,
 * thinking / EJS stripping on assistant text (Scheme 3: never execute LLM `<% %>`),
 * optional card-author `ptRender.before` / `ptRender.after` splicing, and display regexes.
 */
export function prepareDisplayText(rawText: string, opts: DisplayPipelineOptions): string {
	return prepareDisplayParts(rawText, opts, false);
}

/**
 * Same as `prepareDisplayText`, but also wraps raw `ptRender.before` / `ptRender.after`
 * fragments in fenced HTML blocks when `ptRender.isIframe` is true so `extractIframeBlocks`
 * lifts them into isolated frame segments.
 */
export function prepareDisplayForFrames(rawText: string, opts: DisplayPipelineOptions): string {
	return prepareDisplayParts(rawText, opts, true);
}

/**
 * Full 7-step display pipeline (steps 1–6 producing segments for step 7 Shadow DOM / FrameBlock).
 * Kept strictly synchronous; callers fetch `opts.ptRender` asynchronously via POST /api/chats/:id/render.
 */
export function runDisplayPipeline(
	rawText: string,
	opts: DisplayPipelineOptions
): DisplaySegment[] {
	const text = prepareDisplayForFrames(rawText, opts);

	// 4. Split iframe-eligible code blocks
	const { text: withoutFrames, frames } = extractIframeBlocks(text);

	// 5. HTML-allowing minimal markdown
	const html = renderHtmlMarkdown(withoutFrames);

	// 6. DOMPurify sanitization
	const clean = sanitizeDisplayHtml(html);

	// 7. Split into Shadow DOM HTML segments and FrameBlock placeholders
	return splitSanitizedSegments(clean, frames);
}
