import { api } from '../lib/api.ts';
import { compatReport } from '../lib/compatReport.ts';
import { applyTavernRegexFormat, type DisplayMacros } from '../lib/display/regex.ts';
import type {
	CardScriptFull,
	ChatDetail,
	PresetScript,
	RegexScript
} from '../lib/types.ts';
import { deepClone } from './cache.ts';
import { tavern_events } from './events.ts';
import type { FormatTavernRegexOptions, ScriptButton, ThResourceDeps } from './types.ts';

export type RegexScope = 'global' | 'preset' | 'character';

export interface TavernRegex {
	id: string;
	script_name: string;
	enabled: boolean;
	find_regex: string;
	replace_string: string;
	trim_strings: string[];
	source: {
		user_input: boolean;
		ai_output: boolean;
		slash_command: boolean;
		world_info: boolean;
		reasoning: boolean;
	};
	destination: {
		display: boolean;
		prompt: boolean;
	};
	run_on_edit: boolean;
	min_depth: number | null;
	max_depth: number | null;
}

export type TavernRegexOption =
	| { type: 'global' }
	| { type: 'character'; name?: string }
	| { type: 'preset'; name?: string }
	| { type: 'all' };

export type TavernRegexSource =
	| 'user_input'
	| 'ai_output'
	| 'slash_command'
	| 'world_info'
	| 'reasoning';

export type TavernRegexDestination = 'display' | 'prompt';

export interface FormatAsTavernRegexedStringOption {
	is_edit?: boolean;
	depth?: number;
	character_name?: string;
}

export interface RotateChatMessagesOption {
	leaf_id?: number;
	refresh?: 'none' | 'affected' | 'all';
}

export interface FormatAsDisplayedMessageOption {
	role?: 'user' | 'assistant' | 'system';
	depth?: number;
}

export interface JQueryLike {
	readonly length: number;
	readonly [index: number]: HTMLElement | undefined;
	text(): string;
	html(): string;
	find(selector: string): JQueryLike;
}

export interface ChatHistoryBriefItem {
	id: number;
	title: string;
	file_name: string;
	updated_at: string;
	floor_count: number;
}

export interface ParsedRawChatMessage {
	role: 'user' | 'assistant' | 'system';
	content: string;
	compat_vars?: Record<string, unknown>;
	is_hidden?: boolean;
	extra?: Record<string, unknown>;
}

export interface ImportRawChatResult {
	chat_id: number;
	imported_count: number;
	filename: string;
}

export type ScriptTreeScope = 'character' | 'preset' | 'global';

export interface ScriptTreeOption {
	type?: ScriptTreeScope;
	name?: string;
}

export type ScriptTreeEntry = CardScriptFull | PresetScript | Record<string, unknown>;

export interface VariableSchemaOption {
	type?: string;
	[key: string]: unknown;
}

export interface BackendRegexScriptPayload {
	name: string;
	find_regex: string;
	replace_string: string;
	trim_strings: string[];
	placement: number[];
	display_only: boolean;
	prompt_only: boolean;
	min_depth: number | null;
	max_depth: number | null;
	disabled: boolean;
	run_on_edit: boolean;
	substitute_regex: number;
	order: number;
}

const REGEX_SCOPE_RANK: Record<RegexScope, number> = {
	global: 0,
	preset: 1,
	character: 2
};

function isRecord(value: unknown): value is Record<string, unknown> {
	return typeof value === 'object' && value !== null && !Array.isArray(value);
}

export function sortRegexScripts(list: readonly RegexScript[]): RegexScript[] {
	return [...list].sort((a, b) => {
		const ra = REGEX_SCOPE_RANK[a.scope] ?? 99;
		const rb = REGEX_SCOPE_RANK[b.scope] ?? 99;
		if (ra !== rb) return ra - rb;
		if (a.order !== b.order) return a.order - b.order;
		return a.id - b.id;
	});
}

