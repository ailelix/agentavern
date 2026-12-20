import { api, ApiError } from '../lib/api.ts';
import { compatReport } from '../lib/compatReport.ts';
import type { STChatCompletionSettings } from '../lib/types.ts';
import type { CompatSyncCache } from './cache.ts';
import { deepClone, deleteByPath, getByPath, parsePathSegments, setByPath } from './cache.ts';
import type { CompatEventBus, EventListenerFn } from './events.ts';
import { tavern_events } from './events.ts';
import type { GenerateTurnType } from './types.ts';
import { t } from '../i18n/index.ts';

/**
 * A `window.SillyTavern` on the app's own (top) window.
 *
 * Card iframes get their own SillyTavern binding, but some 酒馆助手 scripts (e.g. the 小猫之神
 * console carried by a preset) look for the top-most window that has `SillyTavern` and run there,
 * so they can draw UI over the whole page. This exposes the slice of
 * `SillyTavern.getContext()` those scripts use: the active preset as chatCompletionSettings
 * (toggles are saved back to our preset entries), the current character as the only entry of
 * `characters` (so `characterId` is "0", as in SillyTavern it indexes that list), chat metadata,
 * extension settings, events, slash commands, and a silent chat-completion call.
 */

const OWNER = 'host-top';
const EXT_SETTINGS_KEY = 'at_st_extension_settings';
const CHAT_METADATA_PREFIX = 'at_st_chat_metadata_';
const BACKEND_EXT_SETTINGS_KEY = '__st_extension_settings__';
const BACKEND_CHAT_METADATA_KEY = '__st_chat_metadata__';

function replaceInPlace(target: Record<string, unknown>, source: Record<string, unknown>) {
	for (const k of Object.keys(target)) {
		if (!(k in source)) delete target[k];
	}
	Object.assign(target, deepClone(source));
}

function isNonEmptyObject(val: unknown): val is Record<string, unknown> {
	return Boolean(
		val && typeof val === 'object' && !Array.isArray(val) && Object.keys(val).length > 0
	);
}

function hasOwn(obj: Record<string, unknown>, key: string): boolean {
	return Object.prototype.hasOwnProperty.call(obj, key);
}

/**
 * SillyTavern event names aligned with upstream `public/scripts/events.js`.
 * Note: Per P1.2 exclusion, `WORLDINFO_*` / `WORLD_INFO_ACTIVATED` are constant names only
 * and are NOT fabricated or emitted by AgenTavern.
 */
