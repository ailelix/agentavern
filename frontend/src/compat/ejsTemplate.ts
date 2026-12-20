import { compatReport } from '../lib/compatReport.ts';
import type { CompatRenderRequest, CompatRenderResponse } from '../lib/types.ts';

export type EjsTemplateFeatures = Record<string, unknown>;

export interface EjsEvalOptions {
	dryRun?: boolean;
	save?: boolean;
}

export interface EjsJsonPatchOp {
	op: 'add' | 'remove' | 'replace' | 'move' | 'copy' | 'test' | string;
	path: string;
	value?: unknown;
	from?: string;
}

export interface EjsInjectionRecord {
	content: string;
	meta?: Record<string, unknown>;
}

export interface EjsInjectionSession {
	injections: EjsInjectionRecord[];
	add: (content: string, meta?: Record<string, unknown>) => void;
	list: () => EjsInjectionRecord[];
	clear: () => void;
	dispose: () => void;
	readonly disposed: boolean;
}

export interface EjsFinalizationRegistry {
	register: (fn: () => void | Promise<void>) => void;
	unregister: (fn: () => void | Promise<void>) => void;
	run: () => Promise<void>;
	clear: () => void;
	readonly size: number;
}

export interface EjsTemplateDeps {
	getChatId: () => number;
	renderChatEjs: (chatId: number, req: CompatRenderRequest) => Promise<CompatRenderResponse>;
	flushWrites: () => Promise<void>;
	getVariables?: (
		scope: 'global' | 'character' | 'chat' | 'message',
		messageId?: number
	) => Record<string, unknown>;
	getInitialVariables?: () => Record<string, unknown>;
	getCharName?: () => string;
	getUserName?: () => string;
	getCardName?: () => string;
}

export interface EjsTemplateGlobal {
	evalTemplate: (
		code: string,
		context?: Record<string, unknown>,
		options?: EjsEvalOptions
	) => Promise<string>;
	compileTemplate: (
		code: string,
		options?: EjsEvalOptions
	) => (context?: Record<string, unknown>) => Promise<string>;
	prepareContext: (
		context?: Record<string, unknown>,
		end?: number
	) => Promise<Record<string, unknown>>;
	getSyntaxErrorInfo: (code: string, maxLines?: number) => string | null;
	setFeatures: (features: EjsTemplateFeatures) => EjsTemplateFeatures;
	getFeatures: () => EjsTemplateFeatures;
	resetFeatures: () => EjsTemplateFeatures;
	allVariables: (end?: number) => Record<string, unknown>;
	saveVariables: () => Promise<void>;
	refreshWorldInfo: () => Promise<void>;
	createInjectionSession: () => EjsInjectionSession;
	finalization: EjsFinalizationRegistry;
	readonly defines: Record<string, unknown>;
	readonly initialVariables: Record<string, unknown>;
	parseJSON: (raw: string) => unknown;
	jsonPatch: (dest: unknown, ops: EjsJsonPatchOp[]) => unknown;
}

const DEFAULT_FEATURES: Readonly<EjsTemplateFeatures> = Object.freeze({
	enabled: true,
	cache_enabled: true,
	generate_enabled: true,
	render_enabled: true,
	with_context_disabled: false
});

const FORBIDDEN_KEYS = new Set(['__proto__', 'constructor', 'prototype']);

function deepClone<T>(value: T): T {
	if (value === null || typeof value !== 'object') {
		return value;
	}
	if (typeof structuredClone === 'function') {
		try {
			return structuredClone(value);
		} catch {
			// Fall through to manual JSON-safe cloning for objects containing non-cloneable fields.
		}
	}
	return cloneFallback(value) as T;
}

