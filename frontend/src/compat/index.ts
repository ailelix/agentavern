import { api, ApiError } from '../lib/api.ts';
import { compatReport } from '../lib/compatReport.ts';
import { applyDisplayMacros } from '../lib/display/regex.ts';
import type { CompatGlobal, CompatInjectPrompt } from '../lib/display/compatLoader.ts';
import {
	CompatSyncCache,
	deepClone,
	deleteByPath,
	getByPath,
	mergeDeep,
	setByPath
} from './cache.ts';
import { CompatEventBus, iframe_events, tavern_events, type EventListenerFn } from './events.ts';
import { createMvuGlobal, MVU_EVENTS, type MvuData } from './mvu.ts';
import { KNOWN_TAVERN_HELPER_APIS } from './knownApis.ts';
import { wrapWithCompatProxy } from './proxy.ts';
import { executeSlashCommand, type SlashExecContext } from './slash.ts';
import { TopSillyTavern } from './stContext.ts';
import {
	diffLoreEntryPatch,
	fromSTWorldbookEntry,
	resolveCharWorldbookNames,
	toSTWorldbookEntry,
	type CharWorldbookNames,
	type STWorldbookEntry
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
		}
	>();
	private initPromise: Promise<void> | null = null;
	private loadedChatId = 0;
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
	}

	async initChat(chatId: number, hooks?: CompatHostHooks): Promise<void> {
		if (hooks) {
			this.hooks = hooks;
		}
		if (this.loadedChatId === chatId && this.initPromise) {
			return this.initPromise;
		}
		if (this.loadedChatId !== chatId) {
			this.injectedPrompts.clear();
		}
		this.loadedChatId = chatId;
		void this.topST.setChat(chatId);
		this.initPromise = this.cache.load(chatId).catch((err) => {
			compatReport.recordWriteFailure('initChat', err instanceof Error ? err.message : String(err));
		});
		return this.initPromise;
	}

	/** Sets the preset that top-level scripts see as SillyTavern's chat-completion preset. */
	async setActivePreset(presetId: number | null): Promise<void> {
		await this.topST.setPreset(presetId);
	}

	async refreshCache(chatId?: number): Promise<void> {
		const id = chatId ?? this.cache.chatId;
		if (!id) return;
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

	injectPrompts = (prompts: ScriptPromptInjection[], options?: InjectPromptsOptions): void => {
		if (!Array.isArray(prompts)) return;
		const once = Boolean(options?.once);
		for (const item of prompts) {
			if (!item || typeof item !== 'object') continue;
			const id = item.id !== undefined && item.id !== null ? String(item.id) : '';
			if (!id) continue;
			const role = item.role ?? 'system';
			if (role !== 'system' && role !== 'user' && role !== 'assistant') continue;
			const content = typeof item.content === 'string' ? item.content : String(item.content ?? '');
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
				once: once || Boolean(item.once)
			});
		}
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
		for (const [id, entry] of this.injectedPrompts.entries()) {
			if (entry.once) {
				this.injectedPrompts.delete(id);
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

	private mvuDataAtFloor(floor: number): MvuData {
		const stat = this.cache.getMessageStateData(floor);
		return {
			initialized_lorebooks: {},
			stat_data: stat,
			display_data: deepClone(stat),
			delta_data: {}
		};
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

	private async findLorebookByName(name: string) {
		const books = await api.listLorebooks();
		const book = books.find((b) => b.name === name);
		if (!book) {
			throw new Error(`Worldbook "${name}" not found`);
		}
		return book;
	}

	getWorldbook = async (name: string): Promise<STWorldbookEntry[]> => {
		const book = await this.findLorebookByName(name);
		const entries = await api.listLoreEntries(book.id);
		return entries.map(toSTWorldbookEntry);
	};

	replaceWorldbook = async (
		name: string,
		entries: Array<Partial<STWorldbookEntry>>
	): Promise<STWorldbookEntry[]> => {
		const book = await this.findLorebookByName(name);
		const existing = await api.listLoreEntries(book.id);
		const existingById = new Map(existing.map((e) => [e.id, e]));
		const seenIds = new Set<number>();
		const result: STWorldbookEntry[] = [];

		for (const stEntry of Array.isArray(entries) ? entries : []) {
			if (!stEntry || typeof stEntry !== 'object') continue;
			const uid =
				typeof stEntry.uid === 'number' && Number.isFinite(stEntry.uid) ? stEntry.uid : null;
			if (uid !== null && existingById.has(uid)) {
				seenIds.add(uid);
				const orig = existingById.get(uid)!;
				const mapped = fromSTWorldbookEntry(stEntry, orig);
				const patch = diffLoreEntryPatch(orig, mapped);
				if (patch) {
					const updated = await api.patchLoreEntry(orig.id, patch);
					result.push(toSTWorldbookEntry(updated));
				} else {
					result.push(toSTWorldbookEntry(orig));
				}
			} else {
				const mapped = fromSTWorldbookEntry(stEntry);
				const created = await api.createLoreEntry(book.id, mapped);
				result.push(toSTWorldbookEntry(created));
			}
		}

		for (const orig of existing) {
			if (!seenIds.has(orig.id)) {
				await api.deleteLoreEntry(orig.id);
			}
		}

		return result;
	};

	updateWorldbookWith = async (
		name: string,
		updater: (
			entries: STWorldbookEntry[]
		) => Array<Partial<STWorldbookEntry>> | Promise<Array<Partial<STWorldbookEntry>>>,
		_options?: { render?: boolean }
	): Promise<STWorldbookEntry[]> => {
		const current = await this.getWorldbook(name);
		const next = await updater(current);
		return this.replaceWorldbook(name, next);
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
					});
				}
				return res;
			} catch (err) {
				compatReport.recordError({
					source: this.getCardName(),
					message: err instanceof Error ? err.message : String(err),
					stack: err instanceof Error ? err.stack : undefined
				});
				return undefined;
			}
		}) as T;
	};

	private resolveVarTarget(
		option: VariableOption | undefined,
		boundFloor: number | undefined,
		scriptKey: string
	):
		| { kind: 'scope'; scope: 'global' | 'character' | 'chat' }
		| { kind: 'message'; floor: number | 'latest' }
		| { kind: 'script'; key: string } {
		const t = option?.type ?? 'chat';
		if (t === 'global' || t === 'character' || t === 'chat') {
			return { kind: 'scope', scope: t };
		}
		if (t === 'message') {
			const msgId =
				option?.message_id !== undefined
					? option.message_id
					: boundFloor !== undefined
						? boundFloor
						: 'latest';
			return { kind: 'message', floor: msgId };
		}
		if (t === 'script') {
			const sKey = option?.script_id || scriptKey || 'default';
			return { kind: 'script', key: `__script__.${sKey}` };
		}
		return { kind: 'scope', scope: 'chat' };
	}

	private readVars(
		option: VariableOption | undefined,
		boundFloor: number | undefined,
		scriptKey: string
	): Record<string, unknown> {
		const target = this.resolveVarTarget(option, boundFloor, scriptKey);
		if (target.kind === 'scope') {
			return this.cache.getScopeVars(target.scope);
		}
		if (target.kind === 'message') {
			return { stat_data: this.cache.getMessageStateData(target.floor) };
		}
		const chatVars = this.cache.getScopeVars('chat');
		const bag = chatVars[target.key];
		return bag && typeof bag === 'object' ? deepClone(bag as Record<string, unknown>) : {};
	}

	private writeVars(
		vars: Record<string, unknown>,
		option: VariableOption | undefined,
		boundFloor: number | undefined,
		scriptKey: string
	): void {
		const target = this.resolveVarTarget(option, boundFloor, scriptKey);
		if (target.kind === 'scope') {
			this.cache.setScopeVars(target.scope, vars);
			return;
		}
		if (target.kind === 'message') {
			const stat =
				vars && typeof vars === 'object' && 'stat_data' in vars
					? ((vars.stat_data as Record<string, unknown>) ?? {})
					: vars;
			this.cache.setMessageStateData(target.floor, stat);
			return;
		}
		const chatVars = this.cache.getScopeVars('chat');
		chatVars[target.key] = deepClone(vars);
		this.cache.setScopeVars('chat', chatVars);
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

		for (const upd of updates) {
			const idx = this.cache.resolveFloorIndex(upd.message_id);
			if (idx === -1) continue;
			const floor = this.cache.floors[idx];

			if (upd.message !== undefined && upd.message !== floor.message) {
				floor.message = upd.message;
				try {
					await api.patchMessage(floor.dbId, upd.message);
				} catch (err) {
					compatReport.recordWriteFailure(
						`patchMessage(#${floor.message_id})`,
						err instanceof ApiError ? err.message : String(err)
					);
				}
			}
			if (upd.data?.stat_data !== undefined) {
				this.cache.setMessageStateData(
					floor.message_id,
					upd.data.stat_data as Record<string, unknown>
				);
			}
			if (
				typeof upd.swipe_id === 'number' &&
				floor.siblingIds[upd.swipe_id] !== undefined &&
				upd.swipe_id !== floor.swipe_id
			) {
				try {
					await api.selectMessage(floor.siblingIds[upd.swipe_id]);
				} catch (err) {
					compatReport.recordWriteFailure(
						`selectMessage(#${floor.message_id})`,
						err instanceof ApiError ? err.message : String(err)
					);
				}
			}
			affected.push(floor.message_id);
		}

		if (refresh !== 'none') {
			await this.hooks.onRefreshChat?.();
			for (const id of affected) {
				await this.bus.emit(tavern_events.MESSAGE_UPDATED, id);
			}
			if (refresh === 'all') {
				await this.bus.emit(tavern_events.CHAT_CHANGED, String(this.cache.chatId));
			}
		}
	}

	private async createChatMessages(
		items: Array<{ role: 'system' | 'assistant' | 'user'; message: string }>,
		option: CreateChatMessagesOption = {}
	): Promise<void> {
		const chatId = this.cache.chatId;
		if (!chatId) return;
		const refresh = option.refresh ?? 'affected';
		const createdIds: number[] = [];

		for (const item of items) {
			try {
				const msg = await api.appendChatMessage(chatId, item.role, item.message ?? '');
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
				await this.bus.emit(tavern_events.MESSAGE_SENT, id);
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
		for (const item of dbIds) {
			if (item.floor === 0) continue;
			try {
				await api.deleteMessage(item.dbId);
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
		for (const item of dbIds) {
			await this.bus.emit(tavern_events.MESSAGE_DELETED, item.floor);
		}
	}

	private async runGenerate(config: GenerateOptions): Promise<string> {
		const chatId = this.cache.chatId;
		if (!chatId) throw new Error('no active chat');
		const genId = `gen-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`;
		await this.bus.emit(iframe_events.GENERATION_STARTED, genId);
		try {
			const res = await api.generateCompatText(chatId, {
				mode: 'generate',
				user_input: config.user_input ?? ''
			});
			await this.bus.emit(iframe_events.GENERATION_ENDED, res.text, genId);
			return res.text;
		} catch (err) {
			await this.bus.emit(iframe_events.GENERATION_ENDED, '', genId);
			throw err;
		}
	}

	private async runGenerateRaw(config: GenerateOptions): Promise<string> {
		const chatId = this.cache.chatId;
		if (!chatId) throw new Error('no active chat');
		const genId = `genraw-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`;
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
			const res = await api.generateCompatText(chatId, {
				mode: 'raw',
				user_input: prompts.length === 0 ? (config.user_input ?? '') : '',
				prompts
			});
			await this.bus.emit(iframe_events.GENERATION_ENDED, res.text, genId);
			return res.text;
		} catch (err) {
			await this.bus.emit(iframe_events.GENERATION_ENDED, '', genId);
			throw err;
		}
	}

	private async runCallGenerate(opts: CallGenerateOptions) {
		const chatId = this.cache.chatId;
		if (!chatId) throw new Error('no active chat');
		const sessionId = `xb-${Date.now()}`;
		const prompts = [...(opts.orderedPrompts ?? []), ...(opts.injections ?? [])];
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

		const getVariables = (option?: VariableOption) => this.readVars(option, boundFloor, scriptKey);

		// TavernHelper's getAllVariables: global < character < chat < message
		// (this iframe's floor, or the latest floor for scripts), later wins.
		const getAllVariables = (): Record<string, unknown> => {
			let merged: Record<string, unknown> = {};
			for (const scope of ['global', 'character', 'chat'] as const) {
				merged = deepMergeVars(merged, this.cache.getScopeVars(scope));
			}
			const floor = boundFloor !== undefined ? boundFloor : 'latest';
			return deepMergeVars(merged, { stat_data: this.cache.getMessageStateData(floor) });
		};

		const replaceVariables = (vars: Record<string, unknown>, option?: VariableOption) =>
			this.writeVars(vars, option, boundFloor, scriptKey);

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
		const eventEmitAndWait = (ev: string, ...args: unknown[]) => this.bus.emit(ev, ...args);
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

		const Mvu = createMvuGlobal(this.cache, this.bus, () => boundFloor);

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
					variables: [deepClone(f.data)]
				})),
				name1:
					this.cache.chatDetail?.display?.user_name ??
					this.cache.chatDetail?.persona_name ??
					'User',
				name2:
					this.cache.chatDetail?.display?.char_name ?? this.cache.chatDetail?.character_name ?? '',
				characterId: this.cache.characterId,
				chatId: String(this.cache.chatId),
				eventSource: {
					on: eventOn,
					once: eventOnce,
					emit: eventEmit,
					removeListener: eventRemoveListener
				},
				event_types: tavern_events,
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
			getCurrentMessageId,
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
			callGenerate,
			CallGenerate: callGenerate,
			triggerSlash,
			STscript,
			stscript: STscript,
			getCharData: this.getCharData,
			getCharAvatarPath: this.getCharAvatarPath,
			getCharWorldbookNames: this.getCharWorldbookNames,
			getWorldbook: this.getWorldbook,
			replaceWorldbook: this.replaceWorldbook,
			updateWorldbookWith: this.updateWorldbookWith,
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
			getScriptId: () => ownerId,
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
	const w = window as unknown as { AgenTavernCompat?: CompatHostRuntime };
	if (!singleton) {
		singleton = new CompatHostRuntime();
		singleton.topST.install();
	}
	w.AgenTavernCompat = singleton;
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