export const st_event_types = {
	...tavern_events,
	APP_INITIALIZED: 'app_initialized',
	APP_READY: 'app_ready',
	EXTRAS_CONNECTED: 'extras_connected',
	MESSAGE_FILE_EMBEDDED: 'message_file_embedded',
	MESSAGE_REASONING_EDITED: 'message_reasoning_edited',
	MESSAGE_REASONING_DELETED: 'message_reasoning_deleted',
	MORE_MESSAGES_LOADED: 'more_messages_loaded',
	IMPERSONATE_READY: 'impersonate_ready',
	CHAT_LOADED: 'chatLoaded',
	CHAT_DELETED: 'chat_deleted',
	CHAT_RENAMED: 'chat_renamed',
	GROUP_CHAT_CREATED: 'group_chat_created',
	GROUP_CHAT_DELETED: 'group_chat_deleted',
	GROUP_UPDATED: 'group_updated',
	GROUP_MEMBER_DRAFTED: 'group_member_drafted',
	GROUP_WRAPPER_STARTED: 'group_wrapper_started',
	GROUP_WRAPPER_FINISHED: 'group_wrapper_finished',
	CHARACTER_DELETED: 'characterDeleted',
	CHARACTER_DUPLICATED: 'character_duplicated',
	CHARACTER_EDITED: 'character_edited',
	CHARACTER_RENAMED: 'character_renamed',
	CHARACTER_RENAMED_IN_PAST_CHAT: 'character_renamed_in_past_chat',
	CHARACTER_FIRST_MESSAGE_SELECTED: 'character_first_message_selected',
	CHARACTER_MANAGEMENT_DROPDOWN: 'charManagementDropdown',
	CHARACTER_PAGE_LOADED: 'character_page_loaded',
	EXTENSIONS_FIRST_LOAD: 'extensions_first_load',
	EXTENSION_SETTINGS_LOADED: 'extension_settings_loaded',
	SETTINGS_LOADED: 'settings_loaded',
	SETTINGS_LOADED_BEFORE: 'settings_loaded_before',
	SETTINGS_LOADED_AFTER: 'settings_loaded_after',
	SETTINGS_UPDATED: 'settings_updated',
	MAIN_API_CHANGED: 'main_api_changed',
	ONLINE_STATUS_CHANGED: 'online_status_changed',
	MOVABLE_PANELS_RESET: 'movable_panels_reset',
	GENERATE_BEFORE_COMBINE_PROMPTS: 'generate_before_combine_prompts',
	GENERATE_AFTER_COMBINE_PROMPTS: 'generate_after_combine_prompts',
	GENERATE_AFTER_DATA: 'generate_after_data',
	TEXT_COMPLETION_SETTINGS_READY: 'text_completion_settings_ready',
	CHAT_COMPLETION_SETTINGS_READY: 'chat_completion_settings_ready',
	CHAT_COMPLETION_PROMPT_READY: 'chat_completion_prompt_ready',
	OAI_PRESET_CHANGED_BEFORE: 'oai_preset_changed_before',
	OAI_PRESET_CHANGED_AFTER: 'oai_preset_changed_after',
	OAI_PRESET_EXPORT_READY: 'oai_preset_export_ready',
	OAI_PRESET_IMPORT_READY: 'oai_preset_import_ready',
	PRESET_CHANGED: 'preset_changed',
	PRESET_DELETED: 'preset_deleted',
	PRESET_RENAMED: 'preset_renamed',
	PRESET_RENAMED_BEFORE: 'preset_renamed_before',
	PRESET_RENAMED_AFTER: 'preset_renamed_after',
	WORLDINFO_SETTINGS_UPDATED: 'worldinfo_settings_updated',
	WORLDINFO_UPDATED: 'worldinfo_updated',
	WORLDINFO_FORCE_ACTIVATE: 'worldinfo_force_activate',
	WORLDINFO_SCAN_DONE: 'worldinfo_scan_done',
	WORLD_INFO_ACTIVATED: 'world_info_activated',
	STREAM_REASONING_DURATION: 'stream_reasoning_duration',
	IMAGE_SWIPED: 'image_swiped',
	PERSONA_CHANGED: 'persona_changed',
	PERSONA_CREATED: 'persona_created',
	PERSONA_UPDATED: 'persona_updated',
	PERSONA_DELETED: 'persona_deleted',
	CONNECTION_PROFILE_CREATED: 'connection_profile_created',
	CONNECTION_PROFILE_DELETED: 'connection_profile_deleted',
	CONNECTION_PROFILE_UPDATED: 'connection_profile_updated',
	CONNECTION_PROFILE_LOADED: 'connection_profile_loaded',
	TOOL_CALLS_PERFORMED: 'tool_calls_performed',
	TOOL_CALLS_RENDERED: 'tool_calls_rendered',
	MEDIA_ATTACHMENT_DELETED: 'media_attachment_deleted',
	FILE_ATTACHMENT_DELETED: 'file_attachment_deleted',
	SECRETS_UPDATED: 'secrets_updated',
	SECRETS_DELETED: 'secrets_deleted',
	SECRET_WRITTEN: 'secret_written',
	SECRET_ROTATED: 'secret_rotated',
	SECRET_DELETED: 'secret_deleted',
	SECRET_EDITED: 'secret_edited',
	FORCE_SET_BACKGROUND: 'force_set_background',
	ITEMIZED_PROMPTS_UPDATED: 'itemized_prompts_updated'
} as const;

type RawPrompt = { role: 'system' | 'user' | 'assistant'; content: string };

