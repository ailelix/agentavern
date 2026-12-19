/**
 * Zero-dependency utility helpers for the MVU compat layer.
 * Replaces lodash / klona / json5 / mathjs / yaml / jsonrepair runtime calls
 * so src/compat stays dependency-free under Node's native test runner.
 *
 * Adapted from semantics of MagicalAstrogy/MagVarUpdate (beta @ d8c59bf, MIT).
 */

export function deepClone<T>(value: T): T {
	if (value === null || typeof value !== 'object') return value;
	if (value instanceof Date) return new Date(value.getTime()) as unknown as T;
	try {
		return structuredClone(value);
	} catch {
		return cloneFallback(value, new WeakMap());
	}
}

function cloneFallback<T>(value: T, seen: WeakMap<object, unknown>): T {
	if (value === null || typeof value !== 'object') return value;
	if (value instanceof Date) return new Date(value.getTime()) as unknown as T;
	const obj = value as unknown as object;
	if (seen.has(obj)) return seen.get(obj) as T;
	if (Array.isArray(value)) {
		const out: unknown[] = [];
		seen.set(obj, out);
		for (let i = 0; i < value.length; i++) {
			out[i] = cloneFallback(value[i], seen);
		}
		return out as unknown as T;
	}
	const out: Record<string, unknown> = {};
	seen.set(obj, out);
	for (const key of Object.keys(value as Record<string, unknown>)) {
		out[key] = cloneFallback((value as Record<string, unknown>)[key], seen);
	}
	return out as T;
}

export function isObjectLike(value: unknown): value is Record<string, unknown> | unknown[] {
	return value !== null && typeof value === 'object';
}

export function isDate(value: unknown): value is Date {
	return value instanceof Date;
}

export function isPlainObject(value: unknown): value is Record<string, unknown> {
	if (typeof value !== 'object' || value === null) return false;
	const proto = Object.getPrototypeOf(value);
	return proto === Object.prototype || proto === null;
}

export function isEqual(
	a: unknown,
	b: unknown,
	seen = new WeakMap<object, Set<object>>()
): boolean {
	if (Object.is(a, b)) return true;
	if (a === null || b === null || typeof a !== 'object' || typeof b !== 'object') return false;
	if (a instanceof Date && b instanceof Date) return a.getTime() === b.getTime();
	if (a instanceof RegExp && b instanceof RegExp)
		return a.source === b.source && a.flags === b.flags;

	const aObj = a as object;
	const bObj = b as object;
	let set = seen.get(aObj);
	if (set?.has(bObj)) return true;
	if (!set) {
		set = new Set();
		seen.set(aObj, set);
	}
	set.add(bObj);

	const aArr = Array.isArray(a);
	const bArr = Array.isArray(b);
	if (aArr !== bArr) return false;
	if (aArr && bArr) {
		if (a.length !== b.length) return false;
		for (let i = 0; i < a.length; i++) {
			if (!isEqual(a[i], b[i], seen)) return false;
		}
		return true;
	}

	const aRec = a as Record<string, unknown>;
	const bRec = b as Record<string, unknown>;
	const aKeys = Object.keys(aRec);
	const bKeys = Object.keys(bRec);
	if (aKeys.length !== bKeys.length) return false;
	for (const key of aKeys) {
		if (!Object.prototype.hasOwnProperty.call(bRec, key)) return false;
		if (!isEqual(aRec[key], bRec[key], seen)) return false;
	}
	return true;
}

/**
 * Converts a lodash-style path string or array into key segments.
 * Handles dot notation (`a.b.c`), bracket numeric indices (`a[0]`),
 * bracket quoted keys (`a["b.c"]`, `a['b\'c']`, escaped backslashes/quotes),
 * and unquoted bracket keys (`a[foo]`).
 */
