import { deepClone, deleteByPath, getByPath, parsePathSegments, setByPath } from './cache.ts';
import type { GenerateOptions } from './types.ts';

export interface ParsedXbEdgePrompt {
	role: 'system' | 'user' | 'assistant';
	content: string;
	count?: number;
}

const XB_ADDON_PLACEHOLDERS: Record<string, string[]> = {
	worldinfo: ['world_info_before', 'world_info_after'],
	world_info: ['world_info_before', 'world_info_after'],
	worldinfobefore: ['world_info_before'],
	world_info_before: ['world_info_before'],
	worldinfoafter: ['world_info_after'],
	world_info_after: ['world_info_after'],
	chathistory: ['chat_history'],
	chat_history: ['chat_history'],
	chardescription: ['char_description'],
	char_description: ['char_description'],
	charpersonality: ['char_personality'],
	char_personality: ['char_personality'],
	scenario: ['scenario'],
	personadescription: ['persona_description'],
	persona_description: ['persona_description'],
	dialogueexamples: ['dialogue_examples'],
	dialogue_examples: ['dialogue_examples'],
	userinput: ['user_input'],
	user_input: ['user_input']
};

export function normalizeXbRole(
	raw: string | undefined,
	fallback: 'system' | 'user' | 'assistant' = 'user'
): 'system' | 'user' | 'assistant' {
	const v = (raw ?? '').trim().toLowerCase();
	if (v === 'system' || v === 'sys') return 'system';
	if (v === 'assistant' || v === 'ai') return 'assistant';
	if (v === 'user') return 'user';
	return fallback;
}

/**
 * Parses `/xbgen` & `/xbgenraw` `top`/`bottom` edge values, supporting optional
 * role suffixes (`+sys`, `+system`, `+user`, `+assistant`, `+ai`) and count-only
 * forms like `+64+sys`.
 */
export function parseXbEdgePrompt(raw: string): ParsedXbEdgePrompt {
	let rest = raw.trim();
	let role: 'system' | 'user' | 'assistant' = 'system';
	const roleMatch = /\+(sys|system|user|assistant|ai)$/i.exec(rest);
	if (roleMatch) {
		role = normalizeXbRole(roleMatch[1], 'system');
		rest = rest.slice(0, roleMatch.index).trim();
	}
	const countMatch = /^\+(\d+)$/.exec(rest);
	if (countMatch) {
		return { role, content: '', count: Number(countMatch[1]) };
	}
	return { role, content: rest };
}

/** Maps LittleWhiteBox `/xbgenraw addon=...` identifiers to backend ordered_prompts placeholders. */
export function resolveXbAddonPlaceholders(addons: string[]): {
	placeholders: string[];
	includePreset: boolean;
} {
	const placeholders: string[] = [];
	const seen = new Set<string>();
	let includePreset = false;

	for (const rawName of addons) {
		const key = rawName.trim().toLowerCase();
		if (!key) continue;
		if (key === 'preset') {
			includePreset = true;
			continue;
		}
		const mapped = XB_ADDON_PLACEHOLDERS[key];
		if (!mapped) continue;
		for (const ph of mapped) {
			if (!seen.has(ph)) {
				seen.add(ph);
				placeholders.push(ph);
			}
		}
	}

	return { placeholders, includePreset };
}

/** Converts parsed `/xbgen` or `/xbgenraw` slash options into `GenerateOptions`. */
export function buildXbGenRequestOptions(opts: XbGenSlashOptions): GenerateOptions {
	const promptRole = normalizeXbRole(opts.as, 'user');
	const { placeholders, includePreset } = resolveXbAddonPlaceholders(opts.addon ?? []);
	const orderedPrompts: Array<
		string | { role: 'system' | 'user' | 'assistant'; content: string }
	> = [];
	const seenPlaceholders = new Set<string>();
	const pushPlaceholder = (ph: string) => {
		if (!seenPlaceholders.has(ph)) {
			seenPlaceholders.add(ph);
			orderedPrompts.push(ph);
		}
	};

	const topParsed = opts.top ? parseXbEdgePrompt(opts.top) : null;
	const bottomParsed = opts.bottom ? parseXbEdgePrompt(opts.bottom) : null;
	const wantsHistory = opts.position === 'history';
	const useOrderedPrompts =
		opts.mode === 'raw' ||
		wantsHistory ||
		placeholders.length > 0 ||
		Boolean(topParsed?.content) ||
		Boolean(bottomParsed?.content);

	if (useOrderedPrompts) {
		if (opts.system) {
			orderedPrompts.push({ role: 'system', content: opts.system });
		}
		if (topParsed?.content) {
			orderedPrompts.push({ role: topParsed.role, content: topParsed.content });
		}
		for (const ph of placeholders) {
			pushPlaceholder(ph);
		}
		if (wantsHistory) {
			pushPlaceholder('chat_history');
		}
		if (opts.prompt) {
			orderedPrompts.push({ role: promptRole, content: opts.prompt });
		}
		if (bottomParsed?.content) {
			orderedPrompts.push({ role: bottomParsed.role, content: bottomParsed.content });
		}
	}

	const maxTokens = opts.max_tokens ?? opts.length;
	return {
		generation_id: opts.id,
		user_input: opts.prompt,
		should_stream: !opts.nonstream,
		should_silence: opts.quiet,
		...(includePreset ? { preset_name: 'in_use' } : {}),
		...(useOrderedPrompts && orderedPrompts.length > 0 ? { ordered_prompts: orderedPrompts } : {}),
		...(opts.model ? { model: opts.model } : {}),
		...(opts.temperature !== undefined ? { temperature: opts.temperature } : {}),
		...(maxTokens !== undefined ? { max_tokens: maxTokens } : {}),
		...(opts.stop && opts.stop.length > 0 ? { stop: opts.stop } : {})
	};
}