export function toTavernRegex(r: RegexScript): TavernRegex {
	const placement = Array.isArray(r.placement) ? r.placement : [];
	return {
		id: String(r.id),
		script_name: r.name,
		enabled: !r.disabled,
		find_regex: r.find_regex,
		replace_string: r.replace_string,
		trim_strings: Array.isArray(r.trim_strings) ? [...r.trim_strings] : [],
		source: {
			user_input: placement.includes(1),
			ai_output: placement.includes(2),
			slash_command: placement.includes(3),
			world_info: placement.includes(5),
			reasoning: placement.includes(6)
		},
		destination: {
			display: r.display_only || !r.prompt_only,
			prompt: r.prompt_only || !r.display_only
		},
		run_on_edit: Boolean(r.run_on_edit),
		min_depth: r.min_depth ?? null,
		max_depth: r.max_depth ?? null
	};
}

export function fromTavernRegex(
	tr: TavernRegex,
	order: number
): BackendRegexScriptPayload {
	const placement: number[] = [];
	if (tr.source?.user_input) placement.push(1);
	if (tr.source?.ai_output) placement.push(2);
	if (tr.source?.slash_command) placement.push(3);
	if (tr.source?.world_info) placement.push(5);
	if (tr.source?.reasoning) placement.push(6);

	const wantDisplay = Boolean(tr.destination?.display);
	const wantPrompt = Boolean(tr.destination?.prompt);
	let displayOnly = false;
	let promptOnly = false;
	if (wantDisplay && !wantPrompt) {
		displayOnly = true;
	} else if (!wantDisplay && wantPrompt) {
		promptOnly = true;
	}

	const name = (tr.script_name ?? '').trim() || (tr.id ?? '').trim() || 'regex';
	const minDepth =
		typeof tr.min_depth === 'number' && Number.isFinite(tr.min_depth) ? tr.min_depth : null;
	const maxDepth =
		typeof tr.max_depth === 'number' && Number.isFinite(tr.max_depth) ? tr.max_depth : null;

	return {
		name,
		find_regex: String(tr.find_regex ?? ''),
		replace_string: String(tr.replace_string ?? ''),
		trim_strings: Array.isArray(tr.trim_strings)
			? tr.trim_strings.filter((s): s is string => typeof s === 'string')
			: [],
		placement,
		display_only: displayOnly,
		prompt_only: promptOnly,
		min_depth: minDepth,
		max_depth: maxDepth,
		disabled: tr.enabled === false,
		run_on_edit: Boolean(tr.run_on_edit),
		substitute_regex: 0,
		order
	};
}

export function isValidRawTavernRegex(value: unknown): boolean {
	if (!isRecord(value)) return false;
	return typeof value.findRegex === 'string' && value.findRegex.length > 0;
}

function parseRawTavernRegexPayload(
	content: unknown
): { ok: true; serialized: string } | { ok: false } {
	let parsed: unknown;
	let serialized: string;
	if (typeof content === 'string') {
		try {
			parsed = JSON.parse(content);
		} catch {
			return { ok: false };
		}
		serialized = content;
	} else if (content !== null && typeof content === 'object') {
		parsed = content;
		try {
			serialized = JSON.stringify(content);
		} catch {
			return { ok: false };
		}
	} else {
		return { ok: false };
	}

	const items = Array.isArray(parsed) ? parsed : [parsed];
	if (items.length === 0 || !items.every(isValidRawTavernRegex)) {
		return { ok: false };
	}
	return { ok: true, serialized };
}

function toImportBlob(content: Blob | string | object): Blob {
	if (content instanceof Blob) {
		return content;
	}
	if (typeof content === 'string') {
		return new Blob([content], { type: 'application/json' });
	}
	return new Blob([JSON.stringify(content)], { type: 'application/json' });
}

