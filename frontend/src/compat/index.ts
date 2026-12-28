import { api, ApiError } from '../lib/api.ts';
import { compatReport } from '../lib/compatReport.ts';
import { prepareDisplayText } from '../lib/display/pipeline.ts';
import { applyDisplayMacros, applyTavernRegexFormat } from '../lib/display/regex.ts';
import type { CompatGlobal, CompatInjectPrompt } from '../lib/display/compatLoader.ts';
import type { RegexScript } from '../lib/types.ts';
import { createAudioManager } from './audio.ts';
import { createBuiltinBindings, createShowdownCompat } from './builtin.ts';
import {
	CompatSyncCache,
	deepClone,
	deleteByPath,
	getByPath,
	mergeDeep,
	setByPath
} from './cache.ts';
import { createEjsTemplateGlobal } from './ejsTemplate.ts';
import {
	createEraGlobal,
	registerEraEventListeners,
	unregisterEraEventListeners,
	type EraDeps,
	type EraFloorSnapshot
} from './era.ts';
import { CompatEventBus, iframe_events, tavern_events, type EventListenerFn } from './events.ts';
import { CompatGenerateRunner } from './generate.ts';
import {
	createMvuGlobal,
	maybeAutoParseMvuMessage,
	MVU_EVENTS,
	normalizeMvuData,
	registerMvuExportedEventListeners,
	type ExtraAnalysisLock,
	type ExtraGenerateOptions,
	type MvuData
} from './mvu.ts';
import { KNOWN_TAVERN_HELPER_APIS } from './knownApis.ts';
import { wrapWithCompatProxy } from './proxy.ts';
import {
	buildXbGenRequestOptions,
	executeSlashCommand,
	type EjsEvalSlashOptions,
	type SlashExecContext,
	type SlashWorldbookOps,
	type XbGenSlashOptions
} from './slash.ts';
import {
	buildIframeSTContext,
	emptySlashCommandResult,
	evaluateRegisteredMacros,
	TopSillyTavern
} from './stContext.ts';
import { createThCrudApis } from './thCrud.ts';
import {
	createThMiscApis,
	sortRegexScripts,
	toTavernRegex,
	type TavernRegex,
	type TavernRegexOption
} from './thMisc.ts';
import { createThSystemBindings } from './thSystem.ts';
import {
	DEFAULT_LOREBOOK_SETTINGS,
	fromLegacyLorebookEntry,
	fromWorldbookEntry,
	chatWorldbookId,
	diffLoreEntryPatch,
	nextChatLorebookIds,
	resolveCharWorldbookNames,
	toFlatWorldInfoEntry,
	toLegacyLorebookEntry,
	toWorldbookEntry,
	type CharWorldbookNames,
	type LegacyLorebookEntry,
	type LorebookSettings,
	type WorldbookEntry,
	type WorldbookEntryInput
} from './worldbook.ts';
import { XiaobaixStreamingManager } from './xbStreaming.ts';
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
	ThResourceDeps,
	VariableOption
} from './types.ts';

export { createAudioManager } from './audio.ts';
export { createThSystemBindings } from './thSystem.ts';
export { createThCrudApis } from './thCrud.ts';
export { createThMiscApis } from './thMisc.ts';

export interface CompatRuntimeHooks extends CompatHostHooks {
	onRefreshOneMessage?: (messageId: number) => Promise<void>;
}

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

class CompatHostRuntime implements CompatGlobal {
	readonly cache = new CompatSyncCache();
	readonly bus = new CompatEventBus();
	private hooks: CompatRuntimeHooks = {};
	private scriptButtonsMap = new Map<string, ScriptButton[]>();
	private iframeWindows = new Map<string, Window>();
	private messageElements = new Map<number, HTMLElement>();
	private macroLikeEntries: Array<{
		regex: RegExp;
		replace: string | ((...args: string[]) => string);
	}> = [];
	private injectedPrompts = new Map<
		string,
		{
			id: string;
			role: 'system' | 'user' | 'assistant';
			content: string;
			position: string;
			depth: number;
			order?: number;
			filter?: string | ((...args: unknown[]) => boolean);
			once: boolean;
			inFlight?: boolean;
		}
	>();
	private initPromise: Promise<void> | null = null;
	private loadedChatId = 0;
	private appLifecycleEmitted = false;
	lastStubApis: string[] = [];
	private readonly duringExtraAnalysis: ExtraAnalysisLock = { active: false };
	private scriptInfoMap = new Map<string, string>();
	private readonly showdownCompat = createShowdownCompat();

	private registerMacroLikeEntry = (
		regex: RegExp,
		replace: string | ((...args: string[]) => string)
	): void => {
		if (!(regex instanceof RegExp)) return;
		const idx = this.macroLikeEntries.findIndex(
			(e) => e.regex.source === regex.source && e.regex.flags === regex.flags
		);
		const entry = { regex, replace };
		if (idx !== -1) {
			this.macroLikeEntries[idx] = entry;
		} else {
			this.macroLikeEntries.push(entry);
		}
	};

	private unregisterMacroLikeEntry = (regex: RegExp): void => {
		if (!(regex instanceof RegExp)) return;
		this.macroLikeEntries = this.macroLikeEntries.filter(
			(e) => !(e.regex.source === regex.source && e.regex.flags === regex.flags)
		);
	};