export interface XbGenSlashOptions {
	mode: 'generate' | 'raw';
	prompt: string;
	id?: string;
	as?: string;
	nonstream?: boolean;
	lock?: boolean;
	position?: 'bottom' | 'history' | string;
	top?: string;
	bottom?: string;
	addon?: string[];
	model?: string;
	temperature?: number;
	max_tokens?: number;
	stop?: string[];
	system?: string;
	length?: number;
	quiet?: boolean;
}

export interface EjsEvalSlashOptions {
	ctx?: Record<string, unknown>;
	block?: boolean;
}

export interface SlashExecContext {
	getVar: (scope: 'chat' | 'global', name: string) => unknown;
	setVar: (scope: 'chat' | 'global', name: string, value: unknown) => void;
	getMessageVar: (path: string) => unknown;
	setMessageVar: (path: string, value: unknown) => void;
	deleteMessageVar: (path: string) => void;
	getChatVarPath?: (path: string) => unknown;
	setChatVarPath?: (path: string, val: unknown) => void;
	deleteChatVarPath?: (path: string) => void;
	startXbGen?: (opts: XbGenSlashOptions) => { sessionId: string; done: Promise<string> };
	evalEjs?: (code: string, opts: EjsEvalSlashOptions) => Promise<string>;
	refreshEjs?: () => Promise<void>;
	getLastFloor?: () => number | undefined;
	setMessageHidden?: (floor: number, hidden: boolean) => Promise<void>;
	/** Replaces the text in the chat input box without sending it. */
	setInput?: (text: string) => void;
	worldbook?: SlashWorldbookOps;
	echo: (text: string) => void;
	send: (text: string) => Promise<void>;
	sendAs: (name: string, text: string) => Promise<void>;
	trigger: () => Promise<void>;
	/** Starts a new chat with the current character and opens it. */
	newChat: () => Promise<void>;
	gen: (prompt: string) => Promise<string>;
	genraw: (prompt: string) => Promise<string>;
	substitudeMacros: (text: string) => string;
	reportUnknown: (cmd: string) => void;
}

/** World-book access for `/getentryfield` and friends; entries use ST's flat field names. */
export interface SlashWorldbookOps {
	charBooks: () => { primary: string | null; additional: string[] };
	/** Name of the chat's own book; creates one when `create` is true and none is bound. */
	chatBook: (create: boolean, name?: string) => Promise<string>;
	entries: (file: string) => Promise<Record<string, unknown>[]>;
	createEntry: (file: string, fields: Record<string, unknown>) => Promise<number>;
	patchEntry: (file: string, uid: number, fields: Record<string, unknown>) => Promise<void>;
}

interface ParsedToken {
	raw: string;
	value: string;
	quoted: boolean;
	/** True only when a single quote pair wraps the entire token. */
	wholeQuoted: boolean;
	key?: string;
	val?: string;
	/** Offset of the token in the stage body. */
	start: number;
}

interface ParsedStage {
	command: string;
	body: string;
	tokens: ParsedToken[];
	hasPipeMacro: boolean;
}

const XB_GEN_NAMED_KEYS = [
	'id',
	'as',
	'nonstream',
	'lock',
	'position',
	'top',
	'bottom',
	'addon',
	'model',
	'temperature',
	'max_tokens',
	'stop',
	'system',
	'prompt',
	'length',
	'quiet'
];

const KNOWN_NAMED_KEYS: Record<string, Set<string>> = {
	setvar: new Set(['key', 'scope', 'as', 'index']),
	getvar: new Set(['key', 'scope', 'index']),
	addvar: new Set(['key', 'scope']),
	setglobalvar: new Set(['key', 'as']),
	getglobalvar: new Set(['key']),
	xbsetvar: new Set(['key']),
	xbgetvar: new Set(['key']),
	xbaddvar: new Set(['key']),
	xbdelvar: new Set(['key']),
	xbpushvar: new Set(['key']),
	echo: new Set(['severity', 'title', 'timeout']),
	send: new Set(['name', 'at']),
	sendas: new Set(['name']),
	gen: new Set(['prompt', 'as', 'lock', 'length', 'quiet']),
	genraw: new Set(['prompt', 'as', 'lock', 'length', 'quiet', 'system']),
	xbgen: new Set(XB_GEN_NAMED_KEYS),
	xbgenraw: new Set(XB_GEN_NAMED_KEYS),
	ejs: new Set(['ctx', 'block']),
	'ejs-refresh': new Set(),
	hide: new Set(),
	unhide: new Set(),
	getcharbook: new Set(['type', 'name', 'create']),
	getchatbook: new Set(['name', 'create']),
	findentry: new Set(['file', 'field']),
	getentryfield: new Set(['file', 'field']),
	createentry: new Set(['file', 'key']),
	setentryfield: new Set(['file', 'uid', 'field'])
};

