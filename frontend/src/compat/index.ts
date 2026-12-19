import { api, ApiError } from '../lib/api.ts';
import { compatReport } from '../lib/compatReport.ts';
import { applyDisplayMacros } from '../lib/display/regex.ts';
import type { CompatGlobal, CompatInjectPrompt } from '../lib/display/compatLoader.ts';
import type { RegexScript } from '../lib/types.ts';
import {
	CompatSyncCache,
	deepClone,
	deleteByPath,
	getByPath,
	mergeDeep,
	setByPath
} from './cache.ts';
import { CompatEventBus, iframe_events, tavern_events, type EventListenerFn } from './events.ts';
import { createMvuGlobal, MVU_EVENTS, normalizeMvuData, type MvuData } from './mvu.ts';
import { KNOWN_TAVERN_HELPER_APIS } from './knownApis.ts';
import { wrapWithCompatProxy } from './proxy.ts';
import { executeSlashCommand, type SlashExecContext } from './slash.ts';
import { st_event_types, TopSillyTavern } from './stContext.ts';
import {
	DEFAULT_LOREBOOK_SETTINGS,
	diffLoreEntryPatch,
	fromLegacyLorebookEntry,
	fromWorldbookEntry,
	resolveCharWorldbookNames,
	toLegacyLorebookEntry,
	toWorldbookEntry,
	type CharWorldbookNames,
	type LegacyLorebookEntry,
	type LorebookSettings,
	type WorldbookEntry,
	type WorldbookEntryInput
} from './worldbook.ts';
import type {
	CallGenerateOptions,
	CompatChatMessage,
	CompatHostHooks,
	CreateChatMessagesOption,
	GenerateOptions,
	GetChatMessagesOption,
	InjectPromptsOptions,
	ScriptButton,
	ScriptPromptInjection,
	SetChatMessagesOption,
	VariableOption
} from './types.ts';

export interface IframeBindingRequest {
	iframeId: string;
	floor?: number;
	iframeWindow?: Window;
	scriptId?: string;
	scriptName?: string;
	initialButtons?: ScriptButton[];
}

// Compatibility baseline versions reported to TavernHelper / SillyTavern card scripts:
// JS-Slash-Runner main (95e7051) / SillyTavern release (72aa6b3).
const COMPAT_TAVERN_HELPER_VERSION = '4.13.1';
const COMPAT_TAVERN_VERSION = '1.19.1';

const PRESET_SYSTEM_PROMPT_IDS = new Set(['main', 'nsfw', 'jailbreak', 'enhanceDefinitions']);
const PRESET_PLACEHOLDER_PROMPT_IDS = new Set([
	'worldInfoBefore',
	'personaDescription',
	'charDescription',
	'charPersonality',
	'scenario',
	'worldInfoAfter',
	'dialogueExamples',
	'chatHistory'
]);

function isPresetPromptLike(prompt: unknown): prompt is { id: string } {
	return (
		typeof prompt === 'object' &&
		prompt !== null &&
		typeof (prompt as { id?: unknown }).id === 'string'
	);
}

function isPresetSystemPrompt(prompt: unknown): boolean {
	return isPresetPromptLike(prompt) && PRESET_SYSTEM_PROMPT_IDS.has(prompt.id);
}

function isPresetPlaceholderPrompt(prompt: unknown): boolean {
	return isPresetPromptLike(prompt) && PRESET_PLACEHOLDER_PROMPT_IDS.has(prompt.id);
}

function isPresetNormalPrompt(prompt: unknown): boolean {
	return (
		isPresetPromptLike(prompt) &&
		!PRESET_SYSTEM_PROMPT_IDS.has(prompt.id) &&
		!PRESET_PLACEHOLDER_PROMPT_IDS.has(prompt.id)
	);
}

function parseMessageIdFromIframeName(iframeName: string): number {
	if (typeof iframeName !== 'string') {
		throw new Error(`Invalid message iframe name: ${String(iframeName)}`);
	}
	const match = /^(?:at-frame-(\d+)-|TH-message--(\d+)--)/.exec(iframeName);
	if (!match) {
		throw new Error(`"${iframeName}" is not a message iframe name`);
	}
	const raw = match[1] ?? match[2];
	const id = Number(raw);
	if (!Number.isInteger(id) || id < 0) {
		throw new Error(`Invalid message id in iframe name "${iframeName}"`);
	}
	return id;
}