function cloneFallback(value: unknown, seen = new WeakMap<object, unknown>()): unknown {
	if (value === null || typeof value !== 'object') {
		return value;
	}
	if (seen.has(value as object)) {
		return seen.get(value as object);
	}
	if (Array.isArray(value)) {
		const out: unknown[] = [];
		seen.set(value, out);
		for (let i = 0; i < value.length; i++) {
			out.push(cloneFallback(value[i], seen));
		}
		return out;
	}
	const out: Record<string, unknown> = {};
	seen.set(value as object, out);
	for (const [k, v] of Object.entries(value as Record<string, unknown>)) {
		if (FORBIDDEN_KEYS.has(k)) continue;
		out[k] = cloneFallback(v, seen);
	}
	return out;
}

function toJsonSnapshot(value: unknown): unknown {
	if (value === null || value === undefined) return value;
	if (typeof value === 'number' || typeof value === 'string' || typeof value === 'boolean') {
		return value;
	}
	if (typeof value === 'function' || typeof value === 'symbol' || typeof value === 'bigint') {
		return undefined;
	}
	try {
		return JSON.parse(JSON.stringify(value));
	} catch {
		return cloneJsonSafe(value, new WeakSet());
	}
}

function cloneJsonSafe(value: unknown, seen: WeakSet<object>): unknown {
	if (value === null || typeof value !== 'object') {
		if (typeof value === 'function' || typeof value === 'symbol' || typeof value === 'bigint') {
			return undefined;
		}
		return value;
	}
	if (seen.has(value as object)) return undefined;
	seen.add(value as object);
	if (Array.isArray(value)) {
		return value.map((item) => {
			const cloned = cloneJsonSafe(item, seen);
			return cloned === undefined ? null : cloned;
		});
	}
	const out: Record<string, unknown> = {};
	for (const [k, v] of Object.entries(value as Record<string, unknown>)) {
		if (FORBIDDEN_KEYS.has(k)) continue;
		const cloned = cloneJsonSafe(v, seen);
		if (cloned !== undefined) {
			out[k] = cloned;
		}
	}
	return out;
}

function getLineCol(text: string, offset: number): { line: number; col: number } {
	let line = 1;
	let col = 1;
	for (let i = 0; i < offset && i < text.length; i++) {
		if (text[i] === '\n') {
			line += 1;
			col = 1;
		} else {
			col += 1;
		}
	}
	return { line, col };
}

function formatSyntaxPreview(
	code: string,
	offset: number,
	message: string,
	maxLines = 5
): string {
	const limit = Math.max(1, Math.floor(maxLines));
	const { line, col } = getLineCol(code, offset);
	const lines = code.split(/\r?\n/);
	const half = Math.floor((limit - 1) / 2);
	let startLine = Math.max(1, line - half);
	let endLine = Math.min(lines.length, startLine + limit - 1);
	if (endLine - startLine + 1 < limit) {
		startLine = Math.max(1, endLine - limit + 1);
	}

	const width = String(endLine).length;
	const out = [`${message} (line ${line}, column ${col})`];
	for (let ln = startLine; ln <= endLine; ln++) {
		const marker = ln === line ? '>' : ' ';
		const num = String(ln).padStart(width, ' ');
		out.push(`${marker} ${num} | ${lines[ln - 1] ?? ''}`);
		if (ln === line) {
			out.push(`  ${' '.repeat(width)} | ${' '.repeat(Math.max(0, col - 1))}^`);
		}
	}
	return out.join('\n');
}

/**
 * Lightweight structural checker for `<%` / `%>` tag pairing without pulling in an EJS compiler.
 * Returns a formatted error preview string on mismatch, or `null` when tags are balanced.
 */