	private readonly thDeps: ThResourceDeps = {
		getCardName: () => this.getCardName(),
		getChatId: () => this.cache.chatId,
		getCharacterId: () => this.cache.characterId,
		getActivePresetId: () => this.cache.activePresetId,
		getBootstrap: () => this.cache.bootstrap,
		refreshBootstrap: () => this.cache.refreshBootstrap(),
		getFloors: () => this.cache.floors,
		getRegexes: () => this.cache.regexes,
		setRegexesCache: (scope, list) => this.cache.setRegexesCache(scope, list),
		getWorldbookOps: () => ({
			createWorldbook: this.createWorldbook,
			deleteWorldbook: this.deleteWorldbook,
			getCharWorldbookNames: this.getCharWorldbookNames,
			rebindChatWorldbook: this.rebindChatWorldbook
		}),
		getScriptButtonsAll: () => this.getAllScriptButtons(),
		formatDisplayText: (raw, opts) => {
			const charName =
				this.cache.chatDetail?.display?.char_name ?? this.cache.chatDetail?.character_name ?? '';
			const userName =
				this.cache.chatDetail?.display?.user_name ?? this.cache.chatDetail?.persona_name ?? 'User';
			const cached = this.cache.regexes ?? { global: [], character: [], preset: [] };
			const regexes = sortRegexScripts([...cached.global, ...cached.preset, ...cached.character]);
			return prepareDisplayText(raw, {
				role: opts.role,
				depth: opts.depth,
				regexes,
				macros: { charName, userName }
			});
		},
		applyTavernRegex: (text, opts) => {
			const charName =
				this.cache.chatDetail?.display?.char_name ?? this.cache.chatDetail?.character_name ?? '';
			const userName =
				this.cache.chatDetail?.display?.user_name ?? this.cache.chatDetail?.persona_name ?? 'User';
			const cached = this.cache.regexes ?? { global: [], character: [], preset: [] };
			const regexes = sortRegexScripts([...cached.global, ...cached.preset, ...cached.character]);
			return applyTavernRegexFormat(text, regexes, opts, { charName, userName });
		},
		retrieveMessageElement: (messageId) => this.messageElements.get(messageId) ?? null,
		refreshMessageView: async (messageId) => {
			if (this.hooks.onRefreshOneMessage) {
				await this.hooks.onRefreshOneMessage(messageId);
			} else {
				await this.hooks.onRefreshChat?.();
			}
		},
		emitEvent: (event, ...args) => this.bus.emit(event, ...args),
		emitStickyEvent: (event, ...args) => this.bus.emitSticky(event, ...args),
		registerMacroLikeEntry: this.registerMacroLikeEntry,
		unregisterMacroLikeEntry: this.unregisterMacroLikeEntry,
		onChatListChanged: async () => {
			await this.hooks.onRefreshChat?.();
		}
	};

	readonly audioManager = createAudioManager();
	readonly thSystem = createThSystemBindings(this.thDeps);
	readonly thCrud = createThCrudApis(this.thDeps);
	readonly thMisc = createThMiscApis(this.thDeps);
	readonly generateRunner = new CompatGenerateRunner({
		getChatId: () => this.cache.chatId,
		emitEvent: (event, ...args) => this.bus.emit(event, ...args),
		getActiveInjects: () => this.consumeInjectedPrompts(),
		onStopMainGeneration: () => Boolean(this.hooks.onStopGeneration?.())
	});
	readonly xbStreaming = new XiaobaixStreamingManager({
		onBroadcast: (msg) => {
			for (const [id, win] of this.iframeWindows.entries()) {
				try {
					if (
						win &&
						!(win as { closed?: boolean }).closed &&
						typeof win.postMessage === 'function'
					) {
						win.postMessage(msg, '*');
					} else if ((win as { closed?: boolean })?.closed) {
						this.iframeWindows.delete(id);
					}
				} catch {
					// Ignore cross-origin or detached iframe errors.
				}
			}
		}
	});
	readonly ejsTemplate = createEjsTemplateGlobal({
		getChatId: () => this.cache.chatId,
		renderChatEjs: (chatId, req) => api.renderChatEjs(chatId, req),
		flushWrites: () => this.cache.flushWrites(),
		getVariables: (scope, messageId) => {
			if (scope === 'message') {
				return this.cache.getMessageVars(messageId ?? 'latest', {
					skipSystem: messageId === undefined
				});
			}
			return this.cache.getScopedVars(scope);
		},
		getInitialVariables: () => this.cache.getMessageVars(0),
		getCharName: () =>
			this.cache.chatDetail?.display?.char_name ?? this.cache.chatDetail?.character_name ?? '',
		getUserName: () =>
			this.cache.chatDetail?.display?.user_name ?? this.cache.chatDetail?.persona_name ?? 'User',
		getCardName: () => this.getCardName()
	});

	private getCurrentPresetName(): string | undefined {
		const id = this.cache.bootstrap.in_use_preset_id;
		if (id == null) return undefined;
		return this.cache.bootstrap.presets.find((p) => p.id === id)?.name;
	}