function normalizeRawMessage(raw: unknown): ParsedRawChatMessage | null {
	if (!isRecord(raw)) return null;

	const hasRole =
		raw.role === 'user' || raw.role === 'assistant' || raw.role === 'system';
	const hasMes = typeof raw.mes === 'string';
	const hasContent = typeof raw.content === 'string';
	const hasUserFlag = typeof raw.is_user === 'boolean';

	// Skip SillyTavern JSONL header/metadata lines that do not represent a message.
	if (!hasRole && !hasMes && !hasContent && !hasUserFlag) {
		return null;
	}

	let role: 'user' | 'assistant' | 'system';
	if (hasRole) {
		role = raw.role as 'user' | 'assistant' | 'system';
	} else if (raw.is_system === true) {
		role = 'system';
	} else if (raw.is_user === true) {
		role = 'user';
	} else {
		role = 'assistant';
	}

	const content = hasContent
		? (raw.content as string)
		: hasMes
			? (raw.mes as string)
			: '';

	const out: ParsedRawChatMessage = { role, content };
	if (typeof raw.is_hidden === 'boolean') {
		out.is_hidden = raw.is_hidden;
	}
	if (isRecord(raw.extra)) {
		out.extra = deepClone(raw.extra);
	}
	if (isRecord(raw.compat_vars)) {
		out.compat_vars = deepClone(raw.compat_vars);
	}
	return out;
}

export function parseRawChatMessages(content: unknown): ParsedRawChatMessage[] {
	let items: unknown[] = [];

	if (Array.isArray(content)) {
		items = content;
	} else if (isRecord(content)) {
		if (Array.isArray(content.messages)) {
			items = content.messages;
		} else if (Array.isArray(content.chat)) {
			items = content.chat;
		} else {
			items = [content];
		}
	} else if (typeof content === 'string') {
		const trimmed = content.trim();
		if (!trimmed) return [];

		let parsedWhole = false;
		try {
			const parsed = JSON.parse(trimmed) as unknown;
			parsedWhole = true;
			return parseRawChatMessages(parsed);
		} catch {
			// Fall back to JSONL line-by-line parsing.
		}
		if (!parsedWhole) {
			const lines = trimmed.split(/\r?\n/);
			for (const line of lines) {
				const l = line.trim();
				if (!l) continue;
				const parsed = JSON.parse(l) as unknown;
				items.push(parsed);
			}
		}
	} else {
		throw new Error('Unsupported raw chat content format');
	}

	const result: ParsedRawChatMessage[] = [];
	for (const item of items) {
		const msg = normalizeRawMessage(item);
		if (msg) {
			result.push(msg);
		}
	}
	return result;
}

export function wrapElementLike(elements: HTMLElement[]): JQueryLike {
	const wrapper: Record<string | number, unknown> = {
		length: elements.length,
		text(): string {
			return elements.map((el) => el.textContent ?? '').join('');
		},
		html(): string {
			return elements[0]?.innerHTML ?? '';
		},
		find(selector: string): JQueryLike {
			const matched: HTMLElement[] = [];
			for (const el of elements) {
				if (typeof el.querySelectorAll !== 'function') continue;
				const nodes = el.querySelectorAll(selector);
				for (let i = 0; i < nodes.length; i++) {
					matched.push(nodes[i] as HTMLElement);
				}
			}
			return wrapElementLike(matched);
		}
	};
	for (let i = 0; i < elements.length; i++) {
		wrapper[i] = elements[i];
	}
	return wrapper as unknown as JQueryLike;
}

function getWindowJQuery(): ((input?: unknown) => unknown) | null {
	if (typeof window === 'undefined') return null;
	const win = window as unknown as Record<string, unknown>;
	const candidate = win.$ ?? win.jQuery;
	return typeof candidate === 'function' ? (candidate as (input?: unknown) => unknown) : null;
}

function resolveCharacterId(deps: ThResourceDeps, charName?: string): number {
	const trimmed = typeof charName === 'string' ? charName.trim() : '';
	if (!trimmed || trimmed === 'current') {
		return deps.getCharacterId();
	}
	const curId = deps.getCharacterId();
	if (String(curId) === trimmed) {
		return curId;
	}
	const chars = deps.getBootstrap()?.characters ?? [];
	const match = chars.find((c) => c.name === trimmed || String(c.id) === trimmed);
	if (!match) {
		throw new Error(`Character not found: ${trimmed}`);
	}
	return match.id;
}

