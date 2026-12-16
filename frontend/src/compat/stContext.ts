import { api } from '../lib/api.ts';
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

function writeJson(key: string, value: unknown) {
	try {
		localStorage.setItem(key, JSON.stringify(value));
	} catch {
		// storage full or unavailable: settings stay in memory for this session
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
	private extensionSettings: Record<string, unknown> = readJson(EXT_SETTINGS_KEY) ?? {};
	private chatMetadata: Record<string, unknown> = {};
	private chatId = 0;
	private settingsTimer: ReturnType<typeof setTimeout> | null = null;
	private metadataTimer: ReturnType<typeof setTimeout> | null = null;

	constructor(
		private bus: CompatEventBus,
		private cache: CompatSyncCache,
		private host: TopSillyTavernHost
	) {}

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

	/** Switches the active chat: loads its metadata and tells scripts. */
	async setChat(chatId: number) {
		if (chatId === this.chatId) return;
		this.flushMetadata();
		this.chatId = chatId;
		this.chatMetadata = chatId ? (readJson(CHAT_METADATA_PREFIX + chatId) ?? {}) : {};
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

	private orderItems() {
		return this.settings.prompt_order.flatMap((o) => o.order);
	}

	private saveSettingsDebounced() {
		writeJson(EXT_SETTINGS_KEY, this.extensionSettings);
		if (this.settingsTimer) clearTimeout(this.settingsTimer);
		this.settingsTimer = setTimeout(() => this.flushSettings(), 400);
	}

	/** Saves prompt toggles made by scripts to our preset entries. */
	private flushSettings() {
		if (this.settingsTimer) {
			clearTimeout(this.settingsTimer);
			this.settingsTimer = null;
		}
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
		if (this.metadataTimer) clearTimeout(this.metadataTimer);
		this.metadataTimer = setTimeout(() => this.flushMetadata(), 400);
	}

	private flushMetadata() {
		if (this.metadataTimer) {
			clearTimeout(this.metadataTimer);
			this.metadataTimer = null;
		}
		if (this.chatId) writeJson(CHAT_METADATA_PREFIX + this.chatId, this.chatMetadata);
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
				variables: [deepClone(f.data)]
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
			saveMetadata: async () => this.flushMetadata(),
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
				emit: (ev: string, ...args: unknown[]) => bus.emit(ev, ...args)
			},
			eventTypes: st_event_types,
			event_types: st_event_types
		};
	}
}