interface TavernRegex {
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

type TavernRegexOption =
	{ type: 'global' } | { type: 'character'; name?: string } | { type: 'preset'; name?: string };

const REGEX_SCOPE_RANK: Record<string, number> = {
	global: 0,
	preset: 1,
	character: 2
};

function sortRegexScripts(list: readonly RegexScript[]): RegexScript[] {
	return [...list].sort((a, b) => {
		const ra = REGEX_SCOPE_RANK[a.scope] ?? 99;
		const rb = REGEX_SCOPE_RANK[b.scope] ?? 99;
		if (ra !== rb) return ra - rb;
		if (a.order !== b.order) return a.order - b.order;
		return a.id - b.id;
	});
}

function toTavernRegex(r: RegexScript): TavernRegex {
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

class CompatHostRuntime implements CompatGlobal {
	readonly cache = new CompatSyncCache();
	readonly bus = new CompatEventBus();
	private hooks: CompatHostHooks = {};
	private scriptButtonsMap = new Map<string, ScriptButton[]>();
	private injectedPrompts = new Map<
		string,
		{
			id: string;
			role: 'system' | 'user' | 'assistant';
			content: string;
			position: string;
			depth: number;
			once: boolean;
			inFlight?: boolean;
		}
	>();
	private initPromise: Promise<void> | null = null;
	private loadedChatId = 0;
	private activeGenerations = new Map<string, AbortController>();
	readonly topMvu = createMvuGlobal(this.cache, this.bus, () => undefined, {
		substituteMacros: (text) => this.substitudeMacros(text)
	});
	readonly topST = new TopSillyTavern(this.bus, this.cache, {
		generateRaw: (prompts) => this.runGenerateRaw({ ordered_prompts: prompts }),
		runSlash: (text) => executeSlashCommand(text, this.buildSlashContext(undefined)),
		substituteParams: (text) => this.substitudeMacros(text),
		generate: async (type) => {
			if (!this.hooks.onGenerate) throw new Error('generate is unavailable outside a chat');
			await this.hooks.onGenerate(type);
		}
	});

	[key: string]: unknown;

	setHooks(hooks: CompatHostHooks) {
		this.hooks = hooks;
		this.cache.onVariablesChanged = hooks.onVariablesChanged;
		this.cache.onStateChanged = hooks.onStateChanged;
	}

	async initChat(chatId: number, hooks?: CompatHostHooks): Promise<void> {
		if (hooks) {
			this.setHooks(hooks);
		}
		if (this.loadedChatId === chatId && this.initPromise) {
			return this.initPromise;
		}
		if (this.loadedChatId !== chatId) {
			this.injectedPrompts.clear();
		}
		this.loadedChatId = chatId;
		this.initPromise = Promise.all([this.topST.setChat(chatId), this.cache.load(chatId)])
			.then(() => undefined)
			.catch((err) => {
				compatReport.recordWriteFailure(
					'initChat',
					err instanceof Error ? err.message : String(err)
				);
			});
		return this.initPromise;
	}

	/** Sets the preset that top-level scripts see as SillyTavern's chat-completion preset. */
	async setActivePreset(presetId: number | null): Promise<void> {
		await Promise.all([
			this.topST.setPreset(presetId),
			this.cache.loadPresetVars(presetId),
			this.cache.loadPresetRegexes(presetId)
		]);
	}

	async flushWrites(): Promise<void> {
		await this.cache.flushWrites();
	}

	async preloadScriptVars(scriptIds: string[]): Promise<void> {
		await Promise.allSettled(
			scriptIds.filter(Boolean).map((sid) => this.cache.ensureScriptVars(sid))
		);
	}

	async refreshCache(chatId?: number): Promise<void> {
		const id = chatId ?? this.cache.chatId;
		if (!id) return;
		await this.cache.flushWrites();
		this.loadedChatId = id;
		this.initPromise = this.cache.load(id).catch((err) => {
			compatReport.recordWriteFailure(
				'refreshCache',
				err instanceof Error ? err.message : String(err)
			);
		});
		await this.initPromise;
	}

	setInitialScriptButtons(scriptId: string, buttons: ScriptButton[]) {
		this.scriptButtonsMap.set(scriptId, deepClone(buttons ?? []));
	}

	getAllScriptButtons(): Array<{ scriptId: string; buttons: ScriptButton[] }> {
		const out: Array<{ scriptId: string; buttons: ScriptButton[] }> = [];
		for (const [scriptId, buttons] of this.scriptButtonsMap.entries()) {
			out.push({ scriptId, buttons: deepClone(buttons) });
		}
		return out;
	}

	async triggerScriptButton(ownerId: string, buttonName: string): Promise<void> {
		await this.bus.emit(`at_script_btn::${ownerId}::${buttonName}`);
	}

	async emitHostEvent(event: string, ...args: unknown[]): Promise<void> {
		if (event === tavern_events.CHAT_CHANGED) {
			this.injectedPrompts.clear();
		}
		await this.bus.emit(event, ...args);
	}

	injectPrompts = (
		prompts: ScriptPromptInjection[],
		options?: InjectPromptsOptions
	): { uninject: () => void } => {
		const addedIds: string[] = [];
		if (Array.isArray(prompts)) {
			const once = Boolean(options?.once);
			for (const item of prompts) {
				if (!item || typeof item !== 'object') continue;
				const id = item.id !== undefined && item.id !== null ? String(item.id) : '';
				if (!id) continue;
				const role = item.role ?? 'system';
				if (role !== 'system' && role !== 'user' && role !== 'assistant') continue;
				const content =
					typeof item.content === 'string' ? item.content : String(item.content ?? '');
				if (!content.trim()) {
					this.injectedPrompts.delete(id);
					continue;
				}
				// should_scan (re-scanning injected content for lorebook keywords) is intentionally not implemented.
				this.injectedPrompts.set(id, {
					id,
					role,
					content,
					position: typeof item.position === 'string' && item.position ? item.position : 'in_chat',
					depth: typeof item.depth === 'number' && Number.isFinite(item.depth) ? item.depth : 0,
					once: once || Boolean(item.once),
					inFlight: false
				});
				addedIds.push(id);
			}
		}
		return {
			uninject: () => this.uninjectPrompts(addedIds)
		};
	};

	uninjectPrompts = (ids: string[] | string): void => {
		if (typeof ids === 'string') {
			this.injectedPrompts.delete(ids);
			return;
		}
		if (!Array.isArray(ids)) return;
		for (const id of ids) {
			if (id !== undefined && id !== null) {
				this.injectedPrompts.delete(String(id));
			}
		}
	};

	consumeInjectedPrompts = (): CompatInjectPrompt[] => {
		const out: CompatInjectPrompt[] = [];
		for (const entry of this.injectedPrompts.values()) {
			if (entry.once) {
				entry.inFlight = true;
			}
			// position 'none' only feeds lorebook scanning in ST, which we don't do, so it never reaches the prompt.
			if (entry.position === 'none') continue;
			if (
				(entry.role === 'system' || entry.role === 'user' || entry.role === 'assistant') &&
				entry.content.trim() !== ''
			) {
				out.push({
					role: entry.role,
					content: entry.content,
					position: entry.position,
					depth: entry.depth
				});
			}
		}
		return out;
	};

	finishGenerationInjects = (): void => {
		for (const [id, entry] of this.injectedPrompts.entries()) {
			if (entry.once && entry.inFlight) {
				this.injectedPrompts.delete(id);
			}
		}
	};

	private mvuDataAtFloor(floor: number): MvuData {
		return normalizeMvuData(this.cache.getMessageVars(floor));
	}

	captureMvuData(floors: number[]): Record<number, MvuData> {
		const snapshots: Record<number, MvuData> = {};
		for (const floor of floors) {
			snapshots[floor] = this.mvuDataAtFloor(floor);
		}
		return snapshots;
	}

	async emitMvuVariableUpdates(oldData: Record<number, MvuData>): Promise<void> {
		for (const [rawFloor, previous] of Object.entries(oldData)) {
			const updated = this.mvuDataAtFloor(Number(rawFloor));
			await this.bus.emit(MVU_EVENTS.VARIABLE_UPDATE_ENDED, updated, previous);
		}
	}

	unregisterIframe = (iframeId: string): void => {
		if (!iframeId) return;
		this.bus.clearOwner(iframeId);
		if (this.scriptButtonsMap.has(iframeId)) {
			this.scriptButtonsMap.delete(iframeId);
			this.hooks.onScriptButtonsChange?.(iframeId, []);
		}
	};

	reportIframeError = (info: {
		iframeId: string;
		floor?: number;
		message: string;
		stack?: string;
	}): void => {
		compatReport.recordError({
			source: info.iframeId || 'iframe',
			floor: info.floor,
			message: info.message,
			stack: info.stack
		});
	};

	private getCardName(): string {
		return this.cache.characterDetail?.name || this.cache.chatDetail?.character_name || 'card';
	}

	substitudeMacros = (text: string): string => {
		if (!text) return '';
		const charName =
			this.cache.chatDetail?.display?.char_name ?? this.cache.chatDetail?.character_name ?? '';
		const userName =
			this.cache.chatDetail?.display?.user_name ?? this.cache.chatDetail?.persona_name ?? 'User';
		let out = applyDisplayMacros(text, { charName, userName });
		out = out.replace(/\{\{lastMessageId\}\}/gi, String(this.getLastMessageId()));
		out = out.replace(/\{\{getvar::([^}]+)\}\}/gi, (_m, name: string) => {
			const v = this.cache.variables.chat[name.trim()];
			return v === undefined || v === null ? '' : typeof v === 'string' ? v : JSON.stringify(v);
		});
		out = out.replace(/\{\{getglobalvar::([^}]+)\}\}/gi, (_m, name: string) => {
			const v = this.cache.variables.global[name.trim()];
			return v === undefined || v === null ? '' : typeof v === 'string' ? v : JSON.stringify(v);
		});
		return out;
	};

	getLastMessageId = (): number => {
		return Math.max(0, this.cache.floors.length - 1);
	};

	getMessageId = (iframeName: string): number => {
		return parseMessageIdFromIframeName(iframeName);
	};

	getTavernHelperVersion = (): string => COMPAT_TAVERN_HELPER_VERSION;

	getTavernVersion = (): string => COMPAT_TAVERN_VERSION;

	getCurrentCharacterName = (): string | null => {
		return this.cache.characterDetail?.name || this.cache.chatDetail?.character_name || null;
	};

	getCurrentCharacterId = (): string | null => {
		return this.cache.characterDetail?.avatar || this.cache.chatDetail?.character_avatar || null;
	};

	getCharacterNames = (): string[] => {
		const name = this.getCurrentCharacterName();
		return name ? [name] : [];
	};

	getCharacterIds = (): string[] => {
		const id = this.getCurrentCharacterId();
		return id ? [id] : [];
	};

	getLoadedPresetName = (): string => {
		return this.topST.getLoadedPresetName();
	};

	isCharacterTavernRegexesEnabled = (): boolean => true;