function resolvePresetId(deps: ThResourceDeps, presetName?: string): number | null {
	const trimmed = typeof presetName === 'string' ? presetName.trim() : '';
	if (!trimmed || trimmed === 'in_use') {
		return deps.getActivePresetId();
	}
	const activeId = deps.getActivePresetId();
	if (activeId !== null && String(activeId) === trimmed) {
		return activeId;
	}
	const presets = deps.getBootstrap()?.presets ?? [];
	const match = presets.find((p) => p.name === trimmed || String(p.id) === trimmed);
	if (!match) {
		throw new Error(`Preset not found: ${trimmed}`);
	}
	return match.id;
}

function resolveDisplayMacros(
	deps: ThResourceDeps,
	characterName?: string
): DisplayMacros {
	const bs = deps.getBootstrap();
	let charName = characterName ?? '';
	if (!charName) {
		const curCharId = deps.getCharacterId();
		const matchedChar = bs?.characters?.find((c) => c.id === curCharId);
		charName = matchedChar?.name ?? '';
	}
	let userName = '';
	const curPersonaId = bs?.current_persona_id;
	if (curPersonaId !== null && curPersonaId !== undefined) {
		const matchedPersona = bs?.personas?.find((p) => p.id === curPersonaId);
		userName = matchedPersona?.name ?? '';
	}
	return { charName, userName };
}

function resolveScopedRegexBucket(
	deps: ThResourceDeps,
	option?: TavernRegexOption
): { list: RegexScript[] } {
	const cached = deps.getRegexes();
	const globalList = cached.global ?? [];
	const presetList = cached.preset ?? [];
	const charList = cached.character ?? [];

	if (!option || option.type === 'all') {
		return { list: [...globalList, ...presetList, ...charList] };
	}
	if (option.type === 'global') {
		return { list: globalList };
	}
	if (option.type === 'character') {
		const targetId = resolveCharacterId(deps, option.name);
		return { list: targetId === deps.getCharacterId() ? charList : [] };
	}
	if (option.type === 'preset') {
		const targetId = resolvePresetId(deps, option.name);
		return { list: targetId !== null && targetId === deps.getActivePresetId() ? presetList : [] };
	}
	return { list: [] };
}

function safeSnapshotSchema(schema: unknown): unknown {
	try {
		return deepClone(schema);
	} catch {
		return schema;
	}
}

export interface ThMiscApis {
	// Tavern Regex write & format (3)
	formatAsTavernRegexedString: (
		text: string,
		source: TavernRegexSource,
		destination: TavernRegexDestination,
		option?: FormatAsTavernRegexedStringOption
	) => string;
	replaceTavernRegexes: (
		regexes: TavernRegex[],
		option?: TavernRegexOption
	) => Promise<void>;
	updateTavernRegexesWith: (
		updater: (regexes: TavernRegex[]) => TavernRegex[] | Promise<TavernRegex[]>,
		option?: TavernRegexOption
	) => Promise<TavernRegex[]>;

	// Displayed Messages & Rotate (4)
	rotateChatMessages: (
		begin: number,
		middle: number,
		end: number,
		option?: RotateChatMessagesOption
	) => Promise<void>;
	retrieveDisplayedMessage: (messageId: number) => JQueryLike | unknown;
	formatAsDisplayedMessage: (
		text: string,
		option?: FormatAsDisplayedMessageOption
	) => string;
	refreshOneMessage: (messageId: number) => Promise<void>;

	// Chat History & Raw Import (7)
	getChatHistoryBrief: (charName?: string) => Promise<ChatHistoryBriefItem[]>;
	getChatHistoryDetail: (
		chatIdOrName: number | string,
		charName?: string
	) => Promise<ChatDetail>;
	importRawCharacter: (filename: string, fileOrBlob: Blob | File | string | object) => Promise<Response>;
	importRawPreset: (filename: string, content: Blob | string | object) => Promise<Response>;
	importRawWorldbook: (filename: string, content: Blob | string | object) => Promise<Response>;
	importRawChat: (filename: string, content: Blob | string | object | unknown[]) => Promise<ImportRawChatResult>;
	importRawTavernRegex: (filename: string, content: unknown) => boolean;