export function getSyntaxErrorInfo(code: string, maxLines = 5): string | null {
	if (!code) return null;
	const n = code.length;
	let inTag = false;
	let openOffset = -1;
	let i = 0;

	while (i < n) {
		if (!inTag) {
			if (code[i] === '<' && code[i + 1] === '%') {
				inTag = true;
				openOffset = i;
				i += 2;
				// Skip optional EJS tag modifier (=, -, _, #)
				if (i < n && (code[i] === '=' || code[i] === '-' || code[i] === '_' || code[i] === '#')) {
					if (code[i] === '#') {
						// Comment tag runs directly until closing %>
						const closeIdx = code.indexOf('%>', i + 1);
						if (closeIdx === -1) {
							return formatSyntaxPreview(code, openOffset, 'Unclosed EJS comment tag "<%#"', maxLines);
						}
						inTag = false;
						openOffset = -1;
						i = closeIdx + 2;
						continue;
					}
					i += 1;
				}
				continue;
			}
			if (code[i] === '%' && code[i + 1] === '>') {
				return formatSyntaxPreview(code, i, 'Unexpected closing EJS tag "%>"', maxLines);
			}
			i += 1;
			continue;
		}

		// Inside an open <% ... %> tag: skip strings and JS comments so embedded %> does not false-trigger.
		const ch = code[i];
		if (ch === "'" || ch === '"' || ch === '`') {
			const quote = ch;
			i += 1;
			while (i < n) {
				if (code[i] === '\\') {
					i += 2;
					continue;
				}
				if (code[i] === quote) {
					i += 1;
					break;
				}
				i += 1;
			}
			continue;
		}
		if (ch === '/' && code[i + 1] === '/') {
			i += 2;
			while (i < n && code[i] !== '\n') i += 1;
			continue;
		}
		if (ch === '/' && code[i + 1] === '*') {
			const endComment = code.indexOf('*/', i + 2);
			i = endComment === -1 ? n : endComment + 2;
			continue;
		}
		if (ch === '<' && code[i + 1] === '%') {
			return formatSyntaxPreview(code, i, 'Nested or unclosed opening EJS tag "<%"', maxLines);
		}
		if (ch === '%' && code[i + 1] === '>') {
			inTag = false;
			openOffset = -1;
			i += 2;
			continue;
		}
		i += 1;
	}

	if (inTag) {
		return formatSyntaxPreview(code, openOffset, 'Unclosed EJS tag "<%"', maxLines);
	}
	return null;
}

function isIdentStart(ch: string): boolean {
	return /[A-Za-z_$]/.test(ch);
}

function isIdentPart(ch: string): boolean {
	return /[A-Za-z0-9_$]/.test(ch);
}

function escapeDoubleQuotedBody(content: string): string {
	let out = '';
	for (let i = 0; i < content.length; i++) {
		const ch = content[i];
		if (ch === '\\' && i + 1 < content.length) {
			const next = content[i + 1];
			if (next === "'") {
				out += "'";
			} else if (next === '\n') {
				// JSON5 line continuation
			} else if (next === '\r') {
				if (content[i + 2] === '\n') i += 1;
			} else {
				out += ch + next;
			}
			i += 1;
		} else if (ch === '"') {
			out += '\\"';
		} else if (ch === '\n') {
			out += '\\n';
		} else if (ch === '\r') {
			out += '\\r';
		} else if (ch === '\t') {
			out += '\\t';
		} else {
			out += ch;
		}
	}
	return out;
}

/**
 * Tolerant JSON parser supporting standard JSON plus common JSON5 features:
 * line/block comments, single-quoted strings, unquoted object keys, and trailing commas.
 */