	// Upstream types require `option`; when omitted by JS callers, return all scopes
	// in canonical execution order (global -> preset -> character, then order, then id).
	getTavernRegexes = (option?: TavernRegexOption): TavernRegex[] => {
		const cached = this.cache.regexes ?? { global: [], character: [], preset: [] };
		let filtered: RegexScript[];
		if (!option || typeof option !== 'object') {
			filtered = [...cached.global, ...cached.preset, ...cached.character];
		} else if (option.type === 'global') {
			filtered = cached.global;
		} else if (option.type === 'character') {
			const name = option.name;
			const curName = this.getCurrentCharacterName();
			const curId = this.getCurrentCharacterId();
			if (name && name !== 'current' && name !== curName && name !== curId) {
				filtered = [];
			} else {
				filtered = cached.character;
			}
		} else if (option.type === 'preset') {
			const name = option.name;
			const curPreset = this.getLoadedPresetName();
			if (name && name !== 'in_use' && name !== curPreset) {
				filtered = [];
			} else {
				filtered = cached.preset;
			}
		} else {
			filtered = [];
		}
		return sortRegexScripts(filtered).map(toTavernRegex);
	};

	stopGenerationById = (generationId: string): boolean => {
		if (!generationId) return false;
		const ctrl = this.activeGenerations.get(generationId);
		if (!ctrl) return false;
		this.activeGenerations.delete(generationId);
		ctrl.abort();
		return true;
	};

	stopAllGeneration = (): boolean => {
		let stopped = false;
		if (this.activeGenerations.size > 0) {
			const ctrls = [...this.activeGenerations.values()];
			this.activeGenerations.clear();
			for (const ctrl of ctrls) {
				ctrl.abort();
			}
			stopped = true;
		}
		if (this.hooks.onStopGeneration?.()) {
			stopped = true;
		}
		return stopped;
	};

	getCharData = () => {
		const ch = this.cache.characterDetail;
		if (!ch) return null;
		return deepClone({
			name: ch.name,
			avatar: ch.avatar,
			description: ch.description,
			personality: ch.personality,
			scenario: ch.scenario,
			first_mes: ch.first_mes,
			first_messages: [ch.first_mes, ...(ch.alt_greetings ?? [])],
			mes_example: ch.mes_example,
			creator_notes: ch.creator_notes,
			tags: ch.tags
		});
	};

	getCharAvatarPath = (): string => {
		return this.cache.characterDetail?.avatar ?? this.cache.chatDetail?.character_avatar ?? '';
	};

	getCharWorldbookNames = (_charName?: string): CharWorldbookNames => {
		return resolveCharWorldbookNames(
			this.cache.chatLorebooks,
			this.cache.lorebooks,
			this.cache.characterDetail?.lorebook_id ?? null
		);
	};

	private async refreshLorebooksCache(): Promise<void> {
		const [books, bound] = await Promise.all([
			api.listLorebooks(),
			this.cache.chatId ? api.getChatLorebooks(this.cache.chatId) : Promise.resolve([])
		]);
		this.cache.lorebooks = books;
		if (this.cache.chatId) {
			this.cache.chatLorebooks = bound;
			this.hooks.onLorebooksChange?.(bound);
		}
	}

	private async findLorebookByName(name: string) {
		const books = await api.listLorebooks();
		this.cache.lorebooks = books;
		const book = books.find((b) => b.name === name);
		if (!book) {
			throw new Error(`Worldbook "${name}" not found`);
		}
		return book;
	}

	getWorldbookNames = (): string[] => {
		return this.cache.lorebooks.map((b) => b.name);
	};

	getChatWorldbookName = (): string | null => {
		return resolveCharWorldbookNames(
			this.cache.chatLorebooks,
			this.cache.lorebooks,
			this.cache.characterDetail?.lorebook_id ?? null
		).primary;
	};

	rebindChatWorldbook = async (name: string | null): Promise<void> => {
		const chatId = this.cache.chatId;
		if (!chatId) throw new Error('no active chat');
		let nextIds: number[] = [];
		if (name !== null && name !== '') {
			const book = await this.findLorebookByName(name);
			nextIds = [book.id];
		}
		const bound = await api.setChatLorebooks(chatId, nextIds);
		this.cache.chatLorebooks = bound;
		this.hooks.onLorebooksChange?.(bound);
	};

	getWorldbook = async (name: string): Promise<WorldbookEntry[]> => {
		const book = await this.findLorebookByName(name);
		const entries = await api.listLoreEntries(book.id);
		return entries.map(toWorldbookEntry);
	};

	private async replaceWorldbookInternal(
		name: string,
		entries: WorldbookEntryInput[]
	): Promise<WorldbookEntry[]> {
		const book = await this.findLorebookByName(name);
		const existing = await api.listLoreEntries(book.id);
		const existingById = new Map(existing.map((e) => [e.id, e]));
		const seenIds = new Set<number>();
		const result: WorldbookEntry[] = [];

		for (const wbEntry of Array.isArray(entries) ? entries : []) {
			if (!wbEntry || typeof wbEntry !== 'object') continue;
			const uid =
				typeof wbEntry.uid === 'number' && Number.isFinite(wbEntry.uid) ? wbEntry.uid : null;
			if (uid !== null && existingById.has(uid)) {
				seenIds.add(uid);
				const orig = existingById.get(uid)!;
				const mapped = fromWorldbookEntry(wbEntry, orig);
				const patch = diffLoreEntryPatch(orig, mapped);
				if (patch) {
					const updated = await api.patchLoreEntry(orig.id, patch);
					result.push(toWorldbookEntry(updated));
				} else {
					result.push(toWorldbookEntry(orig));
				}
			} else {
				const mapped = fromWorldbookEntry(wbEntry);
				const created = await api.createLoreEntry(book.id, mapped);
				result.push(toWorldbookEntry(created));
			}
		}

		for (const orig of existing) {
			if (!seenIds.has(orig.id)) {
				await api.deleteLoreEntry(orig.id);
			}
		}

		return result;
	}

	replaceWorldbook = async (name: string, entries: WorldbookEntryInput[]): Promise<void> => {
		await this.replaceWorldbookInternal(name, entries);
	};

	updateWorldbookWith = async (
		name: string,
		updater: (entries: WorldbookEntry[]) => WorldbookEntryInput[] | Promise<WorldbookEntryInput[]>,
		_options?: { render?: boolean }
	): Promise<WorldbookEntry[]> => {
		const current = await this.getWorldbook(name);
		const next = await updater(current);
		return this.replaceWorldbookInternal(name, next);
	};

	createWorldbook = async (name: string, entries?: WorldbookEntryInput[]): Promise<boolean> => {
		const books = await api.listLorebooks();
		if (books.some((b) => b.name === name)) {
			this.cache.lorebooks = books;
			return false;
		}
		const created = await api.createLorebook(name);
		if (Array.isArray(entries)) {
			for (const entry of entries) {
				if (!entry || typeof entry !== 'object') continue;
				const mapped = fromWorldbookEntry(entry);
				await api.createLoreEntry(created.id, mapped);
			}
		}
		await this.refreshLorebooksCache();
		return true;
	};

	createOrReplaceWorldbook = async (
		name: string,
		entries?: WorldbookEntryInput[]
	): Promise<boolean> => {
		const books = await api.listLorebooks();
		this.cache.lorebooks = books;
		if (books.some((b) => b.name === name)) {
			await this.replaceWorldbookInternal(name, entries ?? []);
			await this.refreshLorebooksCache();
			return false;
		}
		await this.createWorldbook(name, entries);
		return true;
	};

	deleteWorldbook = async (name: string): Promise<boolean> => {
		const books = await api.listLorebooks();
		const book = books.find((b) => b.name === name);
		if (!book) {
			this.cache.lorebooks = books;
			return false;
		}
		await api.deleteLorebook(book.id);
		this.cache.lorebooks = books.filter((b) => b.id !== book.id);
		const nextBound = this.cache.chatLorebooks.filter((b) => b.id !== book.id);
		if (nextBound.length !== this.cache.chatLorebooks.length) {
			this.cache.chatLorebooks = nextBound;
			this.hooks.onLorebooksChange?.(nextBound);
		}
		return true;
	};

