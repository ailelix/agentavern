import type { FormatTavernRegexOptions } from '../../compat/types.ts';
import type { RegexScript } from '../types.ts';

export interface DisplayMacros {
	charName: string;
	userName: string;
}

const RE_CHAR = /\{\{char\}\}/gi;
const RE_USER = /\{\{user\}\}/gi;
const RE_SLASH_LITERAL = /^\/([\s\S]*)\/([a-zA-Z]*)$/;

export function applyDisplayMacros(text: string, macros: DisplayMacros): string {
	if (!text) return '';
	let out = text;
	if (macros.charName) {
		out = out.replace(RE_CHAR, macros.charName);
	}
	if (macros.userName) {
		out = out.replace(RE_USER, macros.userName);
	}
	return out;
}

/**
 * Strip `<% ... %>` EJS blocks from assistant output outside fenced/inline code blocks,
 * without ever executing them.
 */
export function stripEJSTags(text: string): string {
	if (!text || !text.includes('<%')) return text;
	const saved: string[] = [];
	const hold = (s: string): string => {
		const idx = saved.length;
		saved.push(s);
		return `\u0000EJSCODE${idx}\u0000`;
	};
	let out = text.replace(
		/(^|\r?\n)([ \t]*```[^\n]*\r?\n[\s\S]*?(?:\r?\n)?[ \t]*```(?=[ \t]*(?:\r?\n|$)))/g,
		(_m, lead: string, block: string) => `${lead}${hold(block)}`
	);
	out = out.replace(/`[^`\n]+`/g, (span: string) => hold(span));
	out = out.replace(/<%[\s\S]*?%>/g, '');
	return out.replace(/\u0000EJSCODE(\d+)\u0000/g, (_m, i: string) => saved[Number(i)] ?? '');
}

interface ThinkPairDef {
	opens?: string[];
	closes?: string[];
	htmlTag?: string;
}

const THINK_PAIRS: ThinkPairDef[] = [
	{
		opens: [
			'<｜begin▁of▁thinking｜>',
			'<|begin▁of▁thinking|>',
			'<｜begin_of_thinking｜>',
			'<|begin_of_thinking|>'
		],
		closes: [
			'<｜end▁of▁thinking｜>',
			'<|end▁of▁thinking|>',
			'<｜end_of_thinking｜>',
			'<|end_of_thinking|>'
		]
	},
	{ htmlTag: 'think' },
	{ htmlTag: 'thinking' },
	{ htmlTag: 'thought' },
	{ opens: ['<seed:think>'], closes: ['</seed:think>'] }
];

const MAX_ATTR_TAG_LEN = 128;

function matchOpenThinkTagAt(s: string, pos: number): { len: number; pair: ThinkPairDef } | null {
	for (const pair of THINK_PAIRS) {
		if (pair.htmlTag) {
			const prefix = `<${pair.htmlTag}`;
			if (s.slice(pos, pos + prefix.length).toLowerCase() !== prefix) continue;
			const afterIdx = pos + prefix.length;
			if (afterIdx >= s.length) continue;
			const next = s[afterIdx];
			if (next === '>') {
				return { len: prefix.length + 1, pair };
			}
			if (next !== ' ' && next !== '\t' && next !== '\r' && next !== '\n') continue;
			const limit = Math.min(s.length, pos + MAX_ATTR_TAG_LEN);
			for (let k = afterIdx + 1; k < limit; k++) {
				if (s[k] === '<') break;
				if (s[k] === '>') {
					return { len: k - pos + 1, pair };
				}
			}
			continue;
		}
		for (const open of pair.opens ?? []) {
			if (s.slice(pos, pos + open.length).toLowerCase() === open.toLowerCase()) {
				return { len: open.length, pair };
			}
		}
	}
	return null;
}

function matchCloseThinkTagAt(s: string, pos: number, pair: ThinkPairDef): number {
	if (pair.htmlTag) {
		const target = `</${pair.htmlTag}>`;
		if (s.slice(pos, pos + target.length).toLowerCase() === target) {
			return target.length;
		}
		return 0;
	}
	for (const cl of pair.closes ?? []) {
		if (s.slice(pos, pos + cl.length).toLowerCase() === cl.toLowerCase()) {
			return cl.length;
		}
	}
	return 0;
}

function matchAnyCloseThinkTagAt(s: string, pos: number): number {
	for (const pair of THINK_PAIRS) {
		const n = matchCloseThinkTagAt(s, pos, pair);
		if (n > 0) return n;
	}
	return 0;
}

function findCloseThinkTag(s: string, from: number, pair: ThinkPairDef): { pos: number; len: number } | null {
	let pos = from;
	while (pos < s.length) {
		const lt = s.indexOf('<', pos);
		if (lt < 0) return null;
		const len = matchCloseThinkTagAt(s, lt, pair);
		if (len > 0) return { pos: lt, len };
		pos = lt + 1;
	}
	return null;
}

function scanFencedCodeEnd(s: string, lineStart: number): number {
	const n = s.length;
	let j = lineStart;
	while (j < n && (s[j] === ' ' || s[j] === '\t')) j++;
	if (!s.startsWith('```', j)) return -1;
	const nl = s.indexOf('\n', j + 3);
	if (nl < 0) return -1;
	let pos = nl + 1;
	while (pos < n) {
		let k = pos;
		while (k < n && (s[k] === ' ' || s[k] === '\t')) k++;
		if (s.startsWith('```', k)) {
			const endOfLine = s.indexOf('\n', k + 3);
			const restEnd = endOfLine < 0 ? n : endOfLine;
			if (s.slice(k + 3, restEnd).trim() === '') {
				return endOfLine < 0 ? n : endOfLine + 1;
			}
		}
		const nextNL = s.indexOf('\n', pos);
		if (nextNL < 0) break;
		pos = nextNL + 1;
	}
	return n;
}