/** What the top-level context needs from the compat host. */
export interface TopSillyTavernHost {
	/** A silent chat completion over the given messages. */
	generateRaw: (prompts: RawPrompt[]) => Promise<string>;
	/** Runs a slash-command pipeline and returns its final pipe value. */
	runSlash: (text: string) => Promise<string>;
	/** Expands {{char}}/{{user}}/variable macros. */
	substituteParams: (text: string) => string;
	/** Runs a chat turn like pressing send/regenerate; resolves when the reply is saved. */
	generate: (type: GenerateTurnType) => Promise<void>;
	/** Stops an active generation if any. */
	stopGeneration?: () => boolean | void;
}

const GENERATE_TYPES = new Set<string>(['normal', 'regenerate', 'swipe']);

/** What SillyTavern's executeSlashCommandsWithOptions resolves to. */
export interface SlashCommandResult {
	interrupt: boolean;
	pipe: string;
	isBreak: boolean;
	isAborted: boolean;
	isQuietlyAborted: boolean;
	abortReason: string;
	isError: boolean;
	errorMessage: string;
}

export function emptySlashCommandResult(): SlashCommandResult {
	return {
		interrupt: false,
		pipe: '',
		isBreak: false,
		isAborted: false,
		isQuietlyAborted: false,
		abortReason: '',
		isError: false,
		errorMessage: ''
	};
}

export interface ContextVariableScopeAPI {
	get: (name: string) => unknown;
	set: (name: string, value: unknown) => unknown;
	del: (name: string) => boolean;
	add: (name: string, value: unknown) => unknown;
	inc: (name: string) => unknown;
	dec: (name: string) => unknown;
	has: (name: string) => boolean;
}

function toFiniteNumber(val: unknown): number | null {
	if (typeof val === 'number' && Number.isFinite(val)) return val;
	if (typeof val === 'string' && val.trim() !== '') {
		const n = Number(val);
		if (Number.isFinite(n)) return n;
	}
	return null;
}

function hasPathKey(obj: Record<string, unknown>, name: string): boolean {
	if (hasOwn(obj, name)) return true;
	if (!name.includes('.') && !name.includes('[')) return false;
	const segs = parsePathSegments(name);
	if (segs.length === 0) return false;
	let cur: unknown = obj;
	for (const seg of segs) {
		if (cur === null || typeof cur !== 'object') return false;
		if (Array.isArray(cur)) {
			const idx = Number(seg);
			if (!Number.isInteger(idx) || idx < 0 || idx >= cur.length) return false;
			cur = cur[idx];
		} else {
			if (!hasOwn(cur as Record<string, unknown>, seg)) return false;
			cur = (cur as Record<string, unknown>)[seg];
		}
	}
	return true;
}

function createScopeVariables(
	cache: CompatSyncCache,
	scope: 'chat' | 'global'
): ContextVariableScopeAPI {
	const read = () => cache.getScopedVars(scope);
	const write = (next: Record<string, unknown>) => {
		void cache.setScopedVars(scope, next);
	};

	const get = (name: string): unknown => {
		const key = String(name ?? '');
		if (!key) return undefined;
		const vars = read();
		if (hasOwn(vars, key)) return vars[key];
		return getByPath(vars, key);
	};

	const set = (name: string, value: unknown): unknown => {
		const key = String(name ?? '');
		if (!key) return value;
		const vars = read();
		if (hasOwn(vars, key) || (!key.includes('.') && !key.includes('['))) {
			vars[key] = deepClone(value);
		} else {
			setByPath(vars, key, deepClone(value));
		}
		write(vars);
		return value;
	};

	const del = (name: string): boolean => {
		const key = String(name ?? '');
		if (!key) return false;
		const vars = read();
		let removed = false;
		if (hasOwn(vars, key)) {
			delete vars[key];
			removed = true;
		} else if (key.includes('.') || key.includes('[')) {
			removed = deleteByPath(vars, key);
		}
		if (removed) {
			write(vars);
		}
		return removed;
	};

	const add = (name: string, value: unknown): unknown => {
		const current = get(name);
		let next: unknown;
		if (current === undefined) {
			next = value;
		} else if (Array.isArray(current)) {
			next = [...deepClone(current), deepClone(value)];
		} else {
			const curNum = toFiniteNumber(current);
			const valNum = toFiniteNumber(value);
			if (curNum !== null && valNum !== null) {
				next = curNum + valNum;
			} else {
				next = String(current) + String(value ?? '');
			}
		}
		return set(name, next);
	};

	const inc = (name: string): unknown => add(name, 1);
	const dec = (name: string): unknown => add(name, -1);

	const has = (name: string): boolean => {
		const key = String(name ?? '');
		if (!key) return false;
		return hasPathKey(read(), key);
	};

	return { get, set, del, add, inc, dec, has };
}