	private readonly runExtraGenerate = async (opts: ExtraGenerateOptions): Promise<string> => {
		const res = await this.generateRunner.runGenerate({
			user_input: opts.user_input,
			preset_name: opts.preset_name ?? this.getCurrentPresetName(),
			should_silence: opts.should_silence ?? true,
			...(opts.prompts ? { ordered_prompts: opts.prompts } : {})
		});
		return typeof res === 'string' ? res : res.text;
	};

	readonly topMvu = createMvuGlobal(this.cache, this.bus, () => undefined, {
		substituteMacros: (text) => this.substitudeMacros(text),
		runExtraGenerate: this.runExtraGenerate,
		duringExtraAnalysis: this.duringExtraAnalysis,
		getBackgroundProfile: () => this.getCurrentPresetName()
	});
	private readonly eraDeps: EraDeps = {
		getFloors: (): EraFloorSnapshot[] =>
			this.cache.floors.map((f) => ({
				floor: f.message_id,
				dbId: f.dbId,
				isUser: f.role === 'user',
				stat: deepClone(this.cache.getMessageStateData(f.message_id))
			})),
		getLatestAIFloor: (): EraFloorSnapshot | null => {
			for (let i = this.cache.floors.length - 1; i >= 0; i--) {
				const f = this.cache.floors[i];
				if (f.role === 'assistant') {
					return {
						floor: f.message_id,
						dbId: f.dbId,
						isUser: false,
						stat: deepClone(this.cache.getMessageStateData(f.message_id))
					};
				}
			}
			return null;
		},
		eraApply: (msgId, text) => api.eraApply(msgId, text),
		refreshCache: () => this.refreshCache(),
		bus: this.bus,
		recordUnimplemented: (apiName) => compatReport.recordUnimplemented(this.getCardName(), apiName)
	};
	readonly era = createEraGlobal(this.eraDeps);

	private syncEraRuntime() {
		const w = window as unknown as { Era?: unknown };
		if (this.cache.bootstrap.era) {
			registerEraEventListeners(this.bus, this.era, this.eraDeps);
			w.Era = this.era;
		} else {
			unregisterEraEventListeners(this.bus);
			if (w.Era === this.era) {
				delete w.Era;
			}
		}
	}

	isEraCard = (): boolean => Boolean(this.cache.bootstrap.era);

	getEraStatAt = (floor: number): Record<string, unknown> => {
		return this.cache.getMessageStateData(floor);
	};

	emitEraWriteDone = async (opts?: { resync?: boolean; apiWrite?: boolean }): Promise<void> => {
		if (!this.cache.bootstrap.era) return;
		await this.era.emitWriteDone(opts);
	};
	readonly topST = new TopSillyTavern(this.bus, this.cache, {
		generateRaw: async (prompts) => {
			const res = await this.generateRunner.runGenerateRaw({ ordered_prompts: prompts });
			return typeof res === 'string' ? res : res.text;
		},
		runSlash: (text) => executeSlashCommand(text, this.buildSlashContext(undefined)),
		substituteParams: (text) => this.substitudeMacros(text),
		generate: async (type) => {
			if (!this.hooks.onGenerate) throw new Error('generate is unavailable outside a chat');
			await this.hooks.onGenerate(type);
		},
		stopGeneration: () => this.stopAllGeneration()
	});

	[key: string]: unknown;

	setHooks(hooks: CompatRuntimeHooks) {
		this.hooks = hooks;
		this.cache.onVariablesChanged = hooks.onVariablesChanged;
		this.cache.onStateChanged = hooks.onStateChanged;
	}

	async initChat(chatId: number, hooks?: CompatRuntimeHooks): Promise<void> {
		if (hooks) {
			this.setHooks(hooks);
		}
		if (this.loadedChatId === chatId && this.initPromise) {
			return this.initPromise;
		}
		if (this.loadedChatId !== chatId) {
			this.injectedPrompts.clear();
			this.messageElements.clear();
			this.iframeWindows.clear();
		}
		this.loadedChatId = chatId;
		this.initPromise = Promise.all([this.topST.setChat(chatId), this.cache.load(chatId)])
			.then(async () => {
				this.syncEraRuntime();
				if (!this.appLifecycleEmitted) {
					this.appLifecycleEmitted = true;
					await this.bus.emitSticky(tavern_events.APP_INITIALIZED);
					await this.bus.emitSticky(tavern_events.APP_READY);
				}
				if (this.cache.bootstrap.era) {
					await this.era.emitWriteDone({ resync: true });
				}
			})
			.catch((err) => {
				compatReport.recordWriteFailure(
					'initChat',
					err instanceof Error ? err.message : String(err)
				);
			});
		return this.initPromise;
	}

	registerMessageElement = (floor: number, el: HTMLElement): void => {
		this.messageElements.set(floor, el);
	};