	// Scripts / MacroLike / VariableSchema (7)
	getAllEnabledScriptButtons: () => Record<string, ScriptButton[]>;
	getScriptTrees: (option?: ScriptTreeOption) => ScriptTreeEntry[];
	replaceScriptTrees: (trees: ScriptTreeEntry[], option?: ScriptTreeOption) => void;
	updateScriptTreesWith: (
		updater: (trees: ScriptTreeEntry[]) => ScriptTreeEntry[] | Promise<ScriptTreeEntry[]>,
		option?: ScriptTreeOption
	) => Promise<ScriptTreeEntry[]>;
	registerMacroLike: (
		regex: RegExp,
		replace: string | ((...args: string[]) => string)
	) => void;
	unregisterMacroLike: (regex: RegExp) => void;
	registerVariableSchema: (schema: unknown, option?: VariableSchemaOption) => void;
}

export function createThMiscApis(deps: ThResourceDeps): ThMiscApis {
	let writeQueue: Promise<void> = Promise.resolve();
	const variableSchemas = new Map<string, { schema: unknown; option?: VariableSchemaOption }>();

	function enqueueWrite(op: string, task: () => Promise<void>): void {
		writeQueue = writeQueue.then(async () => {
			try {
				await task();
			} catch (err) {
				const message = err instanceof Error ? err.message : String(err);
				compatReport.recordWriteFailure(op, message);
			}
		});
	}

	async function replaceSingleScopeRegexes(
		scope: RegexScope,
		ownerId: number,
		regexes: TavernRegex[]
	): Promise<RegexScript[]> {
		const mapped = regexes.map((tr, idx) => fromTavernRegex(tr, idx));
		const updated = await api.replaceRegexScripts(scope, ownerId, mapped);
		const normalized = Array.isArray(updated) ? updated : [];
		const shouldUpdateCache =
			scope === 'global' ||
			(scope === 'character' && ownerId === deps.getCharacterId()) ||
			(scope === 'preset' && ownerId === deps.getActivePresetId());
		if (shouldUpdateCache) {
			deps.setRegexesCache(scope, normalized);
		}
		return normalized;
	}

	// 1. Tavern Regex write & format
	function formatAsTavernRegexedString(
		text: string,
		source: TavernRegexSource,
		destination: TavernRegexDestination,
		option?: FormatAsTavernRegexedStringOption
	): string {
		if (!text) return text;
		const cached = deps.getRegexes();
		const macros = resolveDisplayMacros(deps, option?.character_name);
		const fmtOpts: FormatTavernRegexOptions = {
			placement: source,
			destination,
			is_markdown: destination === 'display',
			is_prompt: destination === 'prompt',
			is_edit: option?.is_edit,
			depth: option?.depth
		};

		// Apply scope-by-scope so global -> preset -> character order is guaranteed
		// even when numeric `order` values overlap across scopes.
		let out = text;
		for (const bucket of [cached.global, cached.preset, cached.character]) {
			if (bucket && bucket.length > 0) {
				out = applyTavernRegexFormat(out, bucket, fmtOpts, macros);
			}
		}
		return out;
	}

	async function replaceTavernRegexes(
		regexes: TavernRegex[],
		option?: TavernRegexOption
	): Promise<void> {
		const list = Array.isArray(regexes) ? regexes : [];
		if (option?.type === 'all') {
			const cached = deps.getRegexes();
			const scopeById = new Map<string, RegexScope>();
			for (const s of ['global', 'preset', 'character'] as const) {
				for (const item of cached[s] ?? []) {
					scopeById.set(String(item.id), s);
				}
			}
			const grouped: Record<RegexScope, TavernRegex[]> = {
				global: [],
				preset: [],
				character: []
			};
			for (const tr of list) {
				const scope = scopeById.get(String(tr.id)) ?? 'global';
				grouped[scope].push(tr);
			}
			await replaceSingleScopeRegexes('global', 0, grouped.global);
			const presetId = deps.getActivePresetId();
			if (presetId !== null) {
				await replaceSingleScopeRegexes('preset', presetId, grouped.preset);
			}
			const charId = deps.getCharacterId();
			if (charId > 0) {
				await replaceSingleScopeRegexes('character', charId, grouped.character);
			}
			return;
		}

		const scope: RegexScope = option?.type ?? 'global';
		let ownerId = 0;
		if (scope === 'character') {
			ownerId = resolveCharacterId(deps, option && 'name' in option ? option.name : undefined);
		} else if (scope === 'preset') {
			const resolved = resolvePresetId(deps, option && 'name' in option ? option.name : undefined);
			if (resolved === null) {
				throw new Error('No active preset for preset regex scope');
			}
			ownerId = resolved;
		}
		await replaceSingleScopeRegexes(scope, ownerId, list);
	}

	async function updateTavernRegexesWith(
		updater: (regexes: TavernRegex[]) => TavernRegex[] | Promise<TavernRegex[]>,
		option?: TavernRegexOption
	): Promise<TavernRegex[]> {
		const { list } = resolveScopedRegexBucket(deps, option);
		const current = sortRegexScripts(list).map(toTavernRegex);
		const next = await updater(current);
		await replaceTavernRegexes(next, option);
		const refreshed = resolveScopedRegexBucket(deps, option).list;
		if (refreshed.length > 0 || (Array.isArray(next) && next.length === 0)) {
			return sortRegexScripts(refreshed).map(toTavernRegex);
		}
		return Array.isArray(next) ? next : [];
	}

	// 2. Displayed Messages & Rotate
	async function rotateChatMessages(
		begin: number,
		middle: number,
		end: number,
		option?: RotateChatMessagesOption
	): Promise<void> {
		if (!Number.isInteger(begin) || !Number.isInteger(middle) || !Number.isInteger(end)) {
			throw new Error('rotateChatMessages requires integer begin, middle, and end indices');
		}
		const floors = deps.getFloors();
		const leafId = option?.leaf_id ?? floors[floors.length - 1]?.dbId;
		if (!Number.isInteger(leafId) || (leafId as number) <= 0) {
			throw new Error('Cannot rotate chat messages: missing valid leaf_id');
		}
		const chatId = deps.getChatId();
		await api.rotateChatMessages(chatId, {
			leaf_id: leafId as number,
			begin,
			middle,
			end
		});
		await deps.refreshBootstrap();
		const refreshMode = option?.refresh ?? 'all';
		if (refreshMode !== 'none') {
			await deps.emitEvent(tavern_events.MESSAGE_UPDATED, begin);
			if (refreshMode === 'all') {
				await deps.emitEvent(tavern_events.CHAT_CHANGED, String(chatId));
			}
		}
	}

	function retrieveDisplayedMessage(messageId: number): JQueryLike | unknown {
		const el = deps.retrieveMessageElement?.(messageId) ?? null;
		const jq = getWindowJQuery();
		if (jq) {
			return el ? jq(el) : jq();
		}
		return wrapElementLike(el ? [el] : []);
	}

	function formatAsDisplayedMessage(
		text: string,
		option?: FormatAsDisplayedMessageOption
	): string {
		return deps.formatDisplayText(text, {
			role: option?.role ?? 'assistant',
			depth: option?.depth ?? 0
		});
	}

	async function refreshOneMessage(messageId: number): Promise<void> {
		await deps.refreshMessageView?.(messageId);
		const floor = deps.getFloors().find((f) => f.message_id === messageId);
		if (floor?.role === 'user') {
			await deps.emitEvent(tavern_events.USER_MESSAGE_RENDERED, messageId);
		} else if (floor?.role === 'assistant') {
			await deps.emitEvent(tavern_events.CHARACTER_MESSAGE_RENDERED, messageId, 'normal');
		}
	}

	// 3. Chat History & Raw Import
	async function getChatHistoryBrief(charName?: string): Promise<ChatHistoryBriefItem[]> {
		const charId = resolveCharacterId(deps, charName);
		const chats = await api.listCharacterChats(charId);
		return chats.map((item) => ({
			id: item.id,
			title: item.title,
			file_name: item.title || `chat-${item.id}`,
			updated_at: item.updated_at,
			floor_count: item.floor_count
		}));
	}

	async function getChatHistoryDetail(
		chatIdOrName: number | string,
		charName?: string
	): Promise<ChatDetail> {
		let targetId: number | null = null;
		if (typeof chatIdOrName === 'number' && Number.isInteger(chatIdOrName) && chatIdOrName > 0) {
			targetId = chatIdOrName;
		} else if (typeof chatIdOrName === 'string') {
			const trimmed = chatIdOrName.trim();
			const charId = resolveCharacterId(deps, charName);
			const chats = await api.listCharacterChats(charId);
			const matched = chats.find(
				(c) =>
					String(c.id) === trimmed ||
					c.title === trimmed ||
					(c.title || `chat-${c.id}`) === trimmed
			);
			if (matched) {
				targetId = matched.id;
			} else if (/^\d+$/.test(trimmed)) {
				targetId = Number(trimmed);
			}
		}
		if (targetId === null || !Number.isInteger(targetId) || targetId <= 0) {
			throw new Error(`Chat not found: ${String(chatIdOrName)}`);
		}
		return api.getChat(targetId, { includeSwipes: true });
	}

	async function importRawResourceAndRefresh(
		filename: string,
		content: Blob | File | string | object
	): Promise<Response> {
		const blob = toImportBlob(content);
		const res = await api.importRawResource(blob, filename);
		if (res.ok) {
			await deps.refreshBootstrap();
		}
		return res;
	}

	function importRawCharacter(
		filename: string,
		fileOrBlob: Blob | File | string | object
	): Promise<Response> {
		return importRawResourceAndRefresh(filename, fileOrBlob);
	}

	function importRawPreset(
		filename: string,
		content: Blob | string | object
	): Promise<Response> {
		return importRawResourceAndRefresh(filename, content);
	}

	function importRawWorldbook(
		filename: string,
		content: Blob | string | object
	): Promise<Response> {
		return importRawResourceAndRefresh(filename, content);
	}

	async function importRawChat(
		filename: string,
		content: Blob | string | object | unknown[]
	): Promise<ImportRawChatResult> {
		const chatId = deps.getChatId();
		if (!Number.isInteger(chatId) || chatId <= 0) {
			throw new Error('Cannot import raw chat: no active chat_id');
		}
		const normalizedContent = content instanceof Blob ? await content.text() : content;
		const messages = parseRawChatMessages(normalizedContent);
		for (const msg of messages) {
			await api.appendChatMessage(chatId, msg.role, msg.content, msg.compat_vars, {
				is_hidden: msg.is_hidden,
				extra: msg.extra
			});
		}
		await deps.refreshBootstrap();
		await deps.onChatListChanged?.();
		await deps.emitEvent(tavern_events.CHAT_CHANGED, String(chatId));
		return {
			chat_id: chatId,
			imported_count: messages.length,
			filename
		};
	}

	function importRawTavernRegex(filename: string, content: unknown): boolean {
		const validated = parseRawTavernRegexPayload(content);
		if (!validated.ok) {
			return false;
		}
		const blob = new Blob([validated.serialized], { type: 'application/json' });
		enqueueWrite('importRawTavernRegex', async () => {
			const res = await api.importRawResource(blob, filename);
			if (!res.ok) {
				throw new Error(`importRawTavernRegex failed (${res.status})`);
			}
			const refreshed = await api.listRegex('global', 0);
			deps.setRegexesCache('global', Array.isArray(refreshed) ? refreshed : []);
		});
		return true;
	}

	// 4. Scripts / MacroLike / VariableSchema
	function getAllEnabledScriptButtons(): Record<string, ScriptButton[]> {
		const out: Record<string, ScriptButton[]> = {};
		const entries = deps.getScriptButtonsAll() ?? [];
		for (const entry of entries) {
			const visible = (entry.buttons ?? [])
				.filter((btn) => btn.visible !== false)
				.map((btn) => ({ ...btn }));
			if (visible.length > 0) {
				out[entry.scriptId] = visible;
			}
		}
		return out;
	}

	function getScriptTrees(option?: ScriptTreeOption): ScriptTreeEntry[] {
		const type: ScriptTreeScope = option?.type ?? 'character';
		if (type === 'global') {
			return [];
		}
		const trees = deps.getBootstrap()?.script_trees;
		if (!trees) return [];
		return deepClone(type === 'preset' ? trees.preset ?? [] : trees.character ?? []);
	}

	function replaceScriptTrees(trees: ScriptTreeEntry[], option?: ScriptTreeOption): void {
		const type: ScriptTreeScope = option?.type ?? 'character';
		if (type === 'global') {
			compatReport.recordUnimplemented(deps.getCardName(), 'replaceScriptTrees(global)');
			return;
		}
		const cloned = deepClone(Array.isArray(trees) ? trees : []);
		let isCurrentTarget = false;
		try {
			isCurrentTarget =
				type === 'character'
					? resolveCharacterId(deps, option?.name) === deps.getCharacterId()
					: (() => {
							const target = resolvePresetId(deps, option?.name);
							return target !== null && target === deps.getActivePresetId();
						})();
		} catch {
			isCurrentTarget = false;
		}

		if (isCurrentTarget) {
			const bs = deps.getBootstrap();
			if (bs?.script_trees) {
				if (type === 'character') {
					bs.script_trees.character = cloned as CardScriptFull[];
				} else {
					bs.script_trees.preset = cloned as PresetScript[];
				}
			}
		}

		enqueueWrite(`replaceScriptTrees(${type})`, async () => {
			if (type === 'character') {
				const charId = resolveCharacterId(deps, option?.name);
				await api.replaceCharacterScripts(charId, cloned);
			} else {
				const presetId = resolvePresetId(deps, option?.name);
				if (presetId === null) {
					throw new Error('No active preset for preset script tree scope');
				}
				await api.replacePresetScripts(presetId, cloned);
			}
		});
	}

	async function updateScriptTreesWith(
		updater: (trees: ScriptTreeEntry[]) => ScriptTreeEntry[] | Promise<ScriptTreeEntry[]>,
		option?: ScriptTreeOption
	): Promise<ScriptTreeEntry[]> {
		const current = getScriptTrees(option);
		const next = await updater(current);
		replaceScriptTrees(next, option);
		return getScriptTrees(option);
	}

	function registerMacroLike(
		regex: RegExp,
		replace: string | ((...args: string[]) => string)
	): void {
		deps.registerMacroLikeEntry(regex, replace);
		compatReport.recordUnimplemented(
			deps.getCardName(),
			'registerMacroLike (runtime-partial: display & substitudeMacros only; backend prompt invisible)'
		);
	}

	function unregisterMacroLike(regex: RegExp): void {
		deps.unregisterMacroLikeEntry(regex);
	}

	function registerVariableSchema(schema: unknown, option?: VariableSchemaOption): void {
		const key = typeof option?.type === 'string' && option.type ? option.type : 'default';
		variableSchemas.set(key, {
			schema: safeSnapshotSchema(schema),
			option: option ? (safeSnapshotSchema(option) as VariableSchemaOption) : undefined
		});
	}

	return {
		formatAsTavernRegexedString,
		replaceTavernRegexes,
		updateTavernRegexesWith,
		rotateChatMessages,
		retrieveDisplayedMessage,
		formatAsDisplayedMessage,
		refreshOneMessage,
		getChatHistoryBrief,
		getChatHistoryDetail,
		importRawCharacter,
		importRawPreset,
		importRawWorldbook,
		importRawChat,
		importRawTavernRegex,
		getAllEnabledScriptButtons,
		getScriptTrees,
		replaceScriptTrees,
		updateScriptTreesWith,
		registerMacroLike,
		unregisterMacroLike,
		registerVariableSchema
	};
}