const COMMAND_ALIASES: Record<string, string> = {
	getcharlore: 'getcharbook',
	getcharwi: 'getcharbook',
	getchatlore: 'getchatbook',
	getchatwi: 'getchatbook',
	findlore: 'findentry',
	findwi: 'findentry',
	getlorefield: 'getentryfield',
	getwifield: 'getentryfield',
	createlore: 'createentry',
	createwi: 'createentry',
	setlorefield: 'setentryfield',
	setwifield: 'setentryfield'
};

/**
 * A quote only delimits an argument at its start (`"…"`, `key="…"`, or after JSON punctuation
 * `{ [ ( : ,`) and when it is closed; anything else is text, such as the apostrophe in `I'm`.
 */
function opensQuote(s: string, i: number): boolean {
	const ch = s[i];
	if (ch !== '"' && ch !== "'") return false;
	if (i > 0 && !/[\s=|{[(:,]/.test(s[i - 1])) return false;
	for (let j = i + 1; j < s.length; j++) {
		if (s[j] === '\\') j++;
		else if (s[j] === ch) return true;
	}
	return false;
}

/** Split an STscript command string into pipeline stages on unquoted `|`. */
export function splitPipeline(input: string): string[] {
	const stages: string[] = [];
	let cur = '';
	let quote: '"' | "'" | null = null;

	for (let i = 0; i < input.length; i++) {
		const ch = input[i];
		if (ch === '\\' && i + 1 < input.length) {
			cur += ch + input[i + 1];
			i++;
			continue;
		}
		if (quote) {
			if (ch === quote) quote = null;
			cur += ch;
			continue;
		}
		if (opensQuote(input, i)) {
			quote = ch as '"' | "'";
			cur += ch;
			continue;
		}
		if (ch === '|') {
			const trimmed = cur.trim();
			if (trimmed) stages.push(trimmed);
			cur = '';
			continue;
		}
		cur += ch;
	}

	const tail = cur.trim();
	if (tail) stages.push(tail);
	return stages;
}

function unescapeChar(next: string): string {
	switch (next) {
		case 'n':
			return '\n';
		case 'r':
			return '\r';
		case 't':
			return '\t';
		default:
			return next;
	}
}

/** Parse one pipeline stage into command name and argument tokens. */
export function parseStage(stage: string): ParsedStage | null {
	const trimmed = stage.trim();
	if (!trimmed) return null;

	const body = trimmed.startsWith('/') ? trimmed.slice(1) : trimmed;
	let i = 0;
	while (i < body.length && !/\s/.test(body[i])) i++;
	const command = body.slice(0, i).toLowerCase();
	if (!command) return null;

	const hasPipeMacro = /\{\{pipe\}\}/i.test(body);
	const tokens: ParsedToken[] = [];

	while (i < body.length) {
		while (i < body.length && /\s/.test(body[i])) i++;
		if (i >= body.length) break;

		const start = i;
		let value = '';
		let raw = '';
		let quoted = false;
		let quoteStartsToken = false;
		let wholeQuoted = false;
		let key: string | undefined;
		let val: string | undefined;
		let eqSeenAt = -1;
		let quoteBeforeEq = false;
		let quote: '"' | "'" | null = null;

		while (i < body.length) {
			const ch = body[i];
			if (!quote && /\s/.test(ch)) break;

			if (ch === '\\' && i + 1 < body.length) {
				const next = body[i + 1];
				raw += ch + next;
				value += unescapeChar(next);
				i += 2;
				continue;
			}

			if (quote) {
				raw += ch;
				if (ch === quote) {
					quote = null;
					if (quoteStartsToken) {
						quoteStartsToken = false;
						const nextCh = body[i + 1];
						if (nextCh === undefined || /\s/.test(nextCh)) {
							wholeQuoted = true;
						}
					}
				} else {
					value += ch;
				}
				i++;
				continue;
			}

			if (opensQuote(body, i)) {
				if (raw === '') quoteStartsToken = true;
				raw += ch;
				quoted = true;
				quote = ch as '"' | "'";
				if (eqSeenAt === -1) quoteBeforeEq = true;
				i++;
				continue;
			}

			if (ch === '=' && eqSeenAt === -1 && !quoteBeforeEq && /^[A-Za-z_][A-Za-z0-9_-]*$/.test(value)) {
				eqSeenAt = value.length;
			}

			raw += ch;
			value += ch;
			i++;
		}

		if (eqSeenAt > 0) {
			key = value.slice(0, eqSeenAt);
			val = value.slice(eqSeenAt + 1);
		}

		tokens.push({ raw, value, quoted, wholeQuoted, key, val, start });
	}

	return { command: COMMAND_ALIASES[command] ?? command, body, tokens, hasPipeMacro };
}

function readChatVarPath(ctx: SlashExecContext, path: string): unknown {
	if (ctx.getChatVarPath) {
		return ctx.getChatVarPath(path);
	}
	const segs = parsePathSegments(path);
	if (segs.length === 0) return undefined;
	const root = ctx.getVar('chat', segs[0]);
	if (segs.length === 1) return root;
	return getByPath({ [segs[0]]: root }, path);
}

function writeChatVarPath(ctx: SlashExecContext, path: string, val: unknown): void {
	if (ctx.setChatVarPath) {
		ctx.setChatVarPath(path, val);
		return;
	}
	const segs = parsePathSegments(path);
	if (segs.length === 0) return;
	const rootKey = segs[0];
	if (segs.length === 1) {
		ctx.setVar('chat', rootKey, val);
		return;
	}
	const curRoot = ctx.getVar('chat', rootKey);
	const nextIsIndex = /^\d+$/.test(segs[1]);
	const wrapper: Record<string, unknown> = {
		[rootKey]:
			curRoot !== null && typeof curRoot === 'object' ? deepClone(curRoot) : nextIsIndex ? [] : {}
	};
	setByPath(wrapper, path, val);
	ctx.setVar('chat', rootKey, wrapper[rootKey]);
}

function removeChatVarPath(ctx: SlashExecContext, path: string): void {
	if (ctx.deleteChatVarPath) {
		ctx.deleteChatVarPath(path);
		return;
	}
	const segs = parsePathSegments(path);
	if (segs.length === 0) return;
	const rootKey = segs[0];
	if (segs.length === 1) {
		ctx.setVar('chat', rootKey, undefined);
		return;
	}
	const curRoot = ctx.getVar('chat', rootKey);
	if (curRoot === null || typeof curRoot !== 'object') return;
	const wrapper: Record<string, unknown> = { [rootKey]: deepClone(curRoot) };
	if (deleteByPath(wrapper, path)) {
		ctx.setVar('chat', rootKey, wrapper[rootKey]);
	}
}

function formatYamlScalar(val: unknown): string {
	if (val === null) return 'null';
	if (typeof val === 'boolean') return val ? 'true' : 'false';
	if (typeof val === 'number') return Number.isFinite(val) ? String(val) : JSON.stringify(String(val));
	if (typeof val === 'string') {
		if (val === '') return '""';
		if (
			/^\s|\s$/.test(val) ||
			/^[-?:,[\]{}#&*!|>'"%@`]/.test(val) ||
			/:(?:\s|$)|\s#/.test(val) ||
			/^(?:true|false|null|~|yes|no|on|off|-?\d+(?:\.\d+)?)$/i.test(val)
		) {
			return JSON.stringify(val);
		}
		return val;
	}
	return JSON.stringify(val);
}

function toYamlLines(val: unknown, indent: number, withIndex: boolean): string[] {
	const pad = ' '.repeat(indent);
	if (val === undefined) return [];
	if (val === null || typeof val === 'boolean' || typeof val === 'number') {
		return [`${pad}${formatYamlScalar(val)}`];
	}
	if (typeof val === 'string') {
		if (val.includes('\n')) {
			return [`${pad}|-`, ...val.split('\n').map((line) => `${pad}  ${line}`)];
		}
		return [`${pad}${formatYamlScalar(val)}`];
	}
	if (Array.isArray(val)) {
		if (val.length === 0) return [`${pad}[]`];
		const out: string[] = [];
		for (let i = 0; i < val.length; i++) {
			const item = val[i];
			const comment = withIndex ? ` # [${i}]` : '';
			if (
				item === null ||
				item === undefined ||
				typeof item === 'boolean' ||
				typeof item === 'number'
			) {
				out.push(`${pad}- ${formatYamlScalar(item === undefined ? null : item)}${comment}`);
			} else if (typeof item === 'string') {
				if (item.includes('\n')) {
					out.push(`${pad}- |-${comment}`);
					for (const line of item.split('\n')) {
						out.push(`${pad}  ${line}`);
					}
				} else {
					out.push(`${pad}- ${formatYamlScalar(item)}${comment}`);
				}
			} else if (Array.isArray(item) && item.length === 0) {
				out.push(`${pad}- []${comment}`);
			} else if (typeof item === 'object' && Object.keys(item as object).length === 0) {
				out.push(`${pad}- {}${comment}`);
			} else {
				const nested = toYamlLines(item, indent + 2, withIndex);
				if (nested.length > 0 && !Array.isArray(item)) {
					const firstLine = nested[0].slice(indent + 2);
					const firstIsBlock =
						firstLine.endsWith('|-') || firstLine.endsWith(':') || firstLine.includes('\n');
					if (!firstIsBlock) {
						out.push(`${pad}- ${firstLine}${comment}`);
						out.push(...nested.slice(1));
						continue;
					}
				}
				out.push(`${pad}-${comment}`);
				out.push(...nested);
			}
		}
		return out;
	}
	if (typeof val === 'object') {
		const entries = Object.entries(val as Record<string, unknown>);
		if (entries.length === 0) return [`${pad}{}`];
		const out: string[] = [];
		for (const [k, v] of entries) {
			if (v === undefined) continue;
			const keyStr = /^[A-Za-z0-9_\-\u4e00-\u9fff]+$/.test(k) ? k : JSON.stringify(k);
			if (v === null || typeof v === 'boolean' || typeof v === 'number') {
				out.push(`${pad}${keyStr}: ${formatYamlScalar(v)}`);
			} else if (typeof v === 'string') {
				if (v.includes('\n')) {
					out.push(`${pad}${keyStr}: |-`);
					for (const line of v.split('\n')) {
						out.push(`${pad}  ${line}`);
					}
				} else {
					out.push(`${pad}${keyStr}: ${formatYamlScalar(v)}`);
				}
			} else if (Array.isArray(v) && v.length === 0) {
				out.push(`${pad}${keyStr}: []`);
			} else if (typeof v === 'object' && Object.keys(v as object).length === 0) {
				out.push(`${pad}${keyStr}: {}`);
			} else {
				out.push(`${pad}${keyStr}:`);
				out.push(...toYamlLines(v, indent + 2, withIndex));
			}
		}
		return out.length > 0 ? out : [`${pad}{}`];
	}
	return [`${pad}${formatYamlScalar(String(val))}`];
}

/** Lightweight zero-dependency YAML serializer for Xiaobaix variable macros. */
export function serializeToYaml(val: unknown, withIndex = false): string {
	return toYamlLines(val, 0, withIndex).join('\n');
}

function expandMacros(text: string, pipe: string, ctx: SlashExecContext): string {
	let out = text.replace(/\{\{pipe\}\}/gi, pipe);
	out = ctx.substitudeMacros(out);
	out = out.replace(/\{\{getvar::([^}]+)\}\}/gi, (_m, name: string) =>
		stringifyVar(ctx.getVar('chat', name.trim()))
	);
	out = out.replace(/\{\{getglobalvar::([^}]+)\}\}/gi, (_m, name: string) =>
		stringifyVar(ctx.getVar('global', name.trim()))
	);
	out = out.replace(/\{\{xbgetvar_yaml_idx::([^}]+)\}\}/gi, (_m, path: string) =>
		serializeToYaml(readChatVarPath(ctx, path.trim()), true)
	);
	out = out.replace(/\{\{xbgetvar_yaml::([^}]+)\}\}/gi, (_m, path: string) =>
		serializeToYaml(readChatVarPath(ctx, path.trim()), false)
	);
	out = out.replace(/\{\{xbgetvar::([^}]+)\}\}/gi, (_m, path: string) =>
		stringifyVar(readChatVarPath(ctx, path.trim()))
	);
	return out;
}

