export interface SlashExecContext {
	getVar: (scope: 'chat' | 'global', name: string) => unknown;
	setVar: (scope: 'chat' | 'global', name: string, value: unknown) => void;
	getMessageVar: (path: string) => unknown;
	setMessageVar: (path: string, value: unknown) => void;
	deleteMessageVar: (path: string) => void;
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

interface ParsedToken {
	raw: string;
	value: string;
	quoted: boolean;
	key?: string;
	val?: string;
}

interface ParsedStage {
	command: string;
	tokens: ParsedToken[];
	hasPipeMacro: boolean;
}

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
	xbgen: new Set(['prompt', 'as', 'lock', 'length', 'quiet']),
	xbgenraw: new Set(['prompt', 'as', 'lock', 'length', 'quiet', 'system'])
};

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
		if (ch === '"' || ch === "'") {
			quote = ch;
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

		let value = '';
		let raw = '';
		let quoted = false;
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
				} else {
					value += ch;
				}
				i++;
				continue;
			}

			if (ch === '"' || ch === "'") {
				raw += ch;
				quoted = true;
				quote = ch;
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

		tokens.push({ raw, value, quoted, key, val });
	}

	return { command, tokens, hasPipeMacro };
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
	out = out.replace(/\{\{xbgetvar::([^}]+)\}\}/gi, (_m, path: string) =>
		stringifyVar(ctx.getMessageVar(path.trim()))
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
	const positional: string[] = [];

	for (const tok of stage.tokens) {
		if (tok.key && allowedNamed.has(tok.key) && tok.val !== undefined) {
			named[tok.key] = expandMacros(tok.val, pipe, ctx);
		} else {
			positional.push(expandMacros(tok.value, pipe, ctx));
		}
	}

	return { named, positional };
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

		const { named, positional } = extractArgs(stage, pipe, ctx);
		const fallbackPos = (idx: number): string | undefined => {
			if (idx < positional.length) return positional[idx];
			if (!stage.hasPipeMacro && idx === positional.length && pipe !== '') return pipe;
			return undefined;
		};
		const joinedOrPipe = (): string => {
			if (positional.length > 0) return positional.join(' ');
			return stage.hasPipeMacro ? '' : pipe;
		};

		switch (stage.command) {
			case 'setvar':
			case 'setglobalvar': {
				const scope: 'chat' | 'global' =
					stage.command === 'setglobalvar' || named.scope === 'global' ? 'global' : 'chat';
				const name = named.key ?? positional[0] ?? '';
				if (!name) break;
				const rawVal = named.key
					? positional.length > 0
						? positional.join(' ')
						: !stage.hasPipeMacro
							? pipe
							: ''
					: positional.length > 1
						? positional.slice(1).join(' ')
						: !stage.hasPipeMacro
							? pipe
							: '';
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
			case 'addvar': {
				const scope: 'chat' | 'global' = named.scope === 'global' ? 'global' : 'chat';
				const name = named.key ?? positional[0] ?? '';
				if (!name) break;
				const delta = named.key
					? positional.length > 0
						? positional.join(' ')
						: pipe
					: positional.length > 1
						? positional.slice(1).join(' ')
						: pipe;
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
			case 'trigger': {
				await ctx.trigger();
				break;
			}
			case 'newchat': {
				await ctx.newChat();
				break;
			}
			case 'gen':
			case 'xbgen': {
				const prompt = named.prompt ?? joinedOrPipe();
				pipe = await ctx.gen(prompt);
				break;
			}
			case 'genraw':
			case 'xbgenraw': {
				const prompt = named.prompt ?? joinedOrPipe();
				pipe = await ctx.genraw(prompt);
				break;
			}
			case 'xbsetvar': {
				const path = named.key ?? positional[0] ?? '';
				if (!path) break;
				const rawVal = named.key
					? positional.length > 0
						? positional.join(' ')
						: !stage.hasPipeMacro
							? pipe
							: ''
					: positional.length > 1
						? positional.slice(1).join(' ')
						: !stage.hasPipeMacro
							? pipe
							: '';
				const parsed = parseXbValue(rawVal);
				ctx.setMessageVar(path, parsed);
				pipe = stringifyVar(parsed);
				break;
			}
			case 'xbgetvar': {
				const path = named.key ?? fallbackPos(0) ?? '';
				pipe = path ? stringifyVar(ctx.getMessageVar(path)) : '';
				break;
			}
			case 'xbaddvar': {
				const path = named.key ?? positional[0] ?? '';
				if (!path) break;
				const delta = named.key
					? positional.length > 0
						? positional.join(' ')
						: pipe
					: positional.length > 1
						? positional.slice(1).join(' ')
						: pipe;
				const next = addValues(ctx.getMessageVar(path), delta);
				ctx.setMessageVar(path, next);
				pipe = stringifyVar(next);
				break;
			}
			case 'xbdelvar': {
				const path = named.key ?? positional[0] ?? '';
				if (!path) break;
				ctx.deleteMessageVar(path);
				pipe = '';
				break;
			}
			case 'xbpushvar': {
				const path = named.key ?? positional[0] ?? '';
				if (!path) break;
				const rawVal = named.key
					? positional.join(' ')
					: positional.length > 1
						? positional.slice(1).join(' ')
						: pipe;
				const current = ctx.getMessageVar(path);
				const next = Array.isArray(current) ? [...current] : current == null ? [] : [current];
				next.push(parseXbValue(rawVal));
				ctx.setMessageVar(path, next);
				pipe = stringifyVar(next);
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