export type MacroHandler =
	| string
	| ((...args: string[]) => string | number | boolean | null | undefined);

export interface RegisteredMacroEntry {
	name: string;
	handler: MacroHandler;
	description?: string;
}

export interface MacroRegistry {
	readonly entries: Map<string, RegisteredMacroEntry>;
	readonly aliases: Map<string, string>;
	register: (name: string, handler: MacroHandler, description?: string) => void;
	registerAlias: (alias: string, targetName: string) => void;
	unregister: (name: string) => boolean;
	get: (name: string) => RegisteredMacroEntry | undefined;
	has: (name: string) => boolean;
	clear: () => void;
}

/**
 * Creates a lightweight frontend macro registry (C12).
 * Registered macros apply to frontend display / `substitudeMacros` only;
 * backend prompt assembly cannot invoke frontend JS functions.
 */
export function createMacroRegistry(cardNameGetter?: () => string): MacroRegistry {
	const entries = new Map<string, RegisteredMacroEntry>();
	const aliases = new Map<string, string>();

	const resolveKey = (rawName: string): string => {
		let key = rawName.trim().toLowerCase();
		const visited = new Set<string>();
		while (aliases.has(key) && !visited.has(key)) {
			visited.add(key);
			key = aliases.get(key)!;
		}
		return key;
	};

	const register = (name: string, handler: MacroHandler, description?: string): void => {
		const trimmed = String(name ?? '').trim();
		if (!trimmed) return;
		entries.set(trimmed.toLowerCase(), { name: trimmed, handler, description });
		if (typeof handler === 'function') {
			compatReport.recordUnimplemented(
				cardNameGetter?.() ?? 'card',
				`SillyTavern.macros.register(${trimmed}) [frontend-only]`
			);
		}
	};

	const registerAlias = (alias: string, targetName: string): void => {
		const a = String(alias ?? '').trim().toLowerCase();
		const target = String(targetName ?? '').trim().toLowerCase();
		if (!a || !target || a === target) return;
		aliases.set(a, target);
	};

	const unregister = (name: string): boolean => {
		const key = String(name ?? '').trim().toLowerCase();
		if (!key) return false;
		const deletedEntry = entries.delete(key);
		const deletedAlias = aliases.delete(key);
		for (const [aliasKey, target] of aliases.entries()) {
			if (target === key) {
				aliases.delete(aliasKey);
			}
		}
		return deletedEntry || deletedAlias;
	};

	const get = (name: string): RegisteredMacroEntry | undefined => {
		const key = resolveKey(String(name ?? ''));
		return entries.get(key);
	};

	const has = (name: string): boolean => {
		return get(name) !== undefined;
	};

	const clear = (): void => {
		entries.clear();
		aliases.clear();
	};

	return { entries, aliases, register, registerAlias, unregister, get, has, clear };
}

const defaultMacroRegistry = createMacroRegistry();

/**
 * Evaluates registered frontend macros in `text`. Unknown macros are left intact
 * so built-in macro substitution can handle them afterwards.
 */