	createWorldbookEntries = async (
		name: string,
		entries: WorldbookEntryInput[]
	): Promise<{ worldbook: WorldbookEntry[]; new_entries: WorldbookEntry[] }> => {
		const book = await this.findLorebookByName(name);
		const newEntries: WorldbookEntry[] = [];
		for (const entry of Array.isArray(entries) ? entries : []) {
			if (!entry || typeof entry !== 'object') continue;
			const mapped = fromWorldbookEntry(entry);
			const created = await api.createLoreEntry(book.id, mapped);
			newEntries.push(toWorldbookEntry(created));
		}
		const all = await api.listLoreEntries(book.id);
		return {
			worldbook: all.map(toWorldbookEntry),
			new_entries: newEntries
		};
	};

	deleteWorldbookEntries = async (
		name: string,
		predicate: (entry: WorldbookEntry) => boolean
	): Promise<{ worldbook: WorldbookEntry[]; deleted_entries: WorldbookEntry[] }> => {
		const book = await this.findLorebookByName(name);
		const existing = await api.listLoreEntries(book.id);
		const remaining: WorldbookEntry[] = [];
		const deleted: WorldbookEntry[] = [];
		for (const orig of existing) {
			const wb = toWorldbookEntry(orig);
			if (predicate(wb)) {
				await api.deleteLoreEntry(orig.id);
				deleted.push(wb);
			} else {
				remaining.push(wb);
			}
		}
		return {
			worldbook: remaining,
			deleted_entries: deleted
		};
	};

	getGlobalWorldbookNames = (): string[] => [];

	rebindCharWorldbooks = async (
		_charName: string,
		_worldbooks: Partial<CharWorldbookNames>
	): Promise<void> => {
		compatReport.recordUnimplemented(this.getCardName(), 'rebindCharWorldbooks');
	};

	getOrCreateChatWorldbook = async (
		_chatName: 'current',
		worldbookName?: string
	): Promise<string> => {
		const existing = this.getChatWorldbookName();
		if (existing) return existing;
		const targetName =
			typeof worldbookName === 'string' && worldbookName.trim()
				? worldbookName.trim()
				: `${this.getCardName()} - chat ${this.cache.chatId || Date.now()}`;
		await this.createWorldbook(targetName);
		await this.rebindChatWorldbook(targetName);
		return targetName;
	};

	getLorebooks = (): string[] => this.getWorldbookNames();

	getLorebookSettings = (): LorebookSettings => ({
		...DEFAULT_LOREBOOK_SETTINGS,
		selected_global_lorebooks: []
	});

	setLorebookSettings = (_settings: Partial<LorebookSettings>): void => {
		compatReport.recordUnimplemented(this.getCardName(), 'setLorebookSettings');
	};

	getCharLorebooks = (option?: {
		name?: string;
		type?: 'all' | 'primary' | 'additional';
	}): CharWorldbookNames => {
		const res = this.getCharWorldbookNames(option?.name);
		const type = option?.type ?? 'all';
		return {
			primary: type === 'additional' ? null : res.primary,
			additional: type === 'primary' ? [] : res.additional
		};
	};

	getCurrentCharPrimaryLorebook = (): string | null => this.getCharWorldbookNames().primary;

	setCurrentCharLorebooks = async (_lorebooks: Partial<CharWorldbookNames>): Promise<void> => {
		compatReport.recordUnimplemented(this.getCardName(), 'setCurrentCharLorebooks');
	};

	getChatLorebook = (): string | null => this.getChatWorldbookName();

	setChatLorebook = (lorebook: string | null): Promise<void> => this.rebindChatWorldbook(lorebook);

	getOrCreateChatLorebook = (lorebook?: string): Promise<string> =>
		this.getOrCreateChatWorldbook('current', lorebook);

	getLorebookEntries = async (lorebook: string): Promise<LegacyLorebookEntry[]> => {
		const entries = await this.getWorldbook(lorebook);
		return entries.map((entry, idx) => toLegacyLorebookEntry(entry, idx));
	};

	replaceLorebookEntries = async (
		lorebook: string,
		entries: Partial<LegacyLorebookEntry>[]
	): Promise<void> => {
		const mapped = (Array.isArray(entries) ? entries : [])
			.filter((e): e is Partial<LegacyLorebookEntry> => Boolean(e && typeof e === 'object'))
			.map((e) => fromLegacyLorebookEntry(e));
		await this.replaceWorldbook(lorebook, mapped);
	};

	updateLorebookEntriesWith = async (
		lorebook: string,
		updater: (
			entries: LegacyLorebookEntry[]
		) => Partial<LegacyLorebookEntry>[] | Promise<Partial<LegacyLorebookEntry>[]>
	): Promise<LegacyLorebookEntry[]> => {
		const updated = await this.updateWorldbookWith(lorebook, async (current) => {
			const baseByUid = new Map(current.map((entry) => [entry.uid, entry]));
			const legacy = current.map((entry, idx) => toLegacyLorebookEntry(entry, idx));
			const nextLegacy = await updater(legacy);
			return (Array.isArray(nextLegacy) ? nextLegacy : [])
				.filter((e): e is Partial<LegacyLorebookEntry> => Boolean(e && typeof e === 'object'))
				.map((e) => {
					const base =
						typeof e.uid === 'number' && Number.isFinite(e.uid) ? baseByUid.get(e.uid) : undefined;
					return fromLegacyLorebookEntry(e, base);
				});
		});
		return updated.map((entry, idx) => toLegacyLorebookEntry(entry, idx));
	};

	setLorebookEntries = async (
		lorebook: string,
		entries: Array<Pick<LegacyLorebookEntry, 'uid'> & Partial<LegacyLorebookEntry>>
	): Promise<LegacyLorebookEntry[]> => {
		const patchByUid = new Map<number, Partial<LegacyLorebookEntry>>();
		for (const item of Array.isArray(entries) ? entries : []) {
			if (!item || typeof item !== 'object') continue;
			if (typeof item.uid === 'number' && Number.isFinite(item.uid)) {
				patchByUid.set(item.uid, item);
			}
		}
		const updated = await this.updateWorldbookWith(lorebook, (current) =>
			current.map((entry) => {
				const patch = patchByUid.get(entry.uid);
				return patch ? fromLegacyLorebookEntry(patch, entry) : entry;
			})
		);
		return updated.map((entry, idx) => toLegacyLorebookEntry(entry, idx));
	};

	createLorebookEntries = async (
		lorebook: string,
		entries: Partial<LegacyLorebookEntry>[]
	): Promise<{ entries: LegacyLorebookEntry[]; new_uids: number[] }> => {
		const mapped = (Array.isArray(entries) ? entries : [])
			.filter((e): e is Partial<LegacyLorebookEntry> => Boolean(e && typeof e === 'object'))
			.map((e) => fromLegacyLorebookEntry(e));
		const res = await this.createWorldbookEntries(lorebook, mapped);
		return {
			entries: res.worldbook.map((entry, idx) => toLegacyLorebookEntry(entry, idx)),
			new_uids: res.new_entries.map((entry) => entry.uid)
		};
	};

	deleteLorebookEntries = async (
		lorebook: string,
		uids: number[]
	): Promise<{ entries: LegacyLorebookEntry[]; delete_occurred: boolean }> => {
		const uidSet = new Set(Array.isArray(uids) ? uids : []);
		const res = await this.deleteWorldbookEntries(lorebook, (entry) => uidSet.has(entry.uid));
		return {
			entries: res.worldbook.map((entry, idx) => toLegacyLorebookEntry(entry, idx)),
			delete_occurred: res.deleted_entries.length > 0
		};
	};

