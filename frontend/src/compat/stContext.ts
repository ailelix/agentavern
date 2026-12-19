import { api, ApiError } from '../lib/api.ts';
import { compatReport } from '../lib/compatReport.ts';
import type { STChatCompletionSettings } from '../lib/types.ts';
import type { CompatSyncCache } from './cache.ts';
import { deepClone } from './cache.ts';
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

/** SillyTavern event names beyond the ones card iframes use, keyed like `event_types`. */
export const st_event_types = {
	...tavern_events,
	SETTINGS_LOADED_AFTER: 'settings_loaded_after',
	SETTINGS_UPDATED: 'settings_updated',
	OAI_PRESET_CHANGED_AFTER: 'oai_preset_changed_after',
	CHAT_COMPLETION_SETTINGS_READY: 'chat_completion_settings_ready',
	IMPERSONATE_READY: 'impersonate_ready',
	WORLD_INFO_ACTIVATED: 'world_info_activated'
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
}

const GENERATE_TYPES = new Set<string>(['normal', 'regenerate', 'swipe']);

/** What SillyTavern's executeSlashCommandsWithOptions resolves to. */
interface SlashCommandResult {
	interrupt: boolean;
	pipe: string;
	isBreak: boolean;
	isAborted: boolean;
	isQuietlyAborted: boolean;
	abortReason: string;
	isError: boolean;
	errorMessage: string;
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

	constructor(bus: CompatEventBus, cache: CompatSyncCache, host: TopSillyTavernHost) {
		this.bus = bus;
		this.cache = cache;
		this.host = host;
	}

	private async executeSlash(text: string): Promise<SlashCommandResult> {
		const result: SlashCommandResult = {
			interrupt: false,
			pipe: '',
			isBreak: false,
			isAborted: false,
			isQuietlyAborted: false,
			abortReason: '',
			isError: false,
			errorMessage: ''
		};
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

	private context() {
		const bus = this.bus;
		const on = (ev: string, fn: EventListenerFn) => bus.on(OWNER, ev, fn);
		const off = (ev: string, fn: EventListenerFn) => bus.remove(OWNER, ev, fn);
		const cache = this.cache;
		const presetName = this.settings.preset_settings_openai;
		return {
			chat: cache.floors.map((f) => ({
				name: f.name,
				is_user: f.role === 'user',
				is_system: f.role === 'system',
				mes: f.message,
				swipe_id: f.swipe_id ?? 0,
				swipes: f.swipes ?? [f.message],
				variables: f.swipes_data?.length ? deepClone(f.swipes_data) : [deepClone(f.data)]
			})),
			name1: cache.chatDetail?.display?.user_name ?? cache.chatDetail?.persona_name ?? 'User',
			name2: cache.chatDetail?.display?.char_name ?? cache.chatDetail?.character_name ?? '',
			// Not cloned: the card can be large and scripts call getContext() often (SillyTavern
			// hands out its live object too).
			characters: cache.stCharacter ? [cache.stCharacter] : [],
			characterId: cache.stCharacter ? '0' : undefined,
			chatId: String(this.chatId || ''),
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
			substituteParams: (text: string) => this.host.substituteParams(String(text ?? '')),
			// SillyTavern's main generation entry. `quiet`/`continue`/`impersonate` have no
			// counterpart in our turn model, so they reject instead of doing something else.
			generate: async (type = 'normal') => {
				if (!GENERATE_TYPES.has(type)) {
					throw new Error(t('chat.generateUnsupported', { type: String(type) }));
				}
				await this.host.generate(type as GenerateTurnType);
			},
			executeSlashCommandsWithOptions: (text: string) => this.executeSlash(text),
			executeSlashCommands: (text: string) => this.executeSlash(text),
			eventSource: {
				on,
				once: (ev: string, fn: EventListenerFn) => bus.once(OWNER, ev, fn),
				off,
				removeListener: off,
				emit: (ev: string, ...args: unknown[]) => bus.emit(ev, ...args),
				emitAndWait: (ev: string, ...args: unknown[]) => bus.emitSync(ev, ...args)
			},
			eventTypes: st_event_types,
			event_types: st_event_types
		};
	}
}