export function evaluateRegisteredMacros(
	text: string,
	registry: MacroRegistry = defaultMacroRegistry
): string {
	if (!text || registry.entries.size === 0) return text;
	return text.replace(/\{\{([^{}]+)\}\}/g, (match, inner: string) => {
		const parts = inner.split('::');
		const rawName = parts[0].trim();
		if (!rawName) return match;
		const entry = registry.get(rawName);
		if (!entry) return match;
		const args = parts.slice(1);
		if (typeof entry.handler === 'string') {
			return entry.handler;
		}
		try {
			const res = entry.handler(...args);
			return res === undefined || res === null ? '' : String(res);
		} catch (err) {
			console.warn('[AgenTavernCompat] registered macro error:', entry.name, err);
			return match;
		}
	});
}

export interface STContextEventSource {
	on: (ev: string, fn: EventListenerFn) => unknown;
	once: (ev: string, fn: EventListenerFn) => unknown;
	off: (ev: string, fn: EventListenerFn) => unknown;
	removeListener: (ev: string, fn: EventListenerFn) => unknown;
	emit: (ev: string, ...args: unknown[]) => unknown;
	emitAndWait: (ev: string, ...args: unknown[]) => unknown;
}

export interface IframeSTContextDeps {
	cache: CompatSyncCache;
	eventSource: STContextEventSource;
	substituteParams: (text: string) => string;
	executeSlashCommandsWithOptions?: (text: string) => Promise<SlashCommandResult>;
	chatId?: number | string;
	macros?: MacroRegistry;
	stopGeneration?: () => boolean;
	getChatMetadata?: () => Record<string, unknown>;
	getExtensionSettings?: () => Record<string, unknown>;
	getChatCompletionSettings?: () => STChatCompletionSettings;
}

/**
 * Shared projection used by both iframe `SillyTavern.getContext()` and `TopSillyTavern`.
 */
export function buildIframeSTContext(deps: IframeSTContextDeps) {
	const { cache } = deps;
	const registry = deps.macros ?? defaultMacroRegistry;
	const runSlash =
		deps.executeSlashCommandsWithOptions ?? (() => Promise.resolve(emptySlashCommandResult()));
	const chatId = deps.chatId !== undefined ? String(deps.chatId) : String(cache.chatId || '');

	return {
		chat: cache.floors.map((f) => ({
			name: f.name,
			is_user: f.role === 'user',
			is_system: f.role === 'system',
			is_hidden: Boolean(f.is_hidden),
			mes: f.message,
			swipe_id: f.swipe_id ?? 0,
			swipes: f.swipes ?? [f.message],
			swipe_info: f.swipes_info ? deepClone(f.swipes_info) : undefined,
			extra: f.extra ? deepClone(f.extra) : {},
			variables: f.swipes_data?.length ? deepClone(f.swipes_data) : [deepClone(f.data)]
		})),
		name1: cache.chatDetail?.display?.user_name ?? cache.chatDetail?.persona_name ?? 'User',
		name2: cache.chatDetail?.display?.char_name ?? cache.chatDetail?.character_name ?? '',
		// Not cloned: the card can be large and scripts call getContext() often (SillyTavern
		// hands out its live object too).
		characters: cache.stCharacter ? [cache.stCharacter] : [],
		characterId: cache.stCharacter ? '0' : undefined,
		chatId,
		getCurrentChatId: () => (chatId ? chatId : undefined),
		chatMetadata: deps.getChatMetadata ? deps.getChatMetadata() : {},
		extensionSettings: deps.getExtensionSettings ? deps.getExtensionSettings() : {},
		chatCompletionSettings: deps.getChatCompletionSettings
			? deps.getChatCompletionSettings()
			: emptySettings(),
		...(deps.stopGeneration ? { stopGeneration: deps.stopGeneration } : {}),
		variables: {
			local: createScopeVariables(cache, 'chat'),
			global: createScopeVariables(cache, 'global')
		},
		macros: {
			registry,
			register: (name: string, handler: MacroHandler, description?: string) =>
				registry.register(name, handler, description),
			registerAlias: (alias: string, targetName: string) =>
				registry.registerAlias(alias, targetName),
			unregister: (name: string) => registry.unregister(name)
		},
		eventSource: deps.eventSource,
		eventTypes: st_event_types,
		event_types: st_event_types,
		substituteParams: (text: string) => deps.substituteParams(String(text ?? '')),
		executeSlashCommandsWithOptions: (text: string) => runSlash(String(text ?? '')),
		executeSlashCommands: (text: string) => runSlash(String(text ?? ''))
	};
}