	errorCatched = <T extends (...args: unknown[]) => unknown>(fn: T): T => {
		return ((...args: unknown[]) => {
			try {
				const res = fn(...args);
				if (res && typeof (res as Promise<unknown>).catch === 'function') {
					return (res as Promise<unknown>).catch((err) => {
						compatReport.recordError({
							source: this.getCardName(),
							message: err instanceof Error ? err.message : String(err),
							stack: err instanceof Error ? err.stack : undefined
						});
						throw err;
					});
				}
				return res;
			} catch (err) {
				compatReport.recordError({
					source: this.getCardName(),
					message: err instanceof Error ? err.message : String(err),
					stack: err instanceof Error ? err.stack : undefined
				});
				throw err;
			}
		}) as T;
	};

	private resolveVarTarget(
		option: VariableOption | undefined,
		boundFloor: number | undefined,
		scriptKey: string
	):
		| { kind: 'scope'; scope: 'global' | 'character' | 'chat' | 'preset' }
		| { kind: 'extension'; key: string }
		| { kind: 'script'; key: string }
		| { kind: 'message'; floor: number | 'latest'; skipSystem: boolean } {
		const t = option?.type ?? 'chat';
		if (t === 'global' || t === 'character' || t === 'chat') {
			return { kind: 'scope', scope: t };
		}
		if (t === 'preset') {
			if (!this.cache.activePresetId) {
				throw new Error('No active preset for preset variable scope');
			}
			return { kind: 'scope', scope: 'preset' };
		}
		if (t === 'extension') {
			const extId = typeof option?.extension_id === 'string' ? option.extension_id.trim() : '';
			if (!extId) {
				throw new Error('extension_id is required for extension variable scope');
			}
			return { kind: 'extension', key: extId };
		}
		if (t === 'script') {
			const optId = typeof option?.script_id === 'string' ? option.script_id.trim() : '';
			const sKey = optId || scriptKey || 'default';
			return { kind: 'script', key: sKey };
		}
		if (t === 'message') {
			if (option?.message_id !== undefined && option.message_id !== 'latest') {
				const rawId = option.message_id;
				const n = this.cache.floors.length;
				if (typeof rawId !== 'number' || !Number.isInteger(rawId) || rawId < -n || rawId >= n) {
					throw new Error(`Message ID ${String(rawId)} is out of range (valid: [${-n}, ${n - 1}])`);
				}
				return { kind: 'message', floor: rawId, skipSystem: false };
			}
			if (option?.message_id === 'latest' || boundFloor === undefined) {
				return { kind: 'message', floor: 'latest', skipSystem: true };
			}
			return { kind: 'message', floor: boundFloor, skipSystem: false };
		}
		compatReport.recordUnimplemented(this.getCardName(), `variables(${String(t)})`);
		throw new Error(`Unsupported variable scope "${String(t)}"`);
	}

	private readVars(
		option: VariableOption | undefined,
		boundFloor: number | undefined,
		scriptKey: string
	): Record<string, unknown> {
		const target = this.resolveVarTarget(option, boundFloor, scriptKey);
		if (target.kind === 'scope') {
			return this.cache.getScopedVars(target.scope);
		}
		if (target.kind === 'extension') {
			return this.cache.getScopedVars('extension', target.key);
		}
		if (target.kind === 'script') {
			return this.cache.getScopedVars('script', target.key);
		}
		return this.cache.getMessageVars(target.floor, { skipSystem: target.skipSystem });
	}

	private writeVars(
		vars: Record<string, unknown>,
		option: VariableOption | undefined,
		boundFloor: number | undefined,
		scriptKey: string
	): void {
		const target = this.resolveVarTarget(option, boundFloor, scriptKey);
		if (target.kind === 'scope') {
			void this.cache.setScopedVars(target.scope, vars);
			return;
		}
		if (target.kind === 'extension') {
			void this.cache.setScopedVars('extension', vars, target.key);
			return;
		}
		if (target.kind === 'script') {
			void this.cache.setScopedVars('script', vars, target.key);
			return;
		}
		this.cache.setMessageVars(target.floor, vars, { skipSystem: target.skipSystem });
	}

	private getChatMessages(
		range: string | number,
		option: GetChatMessagesOption = {}
	): CompatChatMessage[] {
		const floors = this.cache.floors;
		if (floors.length === 0) return [];

		let startIdx = 0;
		let endIdx = floors.length - 1;

		if (typeof range === 'number') {
			const idx = range < 0 ? floors.length + range : range;
			startIdx = idx;
			endIdx = idx;
		} else {
			const normalized = String(range)
				.replace(/\{\{lastMessageId\}\}/gi, String(floors.length - 1))
				.trim();
			const rangeMatch = /^(-?\d+)\s*-\s*(-?\d+)$/.exec(normalized);
			if (rangeMatch) {
				const a = Number(rangeMatch[1]);
				const b = Number(rangeMatch[2]);
				startIdx = a < 0 ? floors.length + a : a;
				endIdx = b < 0 ? floors.length + b : b;
			} else if (/^-?\d+$/.test(normalized)) {
				const single = Number(normalized);
				const idx = single < 0 ? floors.length + single : single;
				startIdx = idx;
				endIdx = idx;
			}
		}

		if (startIdx > endIdx || endIdx < 0 || startIdx >= floors.length) {
			return [];
		}
		startIdx = Math.max(0, startIdx);
		endIdx = Math.min(floors.length - 1, endIdx);

		const roleFilter = option.role ?? 'all';
		const hideFilter = option.hide_state ?? 'all';
		const includeSwipes = Boolean(option.include_swipes);

		const result: CompatChatMessage[] = [];
		for (let i = startIdx; i <= endIdx; i++) {
			const f = floors[i];
			if (roleFilter !== 'all' && f.role !== roleFilter) continue;
			if (hideFilter === 'hidden' && !f.is_hidden) continue;
			if (hideFilter === 'unhidden' && f.is_hidden) continue;

			if (includeSwipes) {
				result.push(
					deepClone({
						message_id: f.message_id,
						name: f.name,
						role: f.role,
						is_hidden: f.is_hidden,
						message: f.message,
						data: f.data,
						extra: f.extra,
						swipe_id: f.swipe_id,
						swipes: f.swipes,
						swipes_data: f.swipes_data
					})
				);
			} else {
				result.push(
					deepClone({
						message_id: f.message_id,
						name: f.name,
						role: f.role,
						is_hidden: f.is_hidden,
						message: f.message,
						data: f.data,
						extra: f.extra
					})
				);
			}
		}
		return result;
	}

	private async setChatMessages(
		updates: Array<{ message_id: number } & Partial<CompatChatMessage>>,
		option: SetChatMessagesOption = {}
	): Promise<void> {
		const refresh = option.refresh ?? 'affected';
		const affected: number[] = [];

		let swipeChanged = false;

		for (const upd of updates) {
			const idx = this.cache.resolveFloorIndex(upd.message_id);
			if (idx === -1) continue;
			const floor = this.cache.floors[idx];

			if (upd.message !== undefined && upd.message !== floor.message) {
				floor.message = upd.message;
				const swipeIdx = floor.swipe_id ?? 0;
				if (Array.isArray(floor.swipes) && swipeIdx >= 0 && swipeIdx < floor.swipes.length) {
					floor.swipes[swipeIdx] = upd.message;
				}
				try {
					await api.patchMessage(floor.dbId, upd.message);
				} catch (err) {
					compatReport.recordWriteFailure(
						`patchMessage(#${floor.message_id})`,
						err instanceof ApiError ? err.message : String(err)
					);
				}
			}
			if (upd.data && typeof upd.data === 'object' && !Array.isArray(upd.data)) {
				this.cache.setMessageVars(floor.message_id, upd.data as Record<string, unknown>);
			}
			if (
				typeof upd.swipe_id === 'number' &&
				floor.siblingIds[upd.swipe_id] !== undefined &&
				upd.swipe_id !== floor.swipe_id
			) {
				try {
					await api.selectMessage(floor.siblingIds[upd.swipe_id]);
					swipeChanged = true;
				} catch (err) {
					compatReport.recordWriteFailure(
						`selectMessage(#${floor.message_id})`,
						err instanceof ApiError ? err.message : String(err)
					);
				}
			}
			affected.push(floor.message_id);
		}

		if (swipeChanged) {
			await this.refreshCache();
		}

		if (refresh !== 'none') {
			await this.hooks.onRefreshChat?.();
			for (const id of affected) {
				await this.bus.emit(tavern_events.MESSAGE_UPDATED, id);
				if (refresh === 'affected') {
					const idx = this.cache.resolveFloorIndex(id);
					const role = idx !== -1 ? this.cache.floors[idx].role : undefined;
					if (role === 'user') {
						await this.bus.emit(tavern_events.USER_MESSAGE_RENDERED, id);
					} else if (role === 'assistant') {
						await this.bus.emit(tavern_events.CHARACTER_MESSAGE_RENDERED, id, 'normal');
					}
				}
			}
			if (refresh === 'all') {
				await this.bus.emit(tavern_events.CHAT_CHANGED, String(this.cache.chatId));
			}
		}
	}