function stringifyVar(val: unknown): string {
	if (val === undefined || val === null) return '';
	if (typeof val === 'string') return val;
	if (typeof val === 'number' || typeof val === 'boolean') return String(val);
	return JSON.stringify(val);
}

function parseXbValue(raw: string): unknown {
	const trimmed = raw.trim();
	if (trimmed === 'true') return true;
	if (trimmed === 'false') return false;
	if (trimmed === 'null') return null;
	if (trimmed !== '' && !Number.isNaN(Number(trimmed)) && /^-?\d+(?:\.\d+)?$/.test(trimmed)) {
		return Number(trimmed);
	}
	if (
		(trimmed.startsWith('{') && trimmed.endsWith('}')) ||
		(trimmed.startsWith('[') && trimmed.endsWith(']'))
	) {
		try {
			return JSON.parse(trimmed);
		} catch {
			return raw;
		}
	}
	return raw;
}

function addValues(current: unknown, deltaRaw: string): unknown {
	const deltaNum = deltaRaw.trim() !== '' ? Number(deltaRaw) : NaN;
	const curNum =
		current === undefined || current === null || current === ''
			? 0
			: typeof current === 'number'
				? current
				: Number(current);
	if (Number.isFinite(deltaNum) && Number.isFinite(curNum)) {
		return curNum + deltaNum;
	}
	return `${stringifyVar(current)}${deltaRaw}`;
}