function emptySettings(): STChatCompletionSettings {
	return { preset_settings_openai: '', prompts: [], prompt_order: [] };
}

function readJson(key: string): Record<string, unknown> | null {
	try {
		const raw = localStorage.getItem(key);
		const parsed = raw ? JSON.parse(raw) : null;
		return parsed && typeof parsed === 'object' ? parsed : null;
	} catch {
		return null;
	}
}

/** Rough token estimate (CJK = 1 token per rune, other text = 1 per 4 runes), like the backend. */
export function estimateTokens(text: string): number {
	let cjk = 0;
	let other = 0;
	for (const ch of text) {
		if (/[\u3000-\u9fff\uac00-\ud7af\uf900-\ufaff\uff00-\uffef]/u.test(ch)) cjk++;
		else other++;
	}
	return cjk + Math.ceil(other / 4);
}

export class TopSillyTavern {
	private settings: STChatCompletionSettings = emptySettings();
	/** identifier -> enabled as last saved, to find what a script toggled. */
	private savedEnabled = new Map<string, boolean>();
	private presetId: number | null = null;
	private extensionSettings: Record<string, unknown> = {};
	private extSettingsLoaded = false;
	private extSettingsPromise: Promise<void> | null = null;
	private extSettingsDirty = false;
	private chatMetadata: Record<string, unknown> = {};
	private chatMetadataDirty = false;
	private chatId = 0;
	private settingsTimer: ReturnType<typeof setTimeout> | null = null;
	private metadataTimer: ReturnType<typeof setTimeout> | null = null;

	private bus: CompatEventBus;
	private cache: CompatSyncCache;
	private host: TopSillyTavernHost;
	private macroRegistry: MacroRegistry;

	constructor(bus: CompatEventBus, cache: CompatSyncCache, host: TopSillyTavernHost) {
		this.bus = bus;
		this.cache = cache;
		this.host = host;
		this.macroRegistry = defaultMacroRegistry;
	}

	private async executeSlash(text: string): Promise<SlashCommandResult> {
		const result = emptySlashCommandResult();
		try {
			result.pipe = await this.host.runSlash(String(text ?? ''));
		} catch (err) {
			result.isError = true;
			result.errorMessage = err instanceof Error ? err.message : String(err);
		}
		return result;
	}

	install() {
		const w = window as unknown as { SillyTavern?: unknown };
		w.SillyTavern = {
			getContext: () => this.context(),
			saveSettingsDebounced: () => this.saveSettingsDebounced()
		};
	}

	/** Loads SillyTavern extensionSettings from backend (with one-time localStorage migration). */
	async loadExtensionSettings(force = false): Promise<void> {
		if (this.extSettingsLoaded && !force) return;
		if (this.extSettingsPromise && !force) return this.extSettingsPromise;
		const run = (async () => {
			try {
				const remote = await api.getVariables('extension', 0, BACKEND_EXT_SETTINGS_KEY);
				if (isNonEmptyObject(remote)) {
					replaceInPlace(this.extensionSettings, remote);
					try {
						localStorage.removeItem(EXT_SETTINGS_KEY);
					} catch {
						// ignore storage errors
					}
					this.extSettingsLoaded = true;
					return;
				}
				const legacy = readJson(EXT_SETTINGS_KEY);
				if (isNonEmptyObject(legacy)) {
					replaceInPlace(this.extensionSettings, legacy);
					await api.putVariables('extension', 0, deepClone(legacy), BACKEND_EXT_SETTINGS_KEY);
					try {
						localStorage.removeItem(EXT_SETTINGS_KEY);
					} catch {
						// ignore storage errors
					}
					this.extSettingsLoaded = true;
					return;
				}
				replaceInPlace(this.extensionSettings, {});
				this.extSettingsLoaded = true;
			} catch {
				const legacy = readJson(EXT_SETTINGS_KEY);
				if (isNonEmptyObject(legacy) && !isNonEmptyObject(this.extensionSettings)) {
					replaceInPlace(this.extensionSettings, legacy);
				}
			}
		})();
		this.extSettingsPromise = run;
		void run.finally(() => {
			if (this.extSettingsPromise === run) {
				this.extSettingsPromise = null;
			}
		});
		return run;
	}