/**
 * Strip inline chain-of-thought blocks (`<｜begin▁of▁thinking｜>...<｜end▁of▁thinking｜>`,
 * `<think>...</think>`, `<thinking>...</thinking>`, `<thought>...</thought>`, `<seed:think>...</seed:think>`,
 * unclosed trailing blocks, and dangling closing tags) outside code blocks and HTML comments.
 */
export function stripThinkingTags(text: string): string {
	if (!text || !text.includes('<')) return text;

	let out = '';
	const skipAfterClose = (idx: number): number => {
		if (out.trim() === '') {
			out = '';
			while (
				idx < text.length &&
				(text[idx] === ' ' || text[idx] === '\t' || text[idx] === '\r' || text[idx] === '\n')
			) {
				idx++;
			}
			return idx;
		}
		if (out.endsWith('\n')) {
			while (idx < text.length && (text[idx] === '\r' || text[idx] === '\n')) {
				idx++;
			}
		}
		return idx;
	};

	const n = text.length;
	let i = 0;
	while (i < n) {
		if (i === 0 || text[i - 1] === '\n') {
			const fenceEnd = scanFencedCodeEnd(text, i);
			if (fenceEnd >= 0) {
				out += text.slice(i, fenceEnd);
				i = fenceEnd;
				continue;
			}
		}

		if (text[i] === '`') {
			const endTick = text.indexOf('`', i + 1);
			const nlIdx = text.indexOf('\n', i + 1);
			if (endTick >= 0 && (nlIdx < 0 || endTick < nlIdx)) {
				out += text.slice(i, endTick + 1);
				i = endTick + 1;
				continue;
			}
		}

		if (text.startsWith('<!--', i)) {
			const closeIdx = text.indexOf('-->', i + 4);
			if (closeIdx >= 0) {
				out += text.slice(i, closeIdx + 3);
				i = closeIdx + 3;
				continue;
			}
		}

		if (text[i] === '<') {
			const open = matchOpenThinkTagAt(text, i);
			if (open) {
				const bodyStart = i + open.len;
				const cl = findCloseThinkTag(text, bodyStart, open.pair);
				if (cl) {
					i = skipAfterClose(cl.pos + cl.len);
					continue;
				}
				// Unclosed thinking block extends to end of text.
				break;
			}

			const closeLen = matchAnyCloseThinkTagAt(text, i);
			if (closeLen > 0) {
				// Dangling closing tag (e.g. from prefill): drop everything before and including it.
				out = '';
				i = skipAfterClose(i + closeLen);
				continue;
			}
		}

		out += text[i];
		i++;
	}

	return out;
}