function extractArgs(stage: ParsedStage, pipe: string, ctx: SlashExecContext) {
	const allowedNamed = KNOWN_NAMED_KEYS[stage.command] ?? new Set<string>();
	const named: Record<string, string> = {};
	const rawNamed: Record<string, string> = {};
	const positional: string[] = [];
	let seenUnnamed = false;

	for (const tok of stage.tokens) {
		if (!seenUnnamed && tok.key && allowedNamed.has(tok.key) && tok.val !== undefined) {
			named[tok.key] = expandMacros(tok.val, pipe, ctx);
			rawNamed[tok.key] = expandMacros(tok.raw.slice(tok.key.length + 1), pipe, ctx);
		} else {
			seenUnnamed = true;
			positional.push(expandMacros(tok.value, pipe, ctx));
		}
	}

	return { named, rawNamed, positional };
}

function firstUnnamedIndex(stage: ParsedStage): number {
	const allowed = KNOWN_NAMED_KEYS[stage.command] ?? new Set<string>();
	return stage.tokens.findIndex((tok) => !(tok.key && allowed.has(tok.key) && tok.val !== undefined));
}

function textFromToken(
	stage: ParsedStage,
	idx: number,
	pipe: string,
	ctx: SlashExecContext
): string | undefined {
	const first = stage.tokens[idx];
	if (!first) return undefined;
	let text = stage.body.slice(first.start).trim();
	if (first.wholeQuoted && first.raw === text) return expandMacros(first.value, pipe, ctx);
	text = text.replace(/\\([\s\S])/g, (_m, ch: string) => unescapeChar(ch));
	return expandMacros(text, pipe, ctx);
}