	/** Switches the active chat: loads its metadata from backend (with one-time localStorage migration). */
	async setChat(chatId: number) {
		if (chatId === this.chatId && this.extSettingsLoaded) return;
		await this.flushMetadata();
		this.chatId = chatId;
		replaceInPlace(this.chatMetadata, {});
		await this.loadExtensionSettings();
		if (!chatId) return;
		try {
			const remote = await api.getVariables('chat', chatId, BACKEND_CHAT_METADATA_KEY);
			if (this.chatId !== chatId) return;
			if (isNonEmptyObject(remote)) {
				replaceInPlace(this.chatMetadata, remote);
				try {
					localStorage.removeItem(CHAT_METADATA_PREFIX + chatId);
				} catch {
					// ignore storage errors
				}
				return;
			}
			const legacy = readJson(CHAT_METADATA_PREFIX + chatId);
			if (isNonEmptyObject(legacy)) {
				replaceInPlace(this.chatMetadata, legacy);
				await api.putVariables('chat', chatId, deepClone(legacy), BACKEND_CHAT_METADATA_KEY);
				try {
					localStorage.removeItem(CHAT_METADATA_PREFIX + chatId);
				} catch {
					// ignore storage errors
				}
			}
		} catch {
			if (this.chatId !== chatId) return;
			const legacy = readJson(CHAT_METADATA_PREFIX + chatId);
			if (isNonEmptyObject(legacy)) {
				replaceInPlace(this.chatMetadata, legacy);
			}
		}
	}

	/** Loads the chat's preset (null = none, e.g. after leaving the chat page) and tells scripts. */
	async setPreset(presetId: number | null) {
		this.flushSettings();
		this.presetId = presetId;
		let next = emptySettings();
		if (presetId) {
			try {
				next = await api.getPresetSTSettings(presetId);
			} catch {
				next = emptySettings();
			}
		}
		this.settings = next;
		this.savedEnabled = new Map(this.orderItems().map((it) => [it.identifier, it.enabled]));
		await this.bus.emit(st_event_types.OAI_PRESET_CHANGED_AFTER);
		await this.bus.emit(st_event_types.SETTINGS_UPDATED);
	}

	getLoadedPresetName(): string {
		return this.settings.preset_settings_openai ?? '';
	}

	private orderItems() {
		return this.settings.prompt_order.flatMap((o) => o.order);
	}

	private saveSettingsDebounced() {
		this.extSettingsDirty = true;
		if (this.settingsTimer) clearTimeout(this.settingsTimer);
		this.settingsTimer = setTimeout(() => this.flushSettings(), 400);
	}

	private flushExtensionSettings() {
		if (!this.extSettingsDirty) return;
		this.extSettingsDirty = false;
		const snapshot = deepClone(this.extensionSettings);
		void api.putVariables('extension', 0, snapshot, BACKEND_EXT_SETTINGS_KEY).catch((err) => {
			this.extSettingsDirty = true;
			compatReport.recordWriteFailure(
				'putVariables(extension:__st_extension_settings__)',
				err instanceof ApiError ? err.message : String(err)
			);
		});
	}

	/** Saves extensionSettings and prompt toggles made by scripts. */
	private flushSettings() {
		if (this.settingsTimer) {
			clearTimeout(this.settingsTimer);
			this.settingsTimer = null;
		}
		this.flushExtensionSettings();
		if (!this.presetId) return;
		const entryIds = new Map(this.settings.prompts.map((p) => [p.identifier, p.at_entry_id]));
		let changed = false;
		for (const item of this.orderItems()) {
			if (this.savedEnabled.get(item.identifier) === item.enabled) continue;
			const entryId = entryIds.get(item.identifier);
			if (!entryId) continue;
			this.savedEnabled.set(item.identifier, item.enabled);
			changed = true;
			void api.patchPresetEntry(entryId, { enabled: item.enabled }).catch(() => {
				this.savedEnabled.delete(item.identifier);
			});
		}
		if (changed) void this.bus.emit(st_event_types.SETTINGS_UPDATED);
	}