	private async createChatMessages(
		items: Array<{
			role: 'system' | 'assistant' | 'user';
			message: string;
			data?: Record<string, unknown>;
		}>,
		option: CreateChatMessagesOption = {}
	): Promise<void> {
		const chatId = this.cache.chatId;
		if (!chatId) return;
		const refresh = option.refresh ?? 'affected';
		const createdIds: number[] = [];

		for (const item of items) {
			try {
				let compatVars: Record<string, unknown> | undefined;
				if (item.data && typeof item.data === 'object' && !Array.isArray(item.data)) {
					const filtered: Record<string, unknown> = {};
					for (const [k, v] of Object.entries(item.data)) {
						if (k !== 'stat_data') filtered[k] = v;
					}
					if (Object.keys(filtered).length > 0) compatVars = filtered;
				}
				const msg = await api.appendChatMessage(chatId, item.role, item.message ?? '', compatVars);
				createdIds.push(msg.floor);
			} catch (err) {
				compatReport.recordWriteFailure(
					'createChatMessages',
					err instanceof ApiError ? err.message : String(err)
				);
			}
		}

		await this.refreshCache(chatId);
		if (refresh !== 'none') {
			await this.hooks.onRefreshChat?.();
		}
		for (const id of createdIds) {
			const f = this.cache.floors[id];
			if (f?.role === 'user') {
				await this.bus.emit(tavern_events.MESSAGE_SENT, id, 'extension');
			} else {
				await this.bus.emit(tavern_events.MESSAGE_RECEIVED, id, 'extension');
			}
		}
	}

	private async deleteChatMessages(
		ids: number[],
		option: SetChatMessagesOption = {}
	): Promise<void> {
		const refresh = option.refresh ?? 'affected';
		const dbIds: Array<{ floor: number; dbId: number }> = [];
		for (const rawId of ids) {
			const idx = this.cache.resolveFloorIndex(rawId);
			if (idx !== -1) {
				dbIds.push({ floor: this.cache.floors[idx].message_id, dbId: this.cache.floors[idx].dbId });
			}
		}
		// Delete highest floors first so earlier IDs aren't removed as descendants prematurely
		dbIds.sort((a, b) => b.floor - a.floor);
		const deletedFloors: number[] = [];
		for (const item of dbIds) {
			if (item.floor === 0) continue;
			try {
				await api.deleteMessage(item.dbId);
				deletedFloors.push(item.floor);
			} catch (err) {
				compatReport.recordWriteFailure(
					`deleteMessage(#${item.floor})`,
					err instanceof ApiError ? err.message : String(err)
				);
			}
		}
		await this.refreshCache(this.cache.chatId);
		if (refresh !== 'none') {
			await this.hooks.onRefreshChat?.();
		}
		for (const floor of deletedFloors) {
			await this.bus.emit(tavern_events.MESSAGE_DELETED, floor);
		}
	}

	private async runGenerate(config: GenerateOptions): Promise<string> {
		const chatId = this.cache.chatId;
		if (!chatId) throw new Error('no active chat');
		const genId =
			config.generation_id || `gen-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`;
		const ctrl = new AbortController();
		this.activeGenerations.set(genId, ctrl);
		await this.bus.emit(iframe_events.GENERATION_STARTED, genId);
		try {
			const res = await api.generateCompatText(
				chatId,
				{
					mode: 'generate',
					user_input: config.user_input ?? ''
				},
				ctrl.signal
			);
			await this.bus.emit(iframe_events.GENERATION_ENDED, res.text, genId);
			return res.text;
		} catch (err) {
			await this.bus.emit(iframe_events.GENERATION_ENDED, '', genId);
			throw err;
		} finally {
			if (this.activeGenerations.get(genId) === ctrl) {
				this.activeGenerations.delete(genId);
			}
		}
	}

	private async runGenerateRaw(config: GenerateOptions): Promise<string> {
		const chatId = this.cache.chatId;
		if (!chatId) throw new Error('no active chat');
		const genId =
			config.generation_id || `genraw-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`;
		const ctrl = new AbortController();
		this.activeGenerations.set(genId, ctrl);
		await this.bus.emit(iframe_events.GENERATION_STARTED, genId);

		const prompts: Array<{ role: 'system' | 'user' | 'assistant'; content: string }> = [];
		const ch = this.cache.characterDetail;
		for (const item of config.ordered_prompts ?? []) {
			if (typeof item === 'string') {
				switch (item) {
					case 'char_description':
						if (ch?.description) prompts.push({ role: 'system', content: ch.description });
						break;
					case 'char_personality':
						if (ch?.personality) prompts.push({ role: 'system', content: ch.personality });
						break;
					case 'scenario':
						if (ch?.scenario) prompts.push({ role: 'system', content: ch.scenario });
						break;
					case 'chat_history':
						for (const f of this.cache.floors) {
							prompts.push({ role: f.role, content: f.message });
						}
						break;
					case 'user_input':
						if (config.user_input) {
							prompts.push({ role: 'user', content: config.user_input });
						}
						break;
				}
			} else if (item && typeof item === 'object' && 'content' in item) {
				prompts.push({ role: item.role, content: item.content });
			}
		}

		try {
			const res = await api.generateCompatText(
				chatId,
				{
					mode: 'raw',
					user_input: prompts.length === 0 ? (config.user_input ?? '') : '',
					prompts
				},
				ctrl.signal
			);
			await this.bus.emit(iframe_events.GENERATION_ENDED, res.text, genId);
			return res.text;
		} catch (err) {
			await this.bus.emit(iframe_events.GENERATION_ENDED, '', genId);
			throw err;
		} finally {
			if (this.activeGenerations.get(genId) === ctrl) {
				this.activeGenerations.delete(genId);
			}
		}
	}

	private async runCallGenerate(opts: CallGenerateOptions) {
		const chatId = this.cache.chatId;
		if (!chatId) throw new Error('no active chat');
		const sessionId = `xb-${Date.now()}`;
		const prompts = [...(opts.orderedPrompts ?? []), ...(opts.injections ?? [])].filter(
			(p): p is { role: 'system' | 'user' | 'assistant'; content: string } =>
				typeof p === 'object' && p !== null && 'role' in p && 'content' in p
		);
		const res = await api.generateCompatText(chatId, {
			mode: prompts.length > 0 ? 'raw' : 'generate',
			user_input: opts.userInput ?? '',
			prompts: prompts.length > 0 ? prompts : undefined
		});
		if (opts.streaming?.onChunk) {
			opts.streaming.onChunk(res.text, res.text);
		}
		return {
			success: true,
			result: res.text,
			sessionId,
			metadata: {}
		};
	}