/**
 * The unnamed text of a stage exactly as written (line breaks, spacing, inner quotes, `a=b`),
 * starting after the leading named arguments. Quotes around the whole text are dropped.
 */
function unnamedText(stage: ParsedStage, pipe: string, ctx: SlashExecContext): string | undefined {
	const idx = firstUnnamedIndex(stage);
	if (idx === -1) return undefined;
	return textFromToken(stage, idx, pipe, ctx);
}

const WI_LIST_FIELDS = new Set(['key', 'keysecondary', 'triggers']);

function castEntryField(current: unknown, field: string, raw: string): unknown {
	if (WI_LIST_FIELDS.has(field)) {
		try {
			const parsed: unknown = JSON.parse(raw);
			if (Array.isArray(parsed)) return parsed.map(String);
		} catch {
			// Not JSON: a comma-separated list.
		}
		return raw
			.split(',')
			.map((s) => s.trim())
			.filter(Boolean);
	}
	if (typeof current === 'boolean' || /^(true|false)$/i.test(raw.trim())) {
		if (field !== 'content' && field !== 'comment') return parseBoolFlag(raw);
	}
	if (field !== 'content' && field !== 'comment' && raw.trim() !== '' && !Number.isNaN(Number(raw))) {
		return Number(raw);
	}
	return raw;
}

function parseBoolFlag(raw: string | undefined): boolean {
	if (raw === undefined) return false;
	const v = raw.trim().toLowerCase();
	return v === 'true' || v === '1' || v === 'yes' || v === 'on';
}

function parseOptionalNumber(raw: string | undefined): number | undefined {
	if (raw === undefined || raw.trim() === '') return undefined;
	const n = Number(raw);
	return Number.isFinite(n) ? n : undefined;
}

function parseCsvList(raw: string | undefined): string[] | undefined {
	if (raw === undefined) return undefined;
	const items = raw
		.split(',')
		.map((s) => s.trim())
		.filter((s) => s.length > 0);
	return items.length > 0 ? items : undefined;
}

function parseStopList(raw: string | undefined, rawFallback?: string): string[] | undefined {
	if (raw === undefined) return undefined;
	const tryParseArray = (candidate: string): string[] | undefined => {
		const trimmed = candidate.trim();
		if (trimmed.startsWith('[') && trimmed.endsWith(']')) {
			try {
				const parsed: unknown = JSON.parse(trimmed);
				if (Array.isArray(parsed)) {
					return parsed.map((v) => String(v));
				}
			} catch {
				return undefined;
			}
		}
		return undefined;
	};
	return tryParseArray(raw) ?? (rawFallback ? tryParseArray(rawFallback) : undefined) ?? parseCsvList(raw);
}

function buildXbGenOptions(
	mode: 'generate' | 'raw',
	named: Record<string, string>,
	rawNamed: Record<string, string>,
	prompt: string
): XbGenSlashOptions {
	const opts: XbGenSlashOptions = { mode, prompt };
	if (named.id !== undefined) opts.id = named.id;
	if (named.as !== undefined) opts.as = named.as;
	if (named.nonstream !== undefined) opts.nonstream = parseBoolFlag(named.nonstream);
	if (named.lock !== undefined) opts.lock = parseBoolFlag(named.lock);
	if (named.position !== undefined) opts.position = named.position;
	if (named.top !== undefined) opts.top = named.top;
	if (named.bottom !== undefined) opts.bottom = named.bottom;
	const addon = parseCsvList(named.addon);
	if (addon) opts.addon = addon;
	if (named.model !== undefined) opts.model = named.model;
	const temperature = parseOptionalNumber(named.temperature);
	if (temperature !== undefined) opts.temperature = temperature;
	const maxTokens = parseOptionalNumber(named.max_tokens);
	if (maxTokens !== undefined) opts.max_tokens = maxTokens;
	const stop = parseStopList(named.stop, rawNamed.stop);
	if (stop) opts.stop = stop;
	if (named.system !== undefined) opts.system = named.system;
	const length = parseOptionalNumber(named.length);
	if (length !== undefined) opts.length = length;
	if (named.quiet !== undefined) opts.quiet = parseBoolFlag(named.quiet);
	return opts;
}

function castSetVarValue(raw: string, asType: string | undefined): unknown {
	if (asType === 'number') {
		const n = Number(raw);
		return Number.isNaN(n) ? raw : n;
	}
	if (asType === 'json') {
		try {
			return JSON.parse(raw);
		} catch {
			return raw;
		}
	}
	return raw;
}

