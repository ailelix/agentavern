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

		const next = tpl[i + 1];
		if (next === '$') {
			out += '$';
			i++;
		} else if (next === '&') {
			out += trimmedFull;
			i++;
		} else if (next === '<') {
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