	private buildSlashContext(boundFloor: number | undefined): SlashExecContext {
		return {
			getVar: (scope, name) => this.cache.variables[scope][name],
			setVar: (scope, name, value) => {
				const cur = this.cache.getScopeVars(scope);
				cur[name] = value;
				this.cache.setScopeVars(scope, cur);
			},
			getMessageVar: (path) => {
				const targetFloor = boundFloor !== undefined ? boundFloor : 'latest';
				const stat = this.cache.getMessageStateData(targetFloor);
				return getByPath(stat, path);
			},
			setMessageVar: (path, value) => {
				const targetFloor = boundFloor !== undefined ? boundFloor : 'latest';
				const stat = this.cache.getMessageStateData(targetFloor);
				setByPath(stat, path, value);
				this.cache.setMessageStateData(targetFloor, stat);
			},
			deleteMessageVar: (path) => {
				const targetFloor = boundFloor !== undefined ? boundFloor : 'latest';
				const stat = this.cache.getMessageStateData(targetFloor);
				deleteByPath(stat, path);
				this.cache.setMessageStateData(targetFloor, stat);
			},
			echo: (text) => {
				this.hooks.onToast?.('info', text);
			},
			send: async (text) => {
				await this.createChatMessages([{ role: 'user', message: text }], { refresh: 'all' });
			},
			sendAs: async (_name, text) => {
				await this.createChatMessages([{ role: 'assistant', message: text }], { refresh: 'all' });
			},
			trigger: async () => {
				if (this.hooks.onTriggerTurn) {
					await this.hooks.onTriggerTurn();
				}
			},
			newChat: async () => {
				if (this.hooks.onNewChat) {
					await this.hooks.onNewChat();
				}
			},
			gen: async (prompt) => {
				return this.runGenerate({ user_input: prompt });
			},
			genraw: async (prompt) => {
				return this.runGenerateRaw({
					user_input: prompt,
					ordered_prompts: ['user_input']
				});
			},
			substitudeMacros: this.substitudeMacros,
			reportUnknown: (cmd) => {
				compatReport.recordUnimplemented(this.getCardName(), `/${cmd}`);
			}
		};
	}