	unregisterMessageElement = (floor: number): void => {
		this.messageElements.delete(floor);
	};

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
			this.messageElements.clear();
			this.iframeWindows.clear();
		}
		await this.bus.emit(event, ...args);
	}

	async emitStickyHostEvent(event: string, ...args: unknown[]): Promise<void> {
		if (event === tavern_events.CHAT_CHANGED) {
			this.injectedPrompts.clear();
			this.messageElements.clear();
			this.iframeWindows.clear();
		}
		await this.bus.emitSticky(event, ...args);
	}

	async maybeAutoParseMvu(floor?: number): Promise<boolean> {
		const floors = this.cache.floors;
		if (floors.length === 0) return false;

		const targets: number[] = [];
		if (floor !== undefined) {
			const idx = this.cache.resolveFloorIndex(floor);
			if (idx !== -1) targets.push(idx);
		} else {
			for (let i = 0; i < floors.length; i++) {
				const extra = floors[i].extra as { mvu?: { status?: unknown } } | undefined;
				if (extra?.mvu?.status === 'pending') {
					targets.push(i);
				}
			}
		}

		let anyCommitted = false;
		for (const idx of targets) {
			const f = floors[idx];
			const parentFloor = idx > 0 ? floors[idx - 1] : undefined;
			const parentMvuData = parentFloor ? this.mvuDataAtFloor(parentFloor.message_id) : null;
			const committed = await maybeAutoParseMvuMessage({
				bus: this.bus,
				cache: this.cache,
				floor: f.message_id,
				messageDbId: f.dbId,
				messageContent: f.message,
				extra: f.extra,
				parentMvuData,
				substituteMacros: this.substitudeMacros
			});
			if (committed) {
				anyCommitted = true;
			}
		}

		if (anyCommitted) {
			await this.refreshCache();
			await this.hooks.onRefreshChat?.();
		}
		return anyCommitted;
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
					...(typeof item.order === 'number' && Number.isFinite(item.order)
						? { order: item.order }
						: {}),
					...(typeof item.filter === 'function' || typeof item.filter === 'string'
						? { filter: item.filter }
						: {}),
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
			if (typeof entry.filter === 'function') {
				let allowed = false;
				try {
					allowed = Boolean(entry.filter());
				} catch {
					allowed = false;
				}
				if (!allowed) continue;
			}
			if (
				(entry.role === 'system' || entry.role === 'user' || entry.role === 'assistant') &&
				entry.content.trim() !== ''
			) {
				out.push({
					role: entry.role,
					content: entry.content,
					position: entry.position,
					depth: entry.depth,
					...(entry.order !== undefined ? { order: entry.order } : {})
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

	cleanupScriptDom = (scriptId: string): void => {
		if (!scriptId || typeof document === 'undefined') return;
		try {
			const nodes = document.querySelectorAll('[script_id]');
			const affectedStreaming = new Set<Element>();
			for (let i = 0; i < nodes.length; i++) {
				const el = nodes[i];
				if (el.getAttribute('script_id') !== scriptId) continue;
				const streamingParent = el.closest?.('.mes_streaming');
				if (streamingParent) affectedStreaming.add(streamingParent);
				el.remove();
			}
			for (const container of affectedStreaming) {
				if (container.childElementCount === 0) {
					const mes = container.closest?.('.mes');
					container.remove();
					if (mes) {
						const mesText = mes.querySelector('.mes_text');
						mesText?.classList.remove('hidden!');
						const thStreaming = mes.querySelector('.TH-streaming');
						thStreaming?.classList.remove('hidden!');
					}
				}
			}
		} catch {
			// Best-effort cleanup in non-DOM test environments.
		}
	};

	unregisterIframe = (iframeId: string): void => {
		if (!iframeId) return;
		this.bus.clearOwner(iframeId);
		this.iframeWindows.delete(iframeId);
		this.scriptInfoMap.delete(iframeId);
		this.cleanupScriptDom(iframeId);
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
		let out = evaluateRegisteredMacros(text);
		for (const entry of this.macroLikeEntries) {
			const re = new RegExp(entry.regex.source, entry.regex.flags);
			out =
				typeof entry.replace === 'function'
					? out.replace(re, entry.replace as (...args: string[]) => string)
					: out.replace(re, entry.replace);
		}
		const charName =
			this.cache.chatDetail?.display?.char_name ?? this.cache.chatDetail?.character_name ?? '';
		const userName =
			this.cache.chatDetail?.display?.user_name ?? this.cache.chatDetail?.persona_name ?? 'User';
		out = applyDisplayMacros(out, { charName, userName });
		out = out.replace(/\{\{lastMessageId\}\}/gi, String(this.getLastMessageId()));
		out = out.replace(/\{\{(newline|space)(?:::(\d{1,3}))?\}\}/gi, (_m, kind: string, n?: string) =>
			(kind.toLowerCase() === 'newline' ? '\n' : ' ').repeat(n === undefined ? 1 : Number(n))
		);
		out = out.replace(/\{\{noop\}\}/gi, '');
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
		if (!option || typeof option !== 'object' || option.type === 'all') {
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

	stopGenerationById = (generationId: string): boolean =>
		this.generateRunner.stopGenerationById(generationId);

	stopAllGeneration = (): boolean => this.generateRunner.stopAllGeneration();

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

	private characterLorebookId(): number | null {
		return this.cache.characterDetail?.lorebook_id ?? null;
	}

	getChatWorldbookName = (_chatName?: 'current'): string | null => {
		const id = chatWorldbookId(this.cache.chatLorebooks, this.characterLorebookId());
		if (id === null) return null;
		return (
			this.cache.lorebooks.find((b) => b.id === id)?.name ??
			this.cache.chatLorebooks.find((b) => b.id === id)?.name ??
			null
		);
	};

	/** TavernHelper's `('current', name)`; a single argument is the name. */
	rebindChatWorldbook = async (...args: [string | null] | [string, string | null]): Promise<void> => {
		if (args.length > 1 && args[0] !== 'current') {
			throw new Error('rebindChatWorldbook: only the current chat is supported');
		}
		const name = args.length > 1 ? args[1] : args[0];
		const chatId = this.cache.chatId;
		if (!chatId) throw new Error('no active chat');
		const nextId = name ? (await this.findLorebookByName(name)).id : null;
		const current = await api.getChatLorebooks(chatId);
		const bound = await api.setChatLorebooks(
			chatId,
			nextChatLorebookIds(current, this.characterLorebookId(), nextId)
		);
		this.cache.chatLorebooks = bound;
		this.hooks.onLorebooksChange?.(bound);
	};

	/** Tells the page and other scripts that a book's entries changed. */
	private async notifyWorldbookChanged(book: { id: number; name: string }): Promise<void> {
		if (this.cache.chatLorebooks.some((b) => b.id === book.id)) {
			this.hooks.onLorebooksChange?.(this.cache.chatLorebooks);
		}
		const rows = await api.listLoreEntries(book.id);
		await this.bus.emit(tavern_events.WORLDINFO_UPDATED, book.name, {
			entries: Object.fromEntries(rows.map((row) => [row.id, toFlatWorldInfoEntry(row)]))
		});
	}

	private slashWorldbookOps(): SlashWorldbookOps {
		return {
			charBooks: () => this.getCharWorldbookNames(),
			chatBook: async (create, name) =>
				create
					? this.getOrCreateChatWorldbook('current', name)
					: (this.getChatWorldbookName() ?? ''),
			entries: async (file) => {
				const book = await this.findLorebookByName(file);
				return (await api.listLoreEntries(book.id)).map(toFlatWorldInfoEntry);
			},
			createEntry: async (file, fields) => {
				const res = await this.createWorldbookEntries(file, [fields as WorldbookEntryInput]);
				return res.new_entries[0].uid;
			},
			patchEntry: async (file, uid, fields) => {
				const book = await this.findLorebookByName(file);
				const row = (await api.listLoreEntries(book.id)).find((e) => e.id === uid);
				if (!row) return;
				const patch = diffLoreEntryPatch(
					row,
					fromWorldbookEntry(fields as WorldbookEntryInput, row)
				);
				if (!patch) return;
				await api.patchLoreEntry(uid, patch);
				await this.notifyWorldbookChanged(book);
			}
		};
	}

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
		let changed = false;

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
					changed = true;
					result.push(toWorldbookEntry(updated));
				} else {
					result.push(toWorldbookEntry(orig));
				}
			} else {
				const mapped = fromWorldbookEntry(wbEntry);
				const created = await api.createLoreEntry(book.id, mapped);
				changed = true;
				result.push(toWorldbookEntry(created));
			}
		}

		for (const orig of existing) {
			if (!seenIds.has(orig.id)) {
				await api.deleteLoreEntry(orig.id);
				changed = true;
			}
		}

		if (changed) await this.notifyWorldbookChanged(book);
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
		if (newEntries.length > 0) await this.notifyWorldbookChanged(book);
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
		if (deleted.length > 0) await this.notifyWorldbookChanged(book);
		return {
			worldbook: remaining,
			deleted_entries: deleted
		};
	};

	getGlobalWorldbookNames = (): string[] => [];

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

	createLorebookEntry = async (
		lorebook: string,
		fields: Partial<LegacyLorebookEntry>
	): Promise<number> => (await this.createLorebookEntries(lorebook, [fields])).new_uids[0];

	deleteLorebookEntry = async (lorebook: string, uid: number): Promise<boolean> =>
		(await this.deleteLorebookEntries(lorebook, [uid])).delete_occurred;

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

		let startIdx: number;
		let endIdx: number;

		if (typeof range === 'number') {
			if (!Number.isFinite(range) || !Number.isInteger(range)) {
				throw new Error(`Invalid message range: ${String(range)}`);
			}
			const idx = range < 0 ? floors.length + range : range;
			startIdx = idx;
			endIdx = idx;
		} else if (typeof range === 'string') {
			const normalized = range
				.replace(/\{\{lastMessageId\}\}/gi, String(Math.max(0, floors.length - 1)))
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
			} else {
				throw new Error(`Invalid message range: "${range}"`);
			}
		} else {
			throw new Error(`Invalid message range: ${String(range)}`);
		}

		if (floors.length === 0 || startIdx > endIdx || endIdx < 0 || startIdx >= floors.length) {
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
						swipes_data: f.swipes_data,
						swipes_info: f.swipes_info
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

			const metaPatch: {
				content?: string;
				is_hidden?: boolean;
				extra?: Record<string, unknown>;
				source: 'script';
			} = { source: 'script' };
			let hasMetaPatch = false;

			if (upd.message !== undefined && upd.message !== floor.message) {
				floor.message = upd.message;
				const swipeIdx = floor.swipe_id ?? 0;
				if (Array.isArray(floor.swipes) && swipeIdx >= 0 && swipeIdx < floor.swipes.length) {
					floor.swipes[swipeIdx] = upd.message;
				}
				metaPatch.content = upd.message;
				hasMetaPatch = true;
			}
			if (upd.is_hidden !== undefined) {
				const nextHidden = Boolean(upd.is_hidden);
				if (nextHidden !== Boolean(floor.is_hidden)) {
					metaPatch.is_hidden = nextHidden;
					hasMetaPatch = true;
					this.cache.setMessageMetaLocal(floor.message_id, { is_hidden: nextHidden });
				}
			}
			if (upd.extra !== undefined) {
				const nextExtra = isPlainObject(upd.extra) ? deepClone(upd.extra) : {};
				metaPatch.extra = nextExtra;
				hasMetaPatch = true;
				this.cache.setMessageMetaLocal(floor.message_id, { extra: nextExtra });
			}
			if (hasMetaPatch) {
				try {
					await api.patchMessageMeta(floor.dbId, metaPatch);
				} catch (err) {
					compatReport.recordWriteFailure(
						`patchMessageMeta(#${floor.message_id})`,
						err instanceof ApiError ? err.message : String(err)
					);
				}
			}
			if (upd.data && isPlainObject(upd.data)) {
				this.cache.setMessageVars(floor.message_id, upd.data);
			}
			if (Array.isArray(upd.swipes_data)) {
				const activeIdx = floor.swipe_id ?? 0;
				floor.swipes_data = upd.swipes_data.map((entry) =>
					isPlainObject(entry) ? deepClone(entry) : {}
				);
				for (let i = 0; i < upd.swipes_data.length; i++) {
					const entry = upd.swipes_data[i];
					if (!isPlainObject(entry)) continue;
					if (i === activeIdx) {
						if (!upd.data) {
							this.cache.setMessageVars(floor.message_id, entry);
						}
						continue;
					}
					const siblingId = floor.siblingIds[i];
					if (siblingId === undefined) continue;
					const compatVars: Record<string, unknown> = {};
					for (const [k, v] of Object.entries(entry)) {
						if (k !== 'stat_data') compatVars[k] = deepClone(v);
					}
					try {
						await api.putMessageCompatVars(siblingId, compatVars);
						if (isPlainObject(entry.stat_data)) {
							await api.putMessageRawState(siblingId, deepClone(entry.stat_data));
						}
					} catch (err) {
						compatReport.recordWriteFailure(
							`setSwipesData(#${floor.message_id}[${i}])`,
							err instanceof ApiError ? err.message : String(err)
						);
					}
				}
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
			is_hidden?: boolean;
			extra?: Record<string, unknown>;
			data?: Record<string, unknown>;
		}>,
		option: CreateChatMessagesOption = {}
	): Promise<void> {
		const chatId = this.cache.chatId;
		if (!chatId) return;
		const refresh = option.refresh ?? 'affected';
		const createdIds: number[] = [];

		for (let i = 0; i < items.length; i++) {
			const item = items[i];
			try {
				let compatVars: Record<string, unknown> | undefined;
				let statData: Record<string, unknown> | undefined;
				if (item.data && isPlainObject(item.data)) {
					const filtered: Record<string, unknown> = {};
					for (const [k, v] of Object.entries(item.data)) {
						if (k === 'stat_data') {
							if (isPlainObject(v)) statData = deepClone(v);
						} else {
							filtered[k] = v;
						}
					}
					if (Object.keys(filtered).length > 0) compatVars = filtered;
				}
				const msgOptions: {
					is_hidden?: boolean;
					extra?: Record<string, unknown>;
					insert_at?: number;
					insert_before?: number;
					leaf_id?: number;
				} = {};
				if (item.is_hidden !== undefined) {
					msgOptions.is_hidden = Boolean(item.is_hidden);
				}
				if (item.extra !== undefined && isPlainObject(item.extra)) {
					msgOptions.extra = deepClone(item.extra);
				}
				if (typeof option.insert_at === 'number' && Number.isInteger(option.insert_at)) {
					msgOptions.insert_at = option.insert_at + i;
					if (this.cache.currentLeafId !== null) {
						msgOptions.leaf_id = this.cache.currentLeafId;
					}
				} else if (
					typeof option.insert_before === 'number' &&
					Number.isInteger(option.insert_before)
				) {
					msgOptions.insert_before = option.insert_before + i;
					if (this.cache.currentLeafId !== null) {
						msgOptions.leaf_id = this.cache.currentLeafId;
					}
				}
				const hasMsgOptions = Object.keys(msgOptions).length > 0;
				const msg = await api.appendChatMessage(
					chatId,
					item.role,
					item.message ?? '',
					compatVars,
					hasMsgOptions ? msgOptions : undefined
				);
				if (statData) {
					await api.putMessageRawState(msg.id, statData);
				}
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
			const idx = this.cache.resolveFloorIndex(id);
			const f = idx !== -1 ? this.cache.floors[idx] : undefined;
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
		const chatId = this.cache.chatId;
		if (!chatId) return;
		const refresh = option.refresh ?? 'affected';
		const floorSet = new Set<number>();
		for (const rawId of ids) {
			const idx = this.cache.resolveFloorIndex(rawId);
			if (idx === -1) continue;
			const floor = this.cache.floors[idx].message_id;
			if (floor === 0) continue;
			floorSet.add(floor);
		}
		const targetFloors = [...floorSet];
		if (targetFloors.length === 0) return;

		let deletedFloors: number[] = [];
		try {
			const res = await api.spliceDeleteMessages(chatId, {
				leaf_id: this.cache.currentLeafId ?? 0,
				floors: targetFloors
			});
			deletedFloors = Array.isArray(res?.deleted_floors) ? res.deleted_floors : [];
		} catch (err) {
			compatReport.recordWriteFailure(
				`spliceDeleteMessages(${targetFloors.join(',')})`,
				err instanceof ApiError ? err.message : String(err)
			);
		}
		await this.refreshCache(chatId);
		if (refresh !== 'none') {
			await this.hooks.onRefreshChat?.();
		}
		for (const floor of deletedFloors) {
			await this.bus.emit(tavern_events.MESSAGE_DELETED, floor);
		}
	}

	private buildSlashContext(boundFloor: number | undefined): SlashExecContext {
		return {
			getVar: (scope, name) => this.cache.variables[scope][name],
			setVar: (scope, name, value) => {
				const cur = this.cache.getScopeVars(scope);
				cur[name] = value;
				this.cache.setScopeVars(scope, cur);
			},
			getChatVarPath: (path) => getByPath(this.cache.variables.chat, path),
			setChatVarPath: (path, val) => {
				const cur = this.cache.getScopeVars('chat');
				setByPath(cur, path, val);
				this.cache.setScopeVars('chat', cur);
			},
			deleteChatVarPath: (path) => {
				const cur = this.cache.getScopeVars('chat');
				if (deleteByPath(cur, path)) {
					this.cache.setScopeVars('chat', cur);
				}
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
			startXbGen: (opts: XbGenSlashOptions) =>
				this.xbStreaming.start(
					{
						id: opts.id,
						prompt: opts.prompt,
						originalPrompt: opts.prompt,
						nonstream: opts.nonstream
					},
					() => {
						const genCfg = buildXbGenRequestOptions(opts);
						return this.generateRunner.startStream(opts.mode, genCfg);
					}
				),
			evalEjs: (code: string, opts: EjsEvalSlashOptions) => {
				const tpl = opts.block && !code.includes('<%') ? `<% ${code} %>` : code;
				return this.ejsTemplate.evalTemplate(tpl, opts.ctx, { save: true });
			},
			refreshEjs: () => this.ejsTemplate.refreshWorldInfo(),
			getLastFloor: () =>
				this.cache.floors.length > 0
					? this.cache.floors[this.cache.floors.length - 1].message_id
					: undefined,
			setMessageHidden: async (floor, hidden) => {
				await this.setChatMessages([{ message_id: floor, is_hidden: hidden }], { refresh: 'all' });
			},
			setInput: (text) => this.hooks.onSetInput?.(text),
			worldbook: this.slashWorldbookOps(),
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
				const res = await this.generateRunner.runGenerate({ user_input: prompt });
				return typeof res === 'string' ? res : res.text;
			},
			genraw: async (prompt) => {
				const res = await this.generateRunner.runGenerateRaw({
					user_input: prompt,
					ordered_prompts: ['user_input']
				});
				return typeof res === 'string' ? res : res.text;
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
		if (req.iframeWindow && ownerId) {
			this.iframeWindows.set(ownerId, req.iframeWindow);
		}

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

		const generate = (cfg: GenerateOptions = {}) => this.generateRunner.runGenerate(cfg);
		const generateRaw = (cfg: GenerateOptions = {}) => this.generateRunner.runGenerateRaw(cfg);
		const callGenerate = (opts: CallGenerateOptions = {}) =>
			this.generateRunner.runCallGenerate(opts);

		const Mvu = createMvuGlobal(this.cache, this.bus, () => boundFloor, {
			getScriptKey: () => stableScriptKey,
			substituteMacros: this.substitudeMacros,
			runExtraGenerate: this.runExtraGenerate,
			duringExtraAnalysis: this.duringExtraAnalysis,
			getBackgroundProfile: () => this.getCurrentPresetName()
		});

		const waitGlobalInitialized = async (name: string): Promise<unknown> => {
			if (name === 'Mvu') return Mvu;
			if (name === 'Era' && this.cache.bootstrap.era) return this.era;
			if (name === 'EjsTemplate') return this.ejsTemplate;
			if (name === 'xiaobaixStreamingGeneration') return this.xbStreaming;
			const win = req.iframeWindow as unknown as Record<string, unknown> | undefined;
			if (win && name in win) return win[name];
			const gt = globalThis as Record<string, unknown>;
			if (name in gt) return gt[name];
			return baseBindings[name];
		};

		const getSTContext = () => {
			const shared = this.topST.getSharedState();
			return buildIframeSTContext({
				cache: this.cache,
				chatId: String(this.cache.chatId || ''),
				substituteParams: this.substitudeMacros,
				stopGeneration: this.stopAllGeneration,
				getChatMetadata: () => shared.chatMetadata,
				getExtensionSettings: () => shared.extensionSettings,
				getChatCompletionSettings: () => shared.chatCompletionSettings,
				executeSlashCommandsWithOptions: async (text) => {
					const result = emptySlashCommandResult();
					try {
						result.pipe = await triggerSlash(text);
					} catch (err) {
						result.isError = true;
						result.errorMessage = err instanceof Error ? err.message : String(err);
					}
					return result;
				},
				eventSource: {
					on: eventOn,
					once: eventOnce,
					off: eventRemoveListener,
					removeListener: eventRemoveListener,
					emit: eventEmit,
					emitAndWait: eventEmitAndWait
				}
			});
		};

		const SillyTavern = new Proxy(
			{ getContext: getSTContext } as Record<string, unknown>,
			{
				get(target, prop, receiver) {
					if (prop === 'getContext') return target.getContext;
					if (typeof prop === 'symbol') return Reflect.get(target, prop, receiver);
					const ctx = getSTContext() as Record<string, unknown>;
					if (prop in ctx) return ctx[prop];
					return Reflect.get(target, prop, receiver);
				},
				has(target, prop) {
					if (prop === 'getContext') return true;
					if (typeof prop === 'symbol') return prop in target;
					return prop in (getSTContext() as Record<string, unknown>);
				},
				ownKeys() {
					return Array.from(
						new Set(['getContext', ...Object.keys(getSTContext() as Record<string, unknown>)])
					);
				},
				getOwnPropertyDescriptor(target, prop) {
					if (prop === 'getContext') {
						return { configurable: true, enumerable: true, value: target.getContext, writable: true };
					}
					if (typeof prop === 'symbol') return undefined;
					const ctx = getSTContext() as Record<string, unknown>;
					if (prop in ctx) {
						return { configurable: true, enumerable: true, value: ctx[prop], writable: true };
					}
					return undefined;
				}
			}
		);

		const reloadIframe = (): void => {
			try {
				req.iframeWindow?.location?.reload();
			} catch {
				// Ignore reload errors in non-browser test harnesses.
			}
		};

		const replaceScriptInfo = (info: string): void => {
			this.scriptInfoMap.set(scriptKey, String(info ?? ''));
		};

		const builtin = createBuiltinBindings({
			getCardName: () => this.getCardName(),
			duringGenerating: () => this.duringExtraAnalysis.active,
			saveSettings: () => this.cache.flushWrites(),
			reloadChatWithoutEvents: async () => {
				await this.refreshCache();
			},
			reloadAndRenderChatWithoutEvents: async () => {
				await this.refreshCache();
				await this.hooks.onRefreshChat?.();
			},
			getPromptCollection: () => {
				const settings = this.topST.getSharedState().chatCompletionSettings;
				return Array.isArray(settings?.prompts)
					? (settings.prompts as unknown as Array<Record<string, unknown>>)
					: [];
			}
		});

		const baseBindings: Record<string, unknown> = {
			...this.audioManager,
			...this.thSystem,
			...this.thCrud,
			...this.thMisc,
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
				msgs: Array<{
					role: 'system' | 'assistant' | 'user';
					message: string;
					is_hidden?: boolean;
					extra?: Record<string, unknown>;
					data?: Record<string, unknown>;
				}>,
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
			getCharLorebooks: this.getCharLorebooks,
			getCurrentCharPrimaryLorebook: this.getCurrentCharPrimaryLorebook,
			getChatLorebook: this.getChatLorebook,
			setChatLorebook: this.setChatLorebook,
			getOrCreateChatLorebook: this.getOrCreateChatLorebook,
			getLorebookEntries: this.getLorebookEntries,
			replaceLorebookEntries: this.replaceLorebookEntries,
			updateLorebookEntriesWith: this.updateLorebookEntriesWith,
			setLorebookEntries: this.setLorebookEntries,
			createLorebookEntries: this.createLorebookEntries,
			deleteLorebookEntries: this.deleteLorebookEntries,
			createLorebookEntry: this.createLorebookEntry,
			deleteLorebookEntry: this.deleteLorebookEntry,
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
			reloadIframe,
			replaceScriptInfo,
			builtin,
			showdown: this.showdownCompat,
			SillyTavern,
			Mvu,
			...(this.cache.bootstrap.era ? { Era: this.era } : {}),
			EjsTemplate: this.ejsTemplate,
			xiaobaixStreamingGeneration: this.xbStreaming,
			waitGlobalInitialized
		};

		const TavernHelper = wrapWithCompatProxy(baseBindings, () => this.getCardName());
		// Known-but-unimplemented APIs become reporting stubs so bare calls show
		// up in the compat panel instead of throwing a (often swallowed) ReferenceError.
		const stubs: Record<string, unknown> = {};
		const stubNames: string[] = [];
		for (const name of KNOWN_TAVERN_HELPER_APIS) {
			if (!(name in baseBindings)) {
				stubNames.push(name);
				stubs[name] = (..._args: unknown[]) => {
					compatReport.recordUnimplemented(this.getCardName(), name);
					return undefined;
				};
			}
		}
		this.lastStubApis = stubNames;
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
		EjsTemplate?: ReturnType<typeof createEjsTemplateGlobal>;
		xiaobaixStreamingGeneration?: XiaobaixStreamingManager;
	};
	if (!singleton) {
		singleton = new CompatHostRuntime();
		singleton.topST.install();
		registerMvuExportedEventListeners(singleton.bus, singleton.cache, {
			substituteMacros: singleton.substitudeMacros,
			mvu: singleton.topMvu
		});
	}
	w.AgenTavernCompat = singleton;
	if (!w.Mvu) {
		w.Mvu = singleton.topMvu;
	}
	if (!w.EjsTemplate) {
		w.EjsTemplate = singleton.ejsTemplate;
	}
	if (!w.xiaobaixStreamingGeneration) {
		w.xiaobaixStreamingGeneration = singleton.xbStreaming;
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