function escapeRegExp(s: string): string {
	return s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

export function parseFindRegex(raw: string): { pattern: string; flags: string } {
	const m = RE_SLASH_LITERAL.exec(raw);
	if (m) {
		return { pattern: m[1], flags: m[2] };
	}
	return { pattern: raw, flags: '' };
}

function applyTrimStrings(s: string, trims: string[]): string {
	let out = s;
	for (const t of trims) {
		if (t) {
			out = out.split(t).join('');
		}
	}
	return out;
}

function substitutePatternMacros(pattern: string, macros: DisplayMacros, mode: number): string {
	if (mode !== 1 && mode !== 2) return pattern;
	const charVal = mode === 2 ? escapeRegExp(macros.charName) : macros.charName;
	const userVal = mode === 2 ? escapeRegExp(macros.userName) : macros.userName;
	return pattern.replace(RE_CHAR, charVal).replace(RE_USER, userVal);
}

function expandReplacement(
	tpl: string,
	fullMatch: string,
	captures: (string | undefined)[],
	groups: Record<string, string> | undefined,
	trims: string[]
): string {
	const trimmedFull = applyTrimStrings(fullMatch, trims);
	let out = '';

	for (let i = 0; i < tpl.length; i++) {
		if (tpl[i] === '{' && tpl.slice(i, i + 9).toLowerCase() === '{{match}}') {
			out += trimmedFull;
			i += 8;
			continue;
		}
		if (tpl[i] !== '$' || i + 1 >= tpl.length) {
			out += tpl[i];
			continue;
		}

		// Like ST, only $n and $<name> expand; `$$` and `$&` stay literal because card HTML
		// carries scripts that use them (`function $$(s)`, `replace(re, '\\$&')`).
		const next = tpl[i + 1];
		if (next === '<') {
			const end = tpl.indexOf('>', i + 2);
			if (end !== -1) {
				const name = tpl.slice(i + 2, end);
				const val = groups?.[name];
				if (val !== undefined) {
					out += applyTrimStrings(val, trims);
				}
				i = end;
			} else {
				out += '$';
			}
		} else if (next >= '0' && next <= '9') {
			if (i + 2 < tpl.length && tpl[i + 2] >= '0' && tpl[i + 2] <= '9') {
				const n2 = Number(tpl.slice(i + 1, i + 3));
				if (n2 > 0 && n2 <= captures.length) {
					const val = captures[n2 - 1];
					if (val !== undefined) out += applyTrimStrings(val, trims);
					i += 2;
					continue;
				}
			}
			const n1 = Number(next);
			if (n1 === 0) {
				out += trimmedFull;
			} else if (n1 <= captures.length) {
				const val = captures[n1 - 1];
				if (val !== undefined) out += applyTrimStrings(val, trims);
			}
			i++;
		} else {
			out += '$';
		}
	}

	return out;
}

export function applySingleRegex(
	rule: RegexScript,
	text: string,
	macros: DisplayMacros
): string {
	if (!text) return text;
	const { pattern: rawPattern, flags: rawFlags } = parseFindRegex(rule.find_regex);
	const pattern = substitutePatternMacros(rawPattern, macros, rule.substitute_regex);
	const allowedFlags = rawFlags.replace(/[^gimsuy]/g, '');

	let re: RegExp;
	try {
		re = new RegExp(pattern, allowedFlags);
	} catch {
		return text;
	}

	const trims = rule.trim_strings ?? [];
	return text.replace(re, (...args: unknown[]) => {
		const match = String(args[0] ?? '');
		// args layout: [match, ...captures, offset, fullString, groups?]
		const last = args[args.length - 1];
		const hasGroupsObj = typeof last === 'object' && last !== null;
		const groups = hasGroupsObj ? (last as Record<string, string>) : undefined;
		const capturesEnd = args.length - (hasGroupsObj ? 3 : 2);
		const captures = args.slice(1, capturesEnd) as (string | undefined)[];
		const expanded = expandReplacement(rule.replace_string, match, captures, groups, trims);
		return applyDisplayMacros(expanded, macros);
	});
}

/**
 * Runs both-side rules (neither display- nor prompt-only) on the footer widget. The backend
 * applies those rules to a reply when it is saved, but the widget is only appended at display
 * time, so a status bar whose rule is both-side would otherwise never render.
 */
export function applyFooterWidgetRegexes(
	rules: RegexScript[],
	widget: string,
	depth: number,
	macros: DisplayMacros
): string {
	let out = widget;
	for (const r of rules) {
		if (r.disabled || r.display_only || r.prompt_only) continue;
		if (!r.placement?.includes(2)) continue;
		if (r.min_depth !== null && r.min_depth !== undefined && depth < r.min_depth) continue;
		if (r.max_depth !== null && r.max_depth !== undefined && depth > r.max_depth) continue;
		out = applySingleRegex(r, out, macros);
	}
	return out;
}

export function applyDisplayRegexes(
	rules: RegexScript[],
	text: string,
	role: 'user' | 'assistant' | 'system',
	depth: number,
	macros: DisplayMacros
): string {
	if (!text || !rules.length) return text;
	const placement = role === 'user' ? 1 : 2;
	let out = text;

	for (const r of rules) {
		if (r.disabled || !r.display_only) continue;
		if (!r.placement?.includes(placement)) continue;
		if (r.min_depth !== null && r.min_depth !== undefined && depth < r.min_depth) continue;
		if (r.max_depth !== null && r.max_depth !== undefined && depth > r.max_depth) continue;
		out = applySingleRegex(r, out, macros);
	}
	return out;
}

const TAVERN_REGEX_PLACEMENT: Record<string, number> = {
	user_input: 1,
	ai_output: 2,
	slash_command: 3,
	world_info: 5,
	reasoning: 6
};

const EMPTY_MACROS: DisplayMacros = { charName: '', userName: '' };

/**
 * Applies Tavern regex scripts using SillyTavern-compatible placement, depth,
 * markdown/display-only, prompt-only, and run-on-edit filters in ascending `order`.
 */
export function applyTavernRegexFormat(
	text: string,
	regexes: RegexScript[],
	opts: FormatTavernRegexOptions,
	macros: DisplayMacros = EMPTY_MACROS
): string {
	if (!text || !regexes.length) return text;

	let targetPlacement: number | null = null;
	if (typeof opts.placement === 'number') {
		targetPlacement = opts.placement;
	} else if (typeof opts.placement === 'string') {
		targetPlacement = TAVERN_REGEX_PLACEMENT[opts.placement] ?? -1;
	}
	if (targetPlacement === -1) return text;

	const wantMarkdown = opts.is_markdown ?? opts.destination === 'display';
	const wantPrompt = opts.is_prompt ?? opts.destination === 'prompt';
	const wantEdit = opts.is_edit === true;
	const depth = opts.depth;

	const sorted = [...regexes].sort((a, b) => (a.order ?? 0) - (b.order ?? 0));
	let out = text;

	for (const r of sorted) {
		if (r.disabled) continue;
		if (targetPlacement !== null && !r.placement?.includes(targetPlacement)) continue;
		if (depth !== undefined) {
			if (r.min_depth !== null && r.min_depth !== undefined && depth < r.min_depth) continue;
			if (r.max_depth !== null && r.max_depth !== undefined && depth > r.max_depth) continue;
		}
		if (wantEdit && !r.run_on_edit) continue;

		if (r.display_only && r.prompt_only) {
			if (!wantMarkdown && !wantPrompt) continue;
		} else if (r.display_only) {
			if (!wantMarkdown) continue;
		} else if (r.prompt_only) {
			if (!wantPrompt) continue;
		}

		out = applySingleRegex(r, out, macros);
	}

	return out;
}