export function parseJSON(raw: string): unknown {
	try {
		return JSON.parse(raw);
	} catch {
		// Fall through to JSON5 normalization.
	}

	const n = raw.length;
	let out = '';
	let i = 0;

	const skipWsAndComments = (pos: number): number => {
		while (pos < n) {
			const c = raw[pos];
			if (c === ' ' || c === '\t' || c === '\r' || c === '\n') {
				pos += 1;
				continue;
			}
			if (c === '/' && raw[pos + 1] === '/') {
				pos += 2;
				while (pos < n && raw[pos] !== '\n') pos += 1;
				continue;
			}
			if (c === '/' && raw[pos + 1] === '*') {
				const end = raw.indexOf('*/', pos + 2);
				if (end === -1) {
					throw new SyntaxError('Unterminated block comment in JSON input');
				}
				pos = end + 2;
				continue;
			}
			break;
		}
		return pos;
	};

	const stack: string[] = [];

	while (i < n) {
		const ch = raw[i];
		if (ch === ' ' || ch === '\t' || ch === '\r' || ch === '\n') {
			out += ch;
			i += 1;
			continue;
		}
		if (ch === '/' && raw[i + 1] === '/') {
			i += 2;
			while (i < n && raw[i] !== '\n') i += 1;
			continue;
		}
		if (ch === '/' && raw[i + 1] === '*') {
			const end = raw.indexOf('*/', i + 2);
			if (end === -1) {
				throw new SyntaxError('Unterminated block comment in JSON input');
			}
			i = end + 2;
			continue;
		}
		if (ch === '"') {
			let j = i + 1;
			while (j < n) {
				if (raw[j] === '\\') {
					j += 2;
					continue;
				}
				if (raw[j] === '"') {
					j += 1;
					break;
				}
				j += 1;
			}
			out += raw.slice(i, j);
			i = j;
			continue;
		}
		if (ch === "'") {
			let j = i + 1;
			let closed = false;
			while (j < n) {
				if (raw[j] === '\\') {
					j += 2;
					continue;
				}
				if (raw[j] === "'") {
					closed = true;
					break;
				}
				j += 1;
			}
			if (!closed) {
				throw new SyntaxError('Unterminated single-quoted string in JSON input');
			}
			out += `"${escapeDoubleQuotedBody(raw.slice(i + 1, j))}"`;
			i = j + 1;
			continue;
		}
		if (ch === ',') {
			const nextPos = skipWsAndComments(i + 1);
			if (raw[nextPos] === '}' || raw[nextPos] === ']') {
				i += 1;
				continue;
			}
			out += ch;
			i += 1;
			continue;
		}
		if (ch === '{' || ch === '[') {
			stack.push(ch);
			out += ch;
			i += 1;
			continue;
		}
		if (ch === '}' || ch === ']') {
			stack.pop();
			out += ch;
			i += 1;
			continue;
		}
		if (stack[stack.length - 1] === '{' && isIdentStart(ch)) {
			let j = i + 1;
			while (j < n && isIdentPart(raw[j])) j += 1;
			const afterIdent = skipWsAndComments(j);
			if (raw[afterIdent] === ':') {
				out += JSON.stringify(raw.slice(i, j));
				i = j;
				continue;
			}
		}
		out += ch;
		i += 1;
	}

	return JSON.parse(out);
}

function parseJsonPointer(path: string): string[] {
	if (path === '') return [];
	if (!path.startsWith('/')) {
		throw new Error(`Invalid JSON Pointer "${path}": must be empty or start with "/"`);
	}
	return path
		.slice(1)
		.split('/')
		.map((seg) => seg.replace(/~1/g, '/').replace(/~0/g, '~'));
}

function assertSafeKey(key: string): void {
	if (FORBIDDEN_KEYS.has(key)) {
		throw new Error(`Refusing JSON Patch operation on forbidden key "${key}"`);
	}
}

function parseArrayIndex(token: string, length: number, allowAppend: boolean): number {
	if (token === '-' && allowAppend) return length;
	if (!/^(0|[1-9]\d*)$/.test(token)) {
		throw new Error(`Invalid array index "${token}"`);
	}
	const idx = Number(token);
	const max = allowAppend ? length : length - 1;
	if (idx < 0 || idx > max) {
		throw new Error(`Array index ${idx} out of bounds (length ${length})`);
	}
	return idx;
}