export function toPath(path: string | readonly (string | number)[]): string[] {
	if (Array.isArray(path)) {
		return path.map((seg) => String(seg));
	}
	if (typeof path !== 'string' || path.length === 0) return [];

	const segments: string[] = [];
	let i = 0;
	const len = path.length;

	while (i < len) {
		const ch = path[i];
		if (ch === '.') {
			i++;
			if (i === len) {
				// Trailing dot produces empty key? Lodash produces '' for leading dot only; ignore trailing dot
				break;
			}
			continue;
		}
		if (ch === '[') {
			i++;
			if (i >= len) break;
			const quote = path[i];
			if (quote === '"' || quote === "'") {
				i++;
				let key = '';
				while (i < len && path[i] !== quote) {
					if (path[i] === '\\' && i + 1 < len) {
						i++;
						key += path[i];
					} else {
						key += path[i];
					}
					i++;
				}
				if (i < len && path[i] === quote) i++;
				while (i < len && path[i] !== ']') i++;
				if (i < len && path[i] === ']') i++;
				segments.push(key);
			} else {
				const start = i;
				while (i < len && path[i] !== ']') i++;
				const key = path.slice(start, i);
				if (i < len && path[i] === ']') i++;
				segments.push(key);
			}
			continue;
		}
		const start = i;
		while (i < len && path[i] !== '.' && path[i] !== '[') {
			i++;
		}
		segments.push(path.slice(start, i));
	}

	return segments;
}

const UNSAFE_KEYS = new Set(['__proto__', 'constructor', 'prototype']);

function isSafeKey(key: string): boolean {
	return !UNSAFE_KEYS.has(key);
}

function isArrayIndex(seg: string): boolean {
	return /^(?:0|[1-9]\d*)$/.test(seg);
}

export function hasPath(obj: unknown, path: string | readonly (string | number)[]): boolean {
	if (!isObjectLike(obj)) return false;
	const segs = toPath(path);
	if (segs.length === 0) return false;
	let cur: unknown = obj;
	for (let i = 0; i < segs.length; i++) {
		if (cur === null || typeof cur !== 'object') return false;
		const seg = segs[i];
		if (!Object.prototype.hasOwnProperty.call(cur, seg)) return false;
		if (i < segs.length - 1) {
			cur = (cur as Record<string, unknown>)[seg];
		}
	}
	return true;
}

export function getPath(
	obj: unknown,
	path: string | readonly (string | number)[],
	defaultValue?: unknown
): unknown {
	if (path === '' || (Array.isArray(path) && path.length === 0)) {
		return obj === undefined ? defaultValue : obj;
	}
	const segs = toPath(path);
	let cur: unknown = obj;
	for (const seg of segs) {
		if (
			cur === null ||
			cur === undefined ||
			(typeof cur !== 'object' && typeof cur !== 'function')
		) {
			return defaultValue;
		}
		cur = (cur as Record<string, unknown>)[seg];
	}
	return cur === undefined ? defaultValue : cur;
}

export function setPath(
	obj: unknown,
	path: string | readonly (string | number)[],
	value: unknown
): unknown {
	if (!isObjectLike(obj)) return obj;
	const segs = toPath(path);
	if (segs.length === 0) return obj;
	let cur: Record<string, unknown> | unknown[] = obj;
	for (let i = 0; i < segs.length - 1; i++) {
		const seg = segs[i];
		if (!isSafeKey(seg)) return obj;
		const nextSeg = segs[i + 1];
		const container = cur as Record<string, unknown>;
		const existing = container[seg];
		if (!isObjectLike(existing)) {
			container[seg] = isArrayIndex(nextSeg) ? [] : {};
		}
		cur = container[seg] as Record<string, unknown> | unknown[];
	}
	const last = segs[segs.length - 1];
	if (!isSafeKey(last)) return obj;
	if (Array.isArray(cur) && isArrayIndex(last)) {
		cur[Number(last)] = value;
	} else {
		(cur as Record<string, unknown>)[last] = value;
	}
	return obj;
}

export function unsetPath(obj: unknown, path: string | readonly (string | number)[]): boolean {
	if (!isObjectLike(obj)) return false;
	const segs = toPath(path);
	if (segs.length === 0) return false;
	let cur: unknown = obj;
	for (let i = 0; i < segs.length - 1; i++) {
		if (!isObjectLike(cur)) return true;
		const seg = segs[i];
		cur = (cur as Record<string, unknown>)[seg];
	}
	if (!isObjectLike(cur)) return true;
	const last = segs[segs.length - 1];
	if (!isSafeKey(last)) return false;
	if (Array.isArray(cur) && isArrayIndex(last)) {
		delete cur[Number(last)];
		return true;
	}
	return delete (cur as Record<string, unknown>)[last];
}