export async function executeSlashCommand(
	cmd: string,
	ctx: SlashExecContext
): Promise<string> {
	const stages = splitPipeline(cmd);
	let pipe = '';

	for (const stageRaw of stages) {
		const stage = parseStage(stageRaw);
		if (!stage) continue;

		const { named, rawNamed, positional } = extractArgs(stage, pipe, ctx);
		const fallbackPos = (idx: number): string | undefined => {
			if (idx < positional.length) return positional[idx];
			if (!stage.hasPipeMacro && idx === positional.length && pipe !== '') return pipe;
			return undefined;
		};
		const joinedOrPipe = (): string => {
			const text = unnamedText(stage, pipe, ctx);
			if (text !== undefined) return text;
			return stage.hasPipeMacro ? '' : pipe;
		};

		const varArgValue = (hasNamedKey: boolean, pipeFallbackOnMacro: boolean): string => {
			const idx = firstUnnamedIndex(stage);
			const text =
				idx === -1 ? undefined : textFromToken(stage, hasNamedKey ? idx : idx + 1, pipe, ctx);
			if (text !== undefined) return text;
			return pipeFallbackOnMacro || !stage.hasPipeMacro ? pipe : '';
		};

		switch (stage.command) {
			case 'setvar':
			case 'setglobalvar': {
				const scope: 'chat' | 'global' =
					stage.command === 'setglobalvar' || named.scope === 'global' ? 'global' : 'chat';
				const name = named.key ?? positional[0] ?? '';
				if (!name) break;
				const rawVal = varArgValue(Boolean(named.key), false);
				const val = castSetVarValue(rawVal, named.as);
				ctx.setVar(scope, name, val);
				pipe = stringifyVar(val);
				break;
			}
			case 'getvar':
			case 'getglobalvar': {
				const scope: 'chat' | 'global' =
					stage.command === 'getglobalvar' || named.scope === 'global' ? 'global' : 'chat';
				const name = named.key ?? fallbackPos(0) ?? '';
				const val = name ? ctx.getVar(scope, name) : undefined;
				pipe = stringifyVar(val);
				break;
			}
			case 'era-get': {
				const path = (named.key ?? positional.join(' ') ?? '').trim();
				const val = ctx.getMessageVar(path);
				pipe = stringifyVar(val);
				break;
			}
			case 'addvar': {
				const scope: 'chat' | 'global' = named.scope === 'global' ? 'global' : 'chat';
				const name = named.key ?? positional[0] ?? '';
				if (!name) break;
				const delta = varArgValue(Boolean(named.key), true);
				const next = addValues(ctx.getVar(scope, name), delta);
				ctx.setVar(scope, name, next);
				pipe = stringifyVar(next);
				break;
			}
			case 'echo': {
				const text = joinedOrPipe();
				ctx.echo(text);
				pipe = text;
				break;
			}
			case 'send': {
				const text = joinedOrPipe();
				await ctx.send(text);
				pipe = text;
				break;
			}
			case 'sendas': {
				const text = joinedOrPipe();
				await ctx.sendAs(named.name ?? '', text);
				pipe = text;
				break;
			}
			case 'setinput': {
				const text = joinedOrPipe();
				ctx.setInput?.(text);
				pipe = text;
				break;
			}
			case 'getcharbook': {
				const books = ctx.worldbook?.charBooks() ?? { primary: null, additional: [] };
				const type = (named.type ?? 'primary').trim().toLowerCase();
				pipe =
					type === 'primary'
						? (books.primary ?? '')
						: JSON.stringify([
								...(type === 'all' && books.primary ? [books.primary] : []),
								...books.additional
							]);
				break;
			}
			case 'getchatbook': {
				const create = !/^(false|off|0)$/i.test((named.create ?? '').trim());
				pipe = (await ctx.worldbook?.chatBook(create, named.name)) ?? '';
				break;
			}
			case 'findentry': {
				const needle = joinedOrPipe().trim().toLowerCase();
				const field = named.field ?? 'key';
				const entries = (await ctx.worldbook?.entries(named.file ?? '')) ?? [];
				const values = (e: Record<string, unknown>): string[] =>
					(Array.isArray(e[field]) ? (e[field] as unknown[]) : [e[field] ?? '']).map((v) =>
						String(v).toLowerCase()
					);
				const hit = needle
					? (entries.find((e) => values(e).includes(needle)) ??
						entries.find((e) => values(e).some((v) => v.includes(needle))))
					: undefined;
				pipe = hit ? String(hit.uid) : '';
				break;
			}
			case 'getentryfield': {
				const uid = joinedOrPipe().trim();
				const entries = (await ctx.worldbook?.entries(named.file ?? '')) ?? [];
				const entry = entries.find((e) => String(e.uid) === uid);
				pipe = stringifyVar(entry?.[named.field ?? 'content']);
				break;
			}
			case 'createentry': {
				const fields: Record<string, unknown> = { content: joinedOrPipe() };
				if (named.key) {
					fields.key = [named.key];
					fields.comment = named.key;
				}
				const uid = await ctx.worldbook?.createEntry(named.file ?? '', fields);
				pipe = uid === undefined ? '' : String(uid);
				break;
			}
			case 'setentryfield': {
				const field = named.field ?? 'content';
				const uid = Number(named.uid);
				const text = joinedOrPipe();
				if (ctx.worldbook && named.uid && Number.isFinite(uid)) {
					const entries = await ctx.worldbook.entries(named.file ?? '');
					const entry = entries.find((e) => e.uid === uid);
					if (entry) {
						const value = castEntryField(entry[field], field, text);
						await ctx.worldbook.patchEntry(named.file ?? '', uid, { [field]: value });
					}
				}
				pipe = '';
				break;
			}
			case 'trigger': {
				await ctx.trigger();
				break;
			}
			case 'newchat': {
				await ctx.newChat();
				break;
			}
			case 'gen': {
				const prompt = named.prompt ?? joinedOrPipe();
				pipe = await ctx.gen(prompt);
				break;
			}
			case 'genraw': {
				const prompt = named.prompt ?? joinedOrPipe();
				pipe = await ctx.genraw(prompt);
				break;
			}
			case 'xbgen':
			case 'xbgenraw': {
				const mode: 'generate' | 'raw' = stage.command === 'xbgenraw' ? 'raw' : 'generate';
				const prompt = named.prompt ?? joinedOrPipe();
				if (ctx.startXbGen) {
					const opts = buildXbGenOptions(mode, named, rawNamed, prompt);
					const { sessionId, done } = ctx.startXbGen(opts);
					pipe = opts.nonstream ? await done : sessionId;
				} else {
					pipe = mode === 'raw' ? await ctx.genraw(prompt) : await ctx.gen(prompt);
				}
				break;
			}
			case 'ejs': {
				if (!ctx.evalEjs) {
					throw new Error('EJS evaluator is not available in this context');
				}
				const code = joinedOrPipe();
				const opts: EjsEvalSlashOptions = {};
				if (named.ctx !== undefined && named.ctx.trim() !== '') {
					let parsed: unknown;
					try {
						parsed = JSON.parse(named.ctx);
					} catch (err) {
						const fallback = rawNamed.ctx;
						if (fallback && fallback !== named.ctx) {
							parsed = JSON.parse(fallback);
						} else {
							throw err;
						}
					}
					if (parsed === null || typeof parsed !== 'object' || Array.isArray(parsed)) {
						throw new Error('/ejs ctx must be a JSON object');
					}
					opts.ctx = parsed as Record<string, unknown>;
				}
				if (named.block !== undefined) {
					opts.block = parseBoolFlag(named.block);
				}
				pipe = await ctx.evalEjs(code, opts);
				break;
			}
			case 'ejs-refresh': {
				if (!ctx.refreshEjs) {
					throw new Error('EJS refresh is not available in this context');
				}
				await ctx.refreshEjs();
				pipe = '';
				break;
			}
			case 'hide':
			case 'unhide': {
				const hidden = stage.command === 'hide';
				const rawRange = joinedOrPipe().trim();
				let floors: number[] = [];
				if (!rawRange) {
					const last = ctx.getLastFloor?.();
					if (last !== undefined) floors = [last];
				} else {
					const singleMatch = /^\d+$/.exec(rawRange);
					const rangeMatch = /^(\d+)\s*-\s*(\d+)$/.exec(rawRange);
					if (singleMatch) {
						floors = [Number(singleMatch[0])];
					} else if (rangeMatch) {
						const start = Number(rangeMatch[1]);
						const end = Number(rangeMatch[2]);
						const lo = Math.min(start, end);
						const hi = Math.max(start, end);
						for (let f = lo; f <= hi; f++) {
							floors.push(f);
						}
					} else {
						throw new Error(`/${stage.command} expects a floor number or range like 3-7`);
					}
				}
				if (ctx.setMessageHidden) {
					for (const floor of floors) {
						await ctx.setMessageHidden(floor, hidden);
					}
				}
				pipe = '';
				break;
			}
			case 'xbsetvar': {
				const path = named.key ?? positional[0] ?? '';
				if (!path) break;
				const rawVal = varArgValue(Boolean(named.key), false);
				const parsed = parseXbValue(rawVal);
				writeChatVarPath(ctx, path, parsed);
				pipe = stringifyVar(parsed);
				break;
			}
			case 'xbgetvar': {
				const path = named.key ?? fallbackPos(0) ?? '';
				pipe = path ? stringifyVar(readChatVarPath(ctx, path)) : '';
				break;
			}
			case 'xbaddvar': {
				const path = named.key ?? positional[0] ?? '';
				if (!path) break;
				const delta = varArgValue(Boolean(named.key), true);
				const next = addValues(readChatVarPath(ctx, path), delta);
				writeChatVarPath(ctx, path, next);
				pipe = stringifyVar(next);
				break;
			}
			case 'xbdelvar': {
				const path = named.key ?? positional[0] ?? '';
				if (!path) break;
				removeChatVarPath(ctx, path);
				pipe = '';
				break;
			}
			case 'xbpushvar': {
				const path = named.key ?? positional[0] ?? '';
				if (!path) break;
				const rawVal = varArgValue(Boolean(named.key), false);
				const current = readChatVarPath(ctx, path);
				const next = Array.isArray(current) ? [...current] : current == null ? [] : [current];
				next.push(parseXbValue(rawVal));
				writeChatVarPath(ctx, path, next);
				pipe = String(next.length);
				break;
			}
			default: {
				ctx.reportUnknown(stage.command);
				break;
			}
		}
	}

	return pipe;
}