function resolveParent(root: unknown, tokens: string[]): { parent: unknown; key: string } {
	let current: unknown = root;
	for (let i = 0; i < tokens.length - 1; i++) {
		const token = tokens[i];
		if (Array.isArray(current)) {
			const idx = parseArrayIndex(token, current.length, false);
			current = current[idx];
		} else if (current !== null && typeof current === 'object') {
			assertSafeKey(token);
			if (!Object.prototype.hasOwnProperty.call(current, token)) {
				throw new Error(`Parent path segment "${token}" does not exist`);
			}
			current = (current as Record<string, unknown>)[token];
		} else {
			throw new Error(`Cannot traverse segment "${token}" on non-container value`);
		}
	}
	const key = tokens[tokens.length - 1];
	assertSafeKey(key);
	return { parent: current, key };
}

function getAtPointer(root: unknown, tokens: string[]): { exists: boolean; value: unknown } {
	let current: unknown = root;
	for (const token of tokens) {
		if (Array.isArray(current)) {
			if (!/^(0|[1-9]\d*)$/.test(token)) return { exists: false, value: undefined };
			const idx = Number(token);
			if (idx < 0 || idx >= current.length) return { exists: false, value: undefined };
			current = current[idx];
		} else if (current !== null && typeof current === 'object') {
			if (FORBIDDEN_KEYS.has(token) || !Object.prototype.hasOwnProperty.call(current, token)) {
				return { exists: false, value: undefined };
			}
			current = (current as Record<string, unknown>)[token];
		} else {
			return { exists: false, value: undefined };
		}
	}
	return { exists: true, value: current };
}

function jsonEqual(a: unknown, b: unknown): boolean {
	if (a === b) return true;
	if (a === null || b === null || typeof a !== 'object' || typeof b !== 'object') {
		return false;
	}
	const aIsArr = Array.isArray(a);
	const bIsArr = Array.isArray(b);
	if (aIsArr !== bIsArr) return false;
	if (aIsArr && bIsArr) {
		if (a.length !== b.length) return false;
		for (let i = 0; i < a.length; i++) {
			if (!jsonEqual(a[i], b[i])) return false;
		}
		return true;
	}
	const aObj = a as Record<string, unknown>;
	const bObj = b as Record<string, unknown>;
	const aKeys = Object.keys(aObj);
	const bKeys = Object.keys(bObj);
	if (aKeys.length !== bKeys.length) return false;
	for (const k of aKeys) {
		if (!Object.prototype.hasOwnProperty.call(bObj, k)) return false;
		if (!jsonEqual(aObj[k], bObj[k])) return false;
	}
	return true;
}

function applyAdd(root: unknown, tokens: string[], value: unknown): unknown {
	const clonedValue = deepClone(value);
	if (tokens.length === 0) return clonedValue;
	const { parent, key } = resolveParent(root, tokens);
	if (Array.isArray(parent)) {
		const idx = parseArrayIndex(key, parent.length, true);
		parent.splice(idx, 0, clonedValue);
	} else if (parent !== null && typeof parent === 'object') {
		(parent as Record<string, unknown>)[key] = clonedValue;
	} else {
		throw new Error('Cannot apply "add" on non-container parent');
	}
	return root;
}

function applyRemove(root: unknown, tokens: string[]): unknown {
	if (tokens.length === 0) {
		throw new Error('Cannot remove root document');
	}
	const { parent, key } = resolveParent(root, tokens);
	if (Array.isArray(parent)) {
		const idx = parseArrayIndex(key, parent.length, false);
		parent.splice(idx, 1);
	} else if (parent !== null && typeof parent === 'object') {
		if (!Object.prototype.hasOwnProperty.call(parent, key)) {
			throw new Error(`Path segment "${key}" does not exist for "remove"`);
		}
		delete (parent as Record<string, unknown>)[key];
	} else {
		throw new Error('Cannot apply "remove" on non-container parent');
	}
	return root;
}