export function mergeDeep(target: unknown, ...sources: unknown[]): unknown {
	if (!isObjectLike(target)) return target;
	for (const source of sources) {
		if (!isObjectLike(source)) continue;
		mergeTwo(target, source);
	}
	return target;
}

function mergeTwo(
	target: Record<string, unknown> | unknown[],
	source: Record<string, unknown> | unknown[]
): void {
	const keys = Array.isArray(source) ? source.map((_, i) => String(i)) : Object.keys(source);
	for (const key of keys) {
		if (!isSafeKey(key)) continue;
		const srcVal = (source as Record<string, unknown>)[key];
		if (srcVal === undefined) continue;
		const tgtRec = target as Record<string, unknown>;
		const tgtVal = tgtRec[key];
		if (Array.isArray(srcVal)) {
			const nextArr = Array.isArray(tgtVal) ? tgtVal : [];
			mergeTwo(nextArr, srcVal);
			tgtRec[key] = nextArr;
		} else if (isPlainObject(srcVal)) {
			const nextObj = isPlainObject(tgtVal) ? tgtVal : {};
			mergeTwo(nextObj, srcVal);
			tgtRec[key] = nextObj;
		} else {
			tgtRec[key] = srcVal;
		}
	}
}

export function trimQuotesAndBackslashes(str: string): string {
	if (typeof str !== 'string') return str;
	return str.replace(/^[\\"'` ]*(.*?)[\\"'` ]*$/, '$1');
}

/**
 * Pure-TS JSON5 parser (no eval / new Function).
 * Supports single/double quotes, unquoted identifier keys, trailing commas,
 * line/block comments, leading/trailing decimal points, hex ints, Infinity/NaN,
 * and standard string escapes.
 */
export function parseJson5(input: string): unknown {
	let pos = 0;
	const len = input.length;

	function skipWsAndComments(): void {
		while (pos < len) {
			const ch = input[pos];
			if (
				ch === ' ' ||
				ch === '\t' ||
				ch === '\n' ||
				ch === '\r' ||
				ch === '\f' ||
				ch === '\v' ||
				ch === '\uFEFF'
			) {
				pos++;
				continue;
			}
			if (ch === '/' && input[pos + 1] === '/') {
				pos += 2;
				while (pos < len && input[pos] !== '\n' && input[pos] !== '\r') pos++;
				continue;
			}
			if (ch === '/' && input[pos + 1] === '*') {
				pos += 2;
				while (pos < len && !(input[pos] === '*' && input[pos + 1] === '/')) pos++;
				if (pos >= len) throw new SyntaxError('Unterminated block comment');
				pos += 2;
				continue;
			}
			break;
		}
	}

	function parseStringLiteral(): string {
		const quote = input[pos++];
		let out = '';
		while (pos < len) {
			const ch = input[pos++];
			if (ch === quote) return out;
			if (ch === '\\') {
				if (pos >= len) throw new SyntaxError('Unterminated escape');
				const esc = input[pos++];
				switch (esc) {
					case 'n':
						out += '\n';
						break;
					case 'r':
						out += '\r';
						break;
					case 't':
						out += '\t';
						break;
					case 'b':
						out += '\b';
						break;
					case 'f':
						out += '\f';
						break;
					case 'v':
						out += '\v';
						break;
					case '0':
						out += '\0';
						break;
					case '\n':
						break;
					case '\r':
						if (input[pos] === '\n') pos++;
						break;
					case 'x': {
						const hex = input.slice(pos, pos + 2);
						if (!/^[0-9a-fA-F]{2}$/.test(hex)) throw new SyntaxError('Invalid \\x escape');
						out += String.fromCharCode(parseInt(hex, 16));
						pos += 2;
						break;
					}
					case 'u': {
						const hex = input.slice(pos, pos + 4);
						if (!/^[0-9a-fA-F]{4}$/.test(hex)) throw new SyntaxError('Invalid \\u escape');
						out += String.fromCharCode(parseInt(hex, 16));
						pos += 4;
						break;
					}
					default:
						out += esc;
				}
			} else if (ch === '\n' || ch === '\r') {
				throw new SyntaxError('Unescaped newline in string');
			} else {
				out += ch;
			}
		}
		throw new SyntaxError('Unterminated string');
	}

	function parseIdentifier(): string {
		const start = pos;
		while (pos < len && /[\p{L}\p{N}_$]/u.test(input[pos])) {
			pos++;
		}
		if (pos === start)
			throw new SyntaxError(`Unexpected character '${input[pos] ?? 'EOF'}' at ${pos}`);
		return input.slice(start, pos);
	}

	function parseNumber(): number {
		const start = pos;
		if (input[pos] === '+' || input[pos] === '-') pos++;
		if (input.startsWith('Infinity', pos)) {
			pos += 8;
			return input[start] === '-' ? -Infinity : Infinity;
		}
		if (input.startsWith('NaN', pos)) {
			pos += 3;
			return NaN;
		}
		if (input[pos] === '0' && (input[pos + 1] === 'x' || input[pos + 1] === 'X')) {
			pos += 2;
			const hexStart = pos;
			while (pos < len && /[0-9a-fA-F]/.test(input[pos])) pos++;
			if (pos === hexStart) throw new SyntaxError('Invalid hex number');
			return Number(input.slice(start, pos));
		}
		let hasDigits = false;
		while (pos < len && /[0-9]/.test(input[pos])) {
			hasDigits = true;
			pos++;
		}
		if (input[pos] === '.') {
			pos++;
			while (pos < len && /[0-9]/.test(input[pos])) {
				hasDigits = true;
				pos++;
			}
		}
		if (!hasDigits) throw new SyntaxError(`Invalid number at ${start}`);
		if (input[pos] === 'e' || input[pos] === 'E') {
			pos++;
			if (input[pos] === '+' || input[pos] === '-') pos++;
			const expStart = pos;
			while (pos < len && /[0-9]/.test(input[pos])) pos++;
			if (pos === expStart) throw new SyntaxError('Invalid exponent');
		}
		return Number(input.slice(start, pos));
	}

	function parseObject(): Record<string, unknown> {
		pos++; // skip '{'
		const obj: Record<string, unknown> = {};
		skipWsAndComments();
		while (pos < len && input[pos] !== '}') {
			let key: string;
			if (input[pos] === '"' || input[pos] === "'") {
				key = parseStringLiteral();
			} else {
				key = parseIdentifier();
			}
			skipWsAndComments();
			if (input[pos] !== ':') throw new SyntaxError(`Expected ':' at ${pos}`);
			pos++;
			const value = parseValue();
			if (isSafeKey(key)) {
				obj[key] = value;
			}
			skipWsAndComments();
			if (input[pos] === ',') {
				pos++;
				skipWsAndComments();
			} else if (input[pos] !== '}') {
				throw new SyntaxError(`Expected ',' or '}' at ${pos}`);
			}
		}
		if (input[pos] !== '}') throw new SyntaxError('Unterminated object');
		pos++;
		return obj;
	}

	function parseArray(): unknown[] {
		pos++; // skip '['
		const arr: unknown[] = [];
		skipWsAndComments();
		while (pos < len && input[pos] !== ']') {
			arr.push(parseValue());
			skipWsAndComments();
			if (input[pos] === ',') {
				pos++;
				skipWsAndComments();
			} else if (input[pos] !== ']') {
				throw new SyntaxError(`Expected ',' or ']' at ${pos}`);
			}
		}
		if (input[pos] !== ']') throw new SyntaxError('Unterminated array');
		pos++;
		return arr;
	}

	function parseValue(): unknown {
		skipWsAndComments();
		if (pos >= len) throw new SyntaxError('Unexpected end of input');
		const ch = input[pos];
		if (ch === '{') return parseObject();
		if (ch === '[') return parseArray();
		if (ch === '"' || ch === "'") return parseStringLiteral();
		if (ch === '+' || ch === '-' || ch === '.' || /[0-9]/.test(ch)) return parseNumber();
		const id = parseIdentifier();
		if (id === 'true') return true;
		if (id === 'false') return false;
		if (id === 'null') return null;
		if (id === 'Infinity') return Infinity;
		if (id === 'NaN') return NaN;
		throw new SyntaxError(`Unexpected token '${id}'`);
	}

	const result = parseValue();
	skipWsAndComments();
	if (pos < len) throw new SyntaxError(`Unexpected trailing input at ${pos}`);
	return result;
}

/**
 * Parses a YAML single-quoted scalar (`'...'` with `''` escaping) or double-quoted scalar.
 */
export function parseYamlQuotedString(trimmed: string): string {
	if (trimmed.length >= 2 && trimmed.startsWith("'") && trimmed.endsWith("'")) {
		const inner = trimmed.slice(1, -1);
		// Ensure there are no unescaped lone single quotes inside
		let out = '';
		for (let i = 0; i < inner.length; i++) {
			if (inner[i] === "'") {
				if (inner[i + 1] === "'") {
					out += "'";
					i++;
				} else {
					throw new SyntaxError('Unescaped single quote in YAML single-quoted string');
				}
			} else {
				out += inner[i];
			}
		}
		return out;
	}
	if (trimmed.length >= 2 && trimmed.startsWith('"') && trimmed.endsWith('"')) {
		return JSON.parse(trimmed) as string;
	}
	throw new SyntaxError('Not a quoted YAML scalar');
}

/**
 * Lightweight YAML scalar/document parser for JSONPatch blocks and unquoted command fallbacks.
 * Supports block sequences of mappings (common YAML JSONPatch syntax), plain scalars,
 * quoted scalars, booleans, null, and numbers.
 */
export function parseYamlScalar(raw: string): unknown {
	const trimmed = raw.trim();
	if (trimmed === '') return null;
	if (trimmed === 'null' || trimmed === '~' || trimmed === 'Null' || trimmed === 'NULL')
		return null;
	if (trimmed === 'true' || trimmed === 'True' || trimmed === 'TRUE') return true;
	if (trimmed === 'false' || trimmed === 'False' || trimmed === 'FALSE') return false;
	if (
		(trimmed.startsWith("'") && trimmed.endsWith("'")) ||
		(trimmed.startsWith('"') && trimmed.endsWith('"'))
	) {
		try {
			return parseYamlQuotedString(trimmed);
		} catch {
			// Fall through
		}
	}
	if (
		(trimmed.startsWith('{') && trimmed.endsWith('}')) ||
		(trimmed.startsWith('[') && trimmed.endsWith(']'))
	) {
		try {
			return JSON.parse(trimmed);
		} catch {
			return parseJson5(trimmed);
		}
	}
	if (/^[+-]?(?:0|[1-9]\d*)(?:\.\d+)?(?:[eE][+-]?\d+)?$/.test(trimmed)) {
		const n = Number(trimmed);
		if (Number.isFinite(n)) return n;
	}
	return trimmed;
}

export function parseYamlLite(content: string): unknown {
	const trimmed = content.trim();
	if (!trimmed) return null;

	// Fast path for JSON/JSON5 scalars or flow collections
	if (
		trimmed.startsWith('[') ||
		trimmed.startsWith('{') ||
		trimmed.startsWith('"') ||
		trimmed.startsWith("'")
	) {
		return parseJson5(trimmed);
	}

	const rawLines = content.replace(/\r\n/g, '\n').split('\n');
	const lines: Array<{ indent: number; text: string }> = [];
	for (const rawLine of rawLines) {
		const stripped = stripYamlComment(rawLine);
		if (!stripped.trim()) continue;
		const indent = stripped.match(/^\s*/)?.[0].length ?? 0;
		lines.push({ indent, text: stripped.trim() });
	}
	if (lines.length === 0) return null;

	let idx = 0;

	function parseBlock(minIndent: number): unknown {
		if (idx >= lines.length) return null;
		const first = lines[idx];
		if (first.indent < minIndent) return null;
		if (first.text === '-' || first.text.startsWith('- ')) {
			return parseSeq(first.indent);
		}
		if (splitYamlMapping(first.text) !== null) {
			return parseMap(first.indent);
		}
		idx++;
		return parseYamlScalar(first.text);
	}

	function parseSeq(baseIndent: number): unknown[] {
		const arr: unknown[] = [];
		while (idx < lines.length && lines[idx].indent === baseIndent) {
			const line = lines[idx];
			if (!(line.text === '-' || line.text.startsWith('- '))) break;
			const afterDash = line.text === '-' ? '' : line.text.slice(2).trim();
			idx++;
			if (!afterDash) {
				arr.push(
					idx < lines.length && lines[idx].indent > baseIndent
						? parseBlock(lines[idx].indent)
						: null
				);
				continue;
			}
			const pair = splitYamlMapping(afterDash);
			if (pair) {
				const obj: Record<string, unknown> = {};
				const itemIndent = baseIndent + 2;
				if (pair.value === '') {
					obj[pair.key] =
						idx < lines.length && lines[idx].indent > baseIndent
							? parseBlock(lines[idx].indent)
							: null;
				} else {
					obj[pair.key] = parseYamlScalar(pair.value);
				}
				while (idx < lines.length && lines[idx].indent >= itemIndent) {
					if (lines[idx].indent > itemIndent) break;
					const subPair = splitYamlMapping(lines[idx].text);
					if (!subPair) break;
					idx++;
					if (subPair.value === '') {
						obj[subPair.key] =
							idx < lines.length && lines[idx].indent > itemIndent
								? parseBlock(lines[idx].indent)
								: null;
					} else {
						obj[subPair.key] = parseYamlScalar(subPair.value);
					}
				}
				arr.push(obj);
			} else {
				arr.push(parseYamlScalar(afterDash));
			}
		}
		return arr;
	}

	function parseMap(baseIndent: number): Record<string, unknown> {
		const obj: Record<string, unknown> = {};
		while (idx < lines.length && lines[idx].indent === baseIndent) {
			const pair = splitYamlMapping(lines[idx].text);
			if (!pair) break;
			idx++;
			if (pair.value === '') {
				obj[pair.key] =
					idx < lines.length && lines[idx].indent > baseIndent
						? parseBlock(lines[idx].indent)
						: null;
			} else {
				obj[pair.key] = parseYamlScalar(pair.value);
			}
		}
		return obj;
	}

	const result = parseBlock(lines[0].indent);
	if (idx < lines.length) {
		throw new SyntaxError(`Unexpected YAML content at line '${lines[idx].text}'`);
	}
	return result;
}

function stripYamlComment(line: string): string {
	let quote = '';
	for (let i = 0; i < line.length; i++) {
		const ch = line[i];
		if (quote) {
			if (quote === '"' && ch === '\\') {
				i++;
			} else if (quote === "'" && ch === "'" && line[i + 1] === "'") {
				i++;
			} else if (ch === quote) {
				quote = '';
			}
		} else if (ch === '"' || ch === "'") {
			quote = ch;
		} else if (ch === '#' && (i === 0 || /\s/.test(line[i - 1]))) {
			return line.slice(0, i);
		}
	}
	return line;
}

function splitYamlMapping(text: string): { key: string; value: string } | null {
	let quote = '';
	for (let i = 0; i < text.length; i++) {
		const ch = text[i];
		if (quote) {
			if (quote === '"' && ch === '\\') i++;
			else if (quote === "'" && ch === "'" && text[i + 1] === "'") i++;
			else if (ch === quote) quote = '';
		} else if (ch === '"' || ch === "'") {
			quote = ch;
		} else if (ch === ':' && (i + 1 === text.length || /\s/.test(text[i + 1]))) {
			const rawKey = text.slice(0, i).trim();
			if (!rawKey) return null;
			let key = rawKey;
			if (
				(rawKey.startsWith('"') && rawKey.endsWith('"')) ||
				(rawKey.startsWith("'") && rawKey.endsWith("'"))
			) {
				try {
					key = parseYamlQuotedString(rawKey);
				} catch {
					key = rawKey.slice(1, -1);
				}
			}
			return { key, value: text.slice(i + 1).trim() };
		}
	}
	return null;
}

/**
 * Parses a structured update payload (JSON, JSON5, or simple YAML) matching upstream parseString().
 */
export function parseStructuredString(content: string): unknown {
	const trimmed = content.trim();
	const jsonFirst = /^[[{]/s.test(trimmed);
	const tryJson = () => {
		try {
			return JSON.parse(trimmed);
		} catch {
			return parseJson5(trimmed);
		}
	};
	if (jsonFirst) {
		try {
			return tryJson();
		} catch {
			return parseYamlLite(content);
		}
	}
	try {
		return parseYamlLite(content);
	} catch {
		return tryJson();
	}
}

function createReadOnlyMathNamespace(
	source: Record<string, unknown>,
	names: readonly string[]
): Readonly<Record<string, unknown>> {
	const ns: Record<string, unknown> = {};
	for (const name of names) {
		const value = source[name];
		ns[name] = typeof value === 'function' ? value.bind(source) : value;
	}
	return Object.freeze(ns);
}

const SAFE_JS_MATH = createReadOnlyMathNamespace(
	Math as unknown as Record<string, unknown>,
	Object.getOwnPropertyNames(Math)
);

const SAFE_MATHJS_FUNCS: Record<string, (...args: number[]) => number> = {
	abs: Math.abs,
	acos: Math.acos,
	acosh: Math.acosh,
	asin: Math.asin,
	asinh: Math.asinh,
	atan: Math.atan,
	atan2: Math.atan2,
	atanh: Math.atanh,
	ceil: Math.ceil,
	cos: Math.cos,
	cosh: Math.cosh,
	cube: (x: number) => x * x * x,
	exp: Math.exp,
	expm1: Math.expm1,
	floor: Math.floor,
	hypot: Math.hypot,
	log: Math.log,
	log10: Math.log10,
	log1p: Math.log1p,
	log2: Math.log2,
	max: Math.max,
	min: Math.min,
	mod: (a: number, b: number) => ((a % b) + b) % b,
	pow: Math.pow,
	round: Math.round,
	sign: Math.sign,
	sin: Math.sin,
	sinh: Math.sinh,
	sqrt: Math.sqrt,
	square: (x: number) => x * x,
	sum: (...args: number[]) => args.reduce((acc, v) => acc + v, 0),
	tan: Math.tan,
	tanh: Math.tanh
};

const SAFE_MATHJS_CONSTS: Record<string, number> = {
	e: Math.E,
	pi: Math.PI,
	tau: Math.PI * 2,
	PI: Math.PI,
	E: Math.E
};

/**
 * Pure-TS safe arithmetic expression evaluator (no eval / new Function).
 * Supports + - * / % ^, parentheses, unary +/-, numeric literals,
 * Math.<fn/const>, math.<fn/const>, and bare math helpers (sqrt, floor, min, max, etc.).
 * Returns null if the input is not a pure numeric expression.
 */
export function safeEvalMath(expr: string): number | null {
	const trimmed = expr.trim();
	if (!trimmed) return null;
	// Avoid evaluating plain identifiers or assignments (e.g. 'hello', 'Math.random = 0')
	if (/^[a-zA-Z_]+$/.test(trimmed)) return null;
	if (trimmed.includes('=')) return null;

	let pos = 0;
	const len = trimmed.length;

	function skipWs(): void {
		while (pos < len && /\s/.test(trimmed[pos])) pos++;
	}

	function parseNumber(): number | null {
		skipWs();
		const start = pos;
		let hasDigits = false;
		while (pos < len && /[0-9]/.test(trimmed[pos])) {
			hasDigits = true;
			pos++;
		}
		if (trimmed[pos] === '.') {
			pos++;
			while (pos < len && /[0-9]/.test(trimmed[pos])) {
				hasDigits = true;
				pos++;
			}
		}
		if (!hasDigits) return null;
		if (trimmed[pos] === 'e' || trimmed[pos] === 'E') {
			pos++;
			if (trimmed[pos] === '+' || trimmed[pos] === '-') pos++;
			const expStart = pos;
			while (pos < len && /[0-9]/.test(trimmed[pos])) pos++;
			if (pos === expStart) return null;
		}
		const n = Number(trimmed.slice(start, pos));
		return Number.isFinite(n) ? n : null;
	}

	function parseIdent(): string {
		const start = pos;
		while (pos < len && /[a-zA-Z0-9_]/.test(trimmed[pos])) pos++;
		return trimmed.slice(start, pos);
	}

	function parsePrimary(): number | null {
		skipWs();
		if (pos >= len) return null;
		const ch = trimmed[pos];
		if (ch === '(') {
			pos++;
			const val = parseAddSub();
			if (val === null) return null;
			skipWs();
			if (trimmed[pos] !== ')') return null;
			pos++;
			return val;
		}
		if (/[0-9.]/.test(ch)) {
			return parseNumber();
		}
		if (/[a-zA-Z_]/.test(ch)) {
			const name = parseIdent();
			skipWs();
			let member: string | null = null;
			if (trimmed[pos] === '.') {
				pos++;
				member = parseIdent();
				skipWs();
			}
			if (trimmed[pos] === '(') {
				let fn: ((...args: number[]) => number) | undefined;
				if (name === 'Math' && member && typeof SAFE_JS_MATH[member] === 'function') {
					fn = SAFE_JS_MATH[member] as (...args: number[]) => number;
				} else if (
					name === 'math' &&
					member &&
					Object.prototype.hasOwnProperty.call(SAFE_MATHJS_FUNCS, member)
				) {
					fn = SAFE_MATHJS_FUNCS[member];
				} else if (!member && Object.prototype.hasOwnProperty.call(SAFE_MATHJS_FUNCS, name)) {
					fn = SAFE_MATHJS_FUNCS[name];
				}
				if (!fn) return null;
				pos++; // '('
				const args: number[] = [];
				skipWs();
				if (trimmed[pos] !== ')') {
					while (true) {
						const arg = parseAddSub();
						if (arg === null) return null;
						args.push(arg);
						skipWs();
						if (trimmed[pos] === ',') {
							pos++;
							continue;
						}
						if (trimmed[pos] === ')') break;
						return null;
					}
				}
				pos++; // ')'
				const res = fn(...args);
				return typeof res === 'number' && Number.isFinite(res) ? res : null;
			}
			// Constants
			if (name === 'Math' && member && typeof SAFE_JS_MATH[member] === 'number') {
				return SAFE_JS_MATH[member] as number;
			}
			if (
				name === 'math' &&
				member &&
				Object.prototype.hasOwnProperty.call(SAFE_MATHJS_CONSTS, member)
			) {
				return SAFE_MATHJS_CONSTS[member];
			}
			if (!member && Object.prototype.hasOwnProperty.call(SAFE_MATHJS_CONSTS, name)) {
				return SAFE_MATHJS_CONSTS[name];
			}
			return null;
		}
		return null;
	}

	function parseUnary(): number | null {
		skipWs();
		if (trimmed[pos] === '+') {
			pos++;
			return parseUnary();
		}
		if (trimmed[pos] === '-') {
			pos++;
			const v = parseUnary();
			return v === null ? null : -v;
		}
		return parsePrimary();
	}

	function parsePow(): number | null {
		const base = parseUnary();
		if (base === null) return null;
		skipWs();
		if (trimmed[pos] === '^') {
			pos++;
			const exp = parsePow();
			if (exp === null) return null;
			const res = Math.pow(base, exp);
			return Number.isFinite(res) ? res : null;
		}
		return base;
	}

	function parseMulDiv(): number | null {
		let left = parsePow();
		if (left === null) return null;
		while (true) {
			skipWs();
			const op = trimmed[pos];
			if (op !== '*' && op !== '/' && op !== '%') break;
			pos++;
			const right = parsePow();
			if (right === null) return null;
			if (op === '*') left = left * right;
			else if (op === '/') left = left / right;
			else left = left % right;
			if (!Number.isFinite(left)) return null;
		}
		return left;
	}

	function parseAddSub(): number | null {
		let left = parseMulDiv();
		if (left === null) return null;
		while (true) {
			skipWs();
			const op = trimmed[pos];
			if (op !== '+' && op !== '-') break;
			pos++;
			const right = parseMulDiv();
			if (right === null) return null;
			left = op === '+' ? left + right : left - right;
			if (!Number.isFinite(left)) return null;
		}
		return left;
	}

	const result = parseAddSub();
	skipWs();
	if (result === null || pos !== len) return null;
	return parseFloat(result.toPrecision(12));
}