	createIframeBindings = (req: IframeBindingRequest): Record<string, unknown> => {
		const ownerId =
			req.iframeId || req.scriptId || `anon-${Math.random().toString(36).slice(2, 8)}`;
		const boundFloor = req.floor;
		const stableScriptKey =
			req.scriptId?.trim() ||
			(req.scriptName?.trim() ? `name:${req.scriptName.trim()}` : '') ||
			req.iframeId?.trim() ||
			'default';
		const scriptKey = req.scriptName || req.scriptId || ownerId;

		if (req.scriptId && req.initialButtons) {
			const cloned = deepClone(req.initialButtons);
			this.scriptButtonsMap.set(ownerId, cloned);
			this.hooks.onScriptButtonsChange?.(ownerId, cloned);
		}

		const getCurrentMessageId = (): number => {
			if (typeof boundFloor === 'number') return boundFloor;
			return this.getLastMessageId();
		};
		const getIframeName = (): string => ownerId;

		const getVariables = (option?: VariableOption) =>
			this.readVars(option, boundFloor, stableScriptKey);

		// TavernHelper's getAllVariables: global < character < chat < message
		// (this iframe's floor, or the latest non-system floor for scripts), later wins.
		const getAllVariables = (): Record<string, unknown> => {
			let merged: Record<string, unknown> = {};
			for (const scope of ['global', 'character', 'chat'] as const) {
				merged = deepMergeVars(merged, this.cache.getScopeVars(scope));
			}
			const floor = boundFloor !== undefined ? boundFloor : 'latest';
			const msgVars = this.cache.getMessageVars(floor, { skipSystem: boundFloor === undefined });
			return deepMergeVars(merged, msgVars);
		};

		const replaceVariables = (vars: Record<string, unknown>, option?: VariableOption) =>
			this.writeVars(vars, option, boundFloor, stableScriptKey);

		const updateVariablesWith = (
			updater: (
				vars: Record<string, unknown>
			) => Record<string, unknown> | Promise<Record<string, unknown>>,
			option?: VariableOption
		) => {
			const cur = getVariables(option);
			const res = updater(cur);
			if (res && typeof (res as Promise<Record<string, unknown>>).then === 'function') {
				return (res as Promise<Record<string, unknown>>).then((next) => {
					replaceVariables(next, option);
					return next;
				});
			}
			replaceVariables(res as Record<string, unknown>, option);
			return res;
		};

		const insertOrAssignVariables = (vars: Record<string, unknown>, option?: VariableOption) => {
			const cur = getVariables(option);
			const next = mergeDeep(cur, vars, false);
			replaceVariables(next, option);
			return next;
		};

		const insertVariables = (vars: Record<string, unknown>, option?: VariableOption) => {
			const cur = getVariables(option);
			const next = mergeDeep(cur, vars, true);
			replaceVariables(next, option);
			return next;
		};

		const deleteVariable = (path: string, option?: VariableOption) => {
			const cur = getVariables(option);
			const deleted = deleteByPath(cur, path);
			if (deleted) replaceVariables(cur, option);
			return { variables: cur, delete_occurred: deleted };
		};

		const eventOn = (ev: string, fn: EventListenerFn) => this.bus.on(ownerId, ev, fn);
		const eventOnce = (ev: string, fn: EventListenerFn) => this.bus.once(ownerId, ev, fn);
		const eventMakeFirst = (ev: string, fn: EventListenerFn) => this.bus.makeFirst(ownerId, ev, fn);
		const eventMakeLast = (ev: string, fn: EventListenerFn) => this.bus.makeLast(ownerId, ev, fn);
		const eventEmit = (ev: string, ...args: unknown[]) => this.bus.emit(ev, ...args);
		const eventEmitAndWait = (ev: string, ...args: unknown[]): void =>
			this.bus.emitSync(ev, ...args);
		const eventRemoveListener = (ev: string, fn: EventListenerFn) =>
			this.bus.remove(ownerId, ev, fn);
		const eventClearEvent = (ev: string) => this.bus.clearEvent(ownerId, ev);
		const eventClearListener = (fn: EventListenerFn) => this.bus.clearListener(ownerId, fn);
		const eventClearAll = () => this.bus.clearOwner(ownerId);

		const getButtonEvent = (buttonName: string) => `at_script_btn::${ownerId}::${buttonName}`;
		const eventOnButton = (buttonName: string, fn: EventListenerFn) =>
			eventOn(getButtonEvent(buttonName), fn);
		const getScriptButtons = () => deepClone(this.scriptButtonsMap.get(ownerId) ?? []);
		const replaceScriptButtons = (buttons: ScriptButton[]) => {
			const next = deepClone(Array.isArray(buttons) ? buttons : []);
			this.scriptButtonsMap.set(ownerId, next);
			this.hooks.onScriptButtonsChange?.(ownerId, next);
		};
		const appendInexistentScriptButtons = (buttons: ScriptButton[]) => {
			const cur = getScriptButtons();
			const existing = new Set(cur.map((b) => b.name));
			for (const b of buttons) {
				if (!existing.has(b.name)) {
					cur.push(b);
					existing.add(b.name);
				}
			}
			replaceScriptButtons(cur);
		};

		const triggerSlash = (cmd: string) =>
			executeSlashCommand(cmd, this.buildSlashContext(boundFloor));
		const STscript = triggerSlash;

		const generate = (cfg: GenerateOptions = {}) => this.runGenerate(cfg);
		const generateRaw = (cfg: GenerateOptions = {}) => this.runGenerateRaw(cfg);
		const callGenerate = (opts: CallGenerateOptions = {}) => this.runCallGenerate(opts);

		const Mvu = createMvuGlobal(this.cache, this.bus, () => boundFloor, {
			getScriptKey: () => stableScriptKey,
			substituteMacros: this.substitudeMacros
		});

		const waitGlobalInitialized = async (name: string): Promise<unknown> => {
			if (name === 'Mvu') return Mvu;
			const win = req.iframeWindow as unknown as Record<string, unknown> | undefined;
			if (win && name in win) return win[name];
			return baseBindings[name];
		};

		const SillyTavern = {
			getContext: () => ({
				chat: this.cache.floors.map((f) => ({
					name: f.name,
					is_user: f.role === 'user',
					is_system: f.role === 'system',
					mes: f.message,
					swipe_id: f.swipe_id ?? 0,
					swipes: f.swipes ?? [f.message],
					variables: f.swipes_data?.length ? deepClone(f.swipes_data) : [deepClone(f.data)]
				})),
				name1:
					this.cache.chatDetail?.display?.user_name ??
					this.cache.chatDetail?.persona_name ??
					'User',
				name2:
					this.cache.chatDetail?.display?.char_name ?? this.cache.chatDetail?.character_name ?? '',
				characters: this.cache.stCharacter ? [this.cache.stCharacter] : [],
				characterId: this.cache.stCharacter ? '0' : undefined,
				chatId: String(this.cache.chatId),
				eventSource: {
					on: eventOn,
					once: eventOnce,
					off: eventRemoveListener,
					removeListener: eventRemoveListener,
					emit: eventEmit,
					emitAndWait: eventEmitAndWait
				},
				eventTypes: st_event_types,
				event_types: st_event_types,
				substituteParams: this.substitudeMacros
			})
		};

		const baseBindings: Record<string, unknown> = {
			getVariables,
			getAllVariables,
			replaceVariables,
			insertOrAssignVariables,
			insertVariables,
			updateVariablesWith,
			deleteVariable,
			getChatMessages: (range: string | number, opt?: GetChatMessagesOption) =>
				this.getChatMessages(range, opt),
			setChatMessages: (
				msgs: Array<{ message_id: number } & Partial<CompatChatMessage>>,
				opt?: SetChatMessagesOption
			) => this.setChatMessages(msgs, opt),
			createChatMessages: (
				msgs: Array<{ role: 'system' | 'assistant' | 'user'; message: string }>,
				opt?: CreateChatMessagesOption
			) => this.createChatMessages(msgs, opt),
			deleteChatMessages: (ids: number[], opt?: SetChatMessagesOption) =>
				this.deleteChatMessages(ids, opt),
			getLastMessageId: this.getLastMessageId,
			getMessageId: this.getMessageId,
			getIframeName,
			getCurrentMessageId,
			getTavernHelperVersion: this.getTavernHelperVersion,
			getTavernVersion: this.getTavernVersion,
			eventOn,
			eventOnce,
			eventMakeFirst,
			eventMakeLast,
			eventEmit,
			eventEmitAndWait,
			eventRemoveListener,
			eventClearEvent,
			eventClearListener,
			eventClearAll,
			tavern_events,
			iframe_events,
			generate,
			generateRaw,
			stopGenerationById: this.stopGenerationById,
			stopAllGeneration: this.stopAllGeneration,
			callGenerate,
			CallGenerate: callGenerate,
			triggerSlash,
			STscript,
			stscript: STscript,
			getCurrentCharacterName: this.getCurrentCharacterName,
			getCurrentCharacterId: this.getCurrentCharacterId,
			getCharacterNames: this.getCharacterNames,
			getCharacterIds: this.getCharacterIds,
			isPresetNormalPrompt,
			isPresetSystemPrompt,
			isPresetPlaceholderPrompt,
			getLoadedPresetName: this.getLoadedPresetName,
			isCharacterTavernRegexesEnabled: this.isCharacterTavernRegexesEnabled,
			getTavernRegexes: this.getTavernRegexes,
			getCharData: this.getCharData,
			getCharAvatarPath: this.getCharAvatarPath,
			getCharWorldbookNames: this.getCharWorldbookNames,
			getGlobalWorldbookNames: this.getGlobalWorldbookNames,
			rebindCharWorldbooks: this.rebindCharWorldbooks,
			getWorldbookNames: this.getWorldbookNames,
			getChatWorldbookName: this.getChatWorldbookName,
			rebindChatWorldbook: this.rebindChatWorldbook,
			getOrCreateChatWorldbook: this.getOrCreateChatWorldbook,
			getWorldbook: this.getWorldbook,
			replaceWorldbook: this.replaceWorldbook,
			updateWorldbookWith: this.updateWorldbookWith,
			createWorldbook: this.createWorldbook,
			createOrReplaceWorldbook: this.createOrReplaceWorldbook,
			deleteWorldbook: this.deleteWorldbook,
			createWorldbookEntries: this.createWorldbookEntries,
			deleteWorldbookEntries: this.deleteWorldbookEntries,
			getLorebooks: this.getLorebooks,
			getLorebookSettings: this.getLorebookSettings,
			setLorebookSettings: this.setLorebookSettings,
			getCharLorebooks: this.getCharLorebooks,
			getCurrentCharPrimaryLorebook: this.getCurrentCharPrimaryLorebook,
			setCurrentCharLorebooks: this.setCurrentCharLorebooks,
			getChatLorebook: this.getChatLorebook,
			setChatLorebook: this.setChatLorebook,
			getOrCreateChatLorebook: this.getOrCreateChatLorebook,
			getLorebookEntries: this.getLorebookEntries,
			replaceLorebookEntries: this.replaceLorebookEntries,
			updateLorebookEntriesWith: this.updateLorebookEntriesWith,
			setLorebookEntries: this.setLorebookEntries,
			createLorebookEntries: this.createLorebookEntries,
			deleteLorebookEntries: this.deleteLorebookEntries,
			substitudeMacros: this.substitudeMacros,
			errorCatched: this.errorCatched,
			injectPrompts: this.injectPrompts,
			uninjectPrompts: this.uninjectPrompts,
			getButtonEvent,
			eventOnButton,
			getScriptButtons,
			replaceScriptButtons,
			appendInexistentScriptButtons,
			getScriptName: () => scriptKey,
			getScriptId: () => req.scriptId || ownerId,
			SillyTavern,
			Mvu,
			waitGlobalInitialized
		};

		const TavernHelper = wrapWithCompatProxy(baseBindings, () => this.getCardName());
		// Known-but-unimplemented APIs become reporting stubs so bare calls show
		// up in the compat panel instead of throwing a (often swallowed) ReferenceError.
		const stubs: Record<string, unknown> = {};
		for (const name of KNOWN_TAVERN_HELPER_APIS) {
			if (!(name in baseBindings)) {
				stubs[name] = (..._args: unknown[]) => {
					compatReport.recordUnimplemented(this.getCardName(), name);
					return undefined;
				};
			}
		}
		return {
			...stubs,
			...baseBindings,
			TavernHelper
		};
	};
}

let singleton: CompatHostRuntime | null = null;

export function installCompatHost(): CompatHostRuntime {
	const w = window as unknown as {
		AgenTavernCompat?: CompatHostRuntime;
		Mvu?: ReturnType<typeof createMvuGlobal>;
	};
	if (!singleton) {
		singleton = new CompatHostRuntime();
		singleton.topST.install();
	}
	w.AgenTavernCompat = singleton;
	if (!w.Mvu) {
		w.Mvu = singleton.topMvu;
	}
	return singleton;
}

/** Deep-merges plain objects (arrays and scalars from `b` replace those in `a`). */
function deepMergeVars(
	a: Record<string, unknown>,
	b: Record<string, unknown>
): Record<string, unknown> {
	const out: Record<string, unknown> = { ...a };
	for (const [k, v] of Object.entries(b ?? {})) {
		const prev = out[k];
		if (isPlainObject(prev) && isPlainObject(v)) {
			out[k] = deepMergeVars(prev, v);
		} else {
			out[k] = deepClone(v);
		}
	}
	return out;
}

function isPlainObject(v: unknown): v is Record<string, unknown> {
	return typeof v === 'object' && v !== null && !Array.isArray(v);
}