function applyReplace(root: unknown, tokens: string[], value: unknown): unknown {
	const clonedValue = deepClone(value);
	if (tokens.length === 0) return clonedValue;
	const { parent, key } = resolveParent(root, tokens);
	if (Array.isArray(parent)) {
		const idx = parseArrayIndex(key, parent.length, false);
		parent[idx] = clonedValue;
	} else if (parent !== null && typeof parent === 'object') {
		if (!Object.prototype.hasOwnProperty.call(parent, key)) {
			throw new Error(`Path segment "${key}" does not exist for "replace"`);
		}
		(parent as Record<string, unknown>)[key] = clonedValue;
	} else {
		throw new Error('Cannot apply "replace" on non-container parent');
	}
	return root;
}

/**
 * Immutable RFC 6902 JSON Patch implementation.
 * Deep-clones `dest` before applying `add`, `remove`, `replace`, `move`, `copy`, or `test` ops.
 */
export function jsonPatch(dest: unknown, ops: EjsJsonPatchOp[]): unknown {
	let doc = deepClone(dest);

	for (const op of ops) {
		if (!op || typeof op !== 'object') {
			throw new Error('Invalid JSON Patch operation');
		}
		const tokens = parseJsonPointer(op.path);

		switch (op.op) {
			case 'add':
				doc = applyAdd(doc, tokens, op.value);
				break;
			case 'remove':
				doc = applyRemove(doc, tokens);
				break;
			case 'replace':
				doc = applyReplace(doc, tokens, op.value);
				break;
			case 'copy': {
				if (typeof op.from !== 'string') {
					throw new Error('JSON Patch "copy" requires a string "from" pointer');
				}
				const fromTokens = parseJsonPointer(op.from);
				const found = getAtPointer(doc, fromTokens);
				if (!found.exists) {
					throw new Error(`JSON Patch "copy" source "${op.from}" does not exist`);
				}
				doc = applyAdd(doc, tokens, found.value);
				break;
			}
			case 'move': {
				if (typeof op.from !== 'string') {
					throw new Error('JSON Patch "move" requires a string "from" pointer');
				}
				const fromTokens = parseJsonPointer(op.from);
				const isProperPrefix =
					fromTokens.length < tokens.length && fromTokens.every((t, idx) => t === tokens[idx]);
				if (isProperPrefix) {
					throw new Error(`Cannot move "${op.from}" into its own descendant "${op.path}"`);
				}
				const found = getAtPointer(doc, fromTokens);
				if (!found.exists) {
					throw new Error(`JSON Patch "move" source "${op.from}" does not exist`);
				}
				if (op.from === op.path) {
					break;
				}
				const moved = deepClone(found.value);
				doc = applyRemove(doc, fromTokens);
				doc = applyAdd(doc, tokens, moved);
				break;
			}
			case 'test': {
				const found = getAtPointer(doc, tokens);
				if (!found.exists || !jsonEqual(found.value, op.value)) {
					throw new Error(`JSON Patch "test" failed at path "${op.path}"`);
				}
				break;
			}
			default:
				throw new Error(`Unsupported JSON Patch operation "${op.op}"`);
		}
	}

	return doc;
}

