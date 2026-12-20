const RE_ERA_SKIP_BLOCK = /<(script|style|textarea)\b[^>]*>[\s\S]*?<\/\1>/gi;
const RE_ERA_VALUE_MACRO = /\{\{\s*era(?:-withmeta)?\s*:\s*(.+?)\s*\}\}/gi;
const RE_ERA_EMPTY_MACRO = /\{\{\s*era-(?:schema|issues|tools|toolResults|exprFns)\s*\}\}/gi;

function parseEraPath(path: string): string[] {
	const segs: string[] = [];
	let i = 0;
	while (i < path.length) {
		const ch = path[i];
		if (ch === '.') {
			i++;
			continue;
		}
		if (ch === '[') {
			const end = path.indexOf(']', i + 1);
			if (end < 0) {
				segs.push(path.slice(i));
				break;
			}
			let inside = path.slice(i + 1, end).trim();
			if (
				inside.length >= 2 &&
				((inside[0] === '"' && inside[inside.length - 1] === '"') ||
					(inside[0] === "'" && inside[inside.length - 1] === "'"))
			) {
				inside = inside.slice(1, -1);
			}
			segs.push(inside);
			i = end + 1;
			continue;
		}
		let start = i;
		while (i < path.length && path[i] !== '.' && path[i] !== '[') {
			i++;
		}
		if (i > start) {
			segs.push(path.slice(start, i));
		}
	}
	return segs;
}

function stepEraValue(cur: unknown, seg: string): { found: true; value: unknown } | { found: false } {
	if (cur === null || cur === undefined || typeof cur !== 'object') {
		return { found: false };
	}
	if (Array.isArray(cur)) {
		if (!/^\d+$/.test(seg)) return { found: false };
		const idx = Number(seg);
		if (idx < 0 || idx >= cur.length) return { found: false };
		return { found: true, value: cur[idx] };
	}
	const rec = cur as Record<string, unknown>;
	if (Object.prototype.hasOwnProperty.call(rec, seg)) {
		return { found: true, value: rec[seg] };
	}
	return { found: false };
}

function lookupEraPath(
	cur: unknown,
	segs: string[]
): { found: true; value: unknown } | { found: false } {
	if (segs.length === 0) return { found: true, value: cur };
	const direct = stepEraValue(cur, segs[0]);
	if (direct.found) {
		const res = lookupEraPath(direct.value, segs.slice(1));
		if (res.found) return res;
	}
	for (let end = segs.length; end >= 2; end--) {
		const joined = segs.slice(0, end).join('.');
		const lit = stepEraValue(cur, joined);
		if (lit.found) {
			const res = lookupEraPath(lit.value, segs.slice(end));
			if (res.found) return res;
		}
	}
	return { found: false };
}

function formatEraValue(val: unknown): string {
	if (val === null || val === undefined) return '';
	if (typeof val === 'string') return val;
	if (typeof val === 'number' || typeof val === 'boolean') return String(val);
	try {
		return JSON.stringify(val);
	} catch {
		return '';
	}
}

function replaceEraMacrosInChunk(chunk: string, stat: unknown): string {
	let out = chunk.replace(RE_ERA_EMPTY_MACRO, '');
	out = out.replace(RE_ERA_VALUE_MACRO, (_m, rawPath: string) => {
		if (stat === null || stat === undefined) return '';
		const p = rawPath.trim();
		if (p === '$ALLDATA') return formatEraValue(stat);
		const segs = parseEraPath(p);
		if (segs.length === 0) return '';
		const found = lookupEraPath(stat, segs);
		return found.found ? formatEraValue(found.value) : '';
	});
	return out;
}

/**
 * Expands `{{ERA:...}}`, `{{ERA-withmeta:...}}`, and empty `{{ERA-*}}` macros
 * outside `<script>`, `<style>`, and `<textarea>` blocks.
 */
export function substituteEraMacros(html: string, stat: unknown): string {
	if (!html || !/\{\{\s*era/i.test(html)) return html;
	let out = '';
	let lastIdx = 0;
	RE_ERA_SKIP_BLOCK.lastIndex = 0;
	let m: RegExpExecArray | null;
	while ((m = RE_ERA_SKIP_BLOCK.exec(html)) !== null) {
		if (m.index > lastIdx) {
			out += replaceEraMacrosInChunk(html.slice(lastIdx, m.index), stat);
		}
		out += m[0];
		lastIdx = m.index + m[0].length;
	}
	if (lastIdx < html.length) {
		out += replaceEraMacrosInChunk(html.slice(lastIdx), stat);
	}
	return out;
}