	private saveMetadataDebounced() {
		this.chatMetadataDirty = true;
		if (this.metadataTimer) clearTimeout(this.metadataTimer);
		this.metadataTimer = setTimeout(() => this.flushMetadata(), 400);
	}

	private async flushMetadata(force = false): Promise<void> {
		if (this.metadataTimer) {
			clearTimeout(this.metadataTimer);
			this.metadataTimer = null;
		}
		if (!this.chatId || (!this.chatMetadataDirty && !force)) return;
		this.chatMetadataDirty = false;
		const targetChatId = this.chatId;
		const snapshot = deepClone(this.chatMetadata);
		try {
			await api.putVariables('chat', targetChatId, snapshot, BACKEND_CHAT_METADATA_KEY);
		} catch (err) {
			if (this.chatId === targetChatId) this.chatMetadataDirty = true;
			compatReport.recordWriteFailure(
				`putVariables(chat:${targetChatId}:__st_chat_metadata__)`,
				err instanceof ApiError ? err.message : String(err)
			);
		}
	}

	getSharedState() {
		return {
			chatMetadata: this.chatMetadata,
			extensionSettings: this.extensionSettings,
			chatCompletionSettings: this.settings
		};
	}

	private context() {
		const bus = this.bus;
		const on = (ev: string, fn: EventListenerFn) => bus.on(OWNER, ev, fn);
		const off = (ev: string, fn: EventListenerFn) => bus.remove(OWNER, ev, fn);
		const presetName = this.settings.preset_settings_openai;
		const shared = buildIframeSTContext({
			cache: this.cache,
			chatId: String(this.chatId || ''),
			macros: this.macroRegistry,
			substituteParams: (text) => this.host.substituteParams(text),
			executeSlashCommandsWithOptions: (text) => this.executeSlash(text),
			eventSource: {
				on,
				once: (ev: string, fn: EventListenerFn) => bus.once(OWNER, ev, fn),
				off,
				removeListener: off,
				emit: (ev: string, ...args: unknown[]) => bus.emit(ev, ...args),
				emitAndWait: (ev: string, ...args: unknown[]) => bus.emitSync(ev, ...args)
			}
		});
		return {
			...shared,
			getCurrentChatId: () => (this.chatId ? String(this.chatId) : undefined),
			mainApi: 'openai',
			chatCompletionSettings: this.settings,
			chatMetadata: this.chatMetadata,
			saveMetadata: async () => this.flushMetadata(true),
			saveMetadataDebounced: () => this.saveMetadataDebounced(),
			extensionSettings: this.extensionSettings,
			saveSettingsDebounced: () => this.saveSettingsDebounced(),
			getPresetManager: () => ({
				getSelectedPresetName: () => presetName
			}),
			ChatCompletionService: {
				processRequest: async (body: { messages?: RawPrompt[] }) => ({
					content: await this.host.generateRaw(Array.isArray(body?.messages) ? body.messages : [])
				})
			},
			getTokenCountAsync: async (text: string) => estimateTokens(String(text ?? '')),
			getTokenizerModel: () => 'estimate',
			getRequestHeaders: () => ({ 'Content-Type': 'application/json' }),
			// SillyTavern's main generation entry. `quiet`/`continue`/`impersonate` have no
			// counterpart in our turn model, so they reject instead of doing something else.
			generate: async (type = 'normal') => {
				if (!GENERATE_TYPES.has(type)) {
					throw new Error(t('chat.generateUnsupported', { type: String(type) }));
				}
				await this.host.generate(type as GenerateTurnType);
			},
			stopGeneration: () => this.host.stopGeneration?.()
		};
	}
}