export function createEjsTemplateGlobal(deps: EjsTemplateDeps): EjsTemplateGlobal {
	let features: EjsTemplateFeatures = { ...DEFAULT_FEATURES };
	const finalizationCallbacks = new Set<() => void | Promise<void>>();

	const allVariables = (end?: number): Record<string, unknown> => {
		const merged: Record<string, unknown> = {};
		const read = deps.getVariables;
		if (read) {
			for (const scope of ['global', 'character', 'chat', 'message'] as const) {
				const scopeVars = scope === 'message' ? read(scope, end) : read(scope);
				if (scopeVars && typeof scopeVars === 'object') {
					for (const [k, v] of Object.entries(scopeVars)) {
						if (FORBIDDEN_KEYS.has(k)) continue;
						merged[k] = toJsonSnapshot(v);
					}
				}
			}
		}
		return merged;
	};

	const evalTemplate = async (
		code: string,
		context?: Record<string, unknown>,
		options?: EjsEvalOptions
	): Promise<string> => {
		const req: CompatRenderRequest = {
			eval_code: code,
			save: options?.save ?? false
		};
		if (options?.dryRun !== undefined) {
			req.dry_run = options.dryRun;
		}
		if (context !== undefined) {
			req.extra_context = toJsonSnapshot(context) as Record<string, unknown>;
		}
		const res = await deps.renderChatEjs(deps.getChatId(), req);
		if (res.error) {
			throw new Error(res.error);
		}
		return res.eval_result ?? '';
	};

	const prepareContext = async (
		context?: Record<string, unknown>,
		end?: number
	): Promise<Record<string, unknown>> => {
		const snapshot: Record<string, unknown> = {
			...allVariables(end)
		};
		const charName = deps.getCharName?.();
		const userName = deps.getUserName?.();
		if (charName !== undefined) {
			snapshot.char = charName;
			snapshot.name2 = charName;
		}
		if (userName !== undefined) {
			snapshot.user = userName;
			snapshot.name1 = userName;
		}
		if (context && typeof context === 'object') {
			const safeContext = toJsonSnapshot(context) as Record<string, unknown> | undefined;
			if (safeContext && typeof safeContext === 'object') {
				for (const [k, v] of Object.entries(safeContext)) {
					if (FORBIDDEN_KEYS.has(k)) continue;
					snapshot[k] = v;
				}
			}
		}
		return snapshot;
	};

	const createInjectionSession = (): EjsInjectionSession => {
		const injections: EjsInjectionRecord[] = [];
		let disposed = false;
		return {
			injections,
			add(content: string, meta?: Record<string, unknown>) {
				if (disposed) return;
				injections.push({ content, ...(meta !== undefined ? { meta: deepClone(meta) } : {}) });
			},
			list() {
				return injections.map((item) => deepClone(item));
			},
			clear() {
				injections.length = 0;
			},
			dispose() {
				disposed = true;
				injections.length = 0;
			},
			get disposed() {
				return disposed;
			}
		};
	};

	const finalization: EjsFinalizationRegistry = {
		register(fn) {
			finalizationCallbacks.add(fn);
		},
		unregister(fn) {
			finalizationCallbacks.delete(fn);
		},
		async run() {
			const tasks = Array.from(finalizationCallbacks);
			finalizationCallbacks.clear();
			for (const fn of tasks) {
				await fn();
			}
		},
		clear() {
			finalizationCallbacks.clear();
		},
		get size() {
			return finalizationCallbacks.size;
		}
	};

	return {
		evalTemplate,
		compileTemplate(code: string, options?: EjsEvalOptions) {
			return (context?: Record<string, unknown>) => evalTemplate(code, context, options);
		},
		prepareContext,
		getSyntaxErrorInfo,
		setFeatures(next: EjsTemplateFeatures) {
			if (next && typeof next === 'object') {
				for (const [k, v] of Object.entries(next)) {
					if (FORBIDDEN_KEYS.has(k)) continue;
					features[k] = v;
				}
			}
			return { ...features };
		},
		getFeatures() {
			return { ...features };
		},
		resetFeatures() {
			features = { ...DEFAULT_FEATURES };
			return { ...features };
		},
		allVariables,
		async saveVariables() {
			await deps.flushWrites();
		},
		async refreshWorldInfo() {
			const res = await deps.renderChatEjs(deps.getChatId(), { refresh_world_info: true });
			if (res.error) {
				throw new Error(res.error);
			}
		},
		createInjectionSession,
		finalization,
		get defines() {
			compatReport.recordUnimplemented(
				deps.getCardName?.() || 'EjsTemplate',
				'EjsTemplate.defines (live JS function references cannot cross HTTP boundary)'
			);
			return {};
		},
		get initialVariables() {
			const raw = deps.getInitialVariables?.() ?? {};
			return (toJsonSnapshot(raw) as Record<string, unknown>) ?? {};
		},
		parseJSON,
		jsonPatch
	};
}
