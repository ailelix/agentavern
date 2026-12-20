import { api, ApiError } from '../lib/api.ts';
import { compatReport } from '../lib/compatReport.ts';
import type {
	BackendVariableScope,
	CharacterDetail,
	ChatDetail,
	ChatLorebook,
	ChatMessage,
	CompatBootstrapData,
	LorebookItem,
	RegexScript
} from '../lib/types.ts';
import type { CompatChatMessage } from './types.ts';

export interface CachedFloor extends CompatChatMessage {
	dbId: number;
	swipeTotal: number;
	siblingIds: number[];
	swipes_info?: Array<Record<string, unknown>>;
	created_at?: string;
	compatVars?: Record<string, unknown>;
	hasStatData?: boolean;
}

export function emptyBootstrap(): CompatBootstrapData {
	return {
		personas: [],
		current_persona_id: null,
		presets: [],
		in_use_preset_id: null,
		in_use_preset_raw: null,
		writing_presets_raw: {},
		profiles: [],
		background_profile: '',
		characters: [],
		script_trees: { character: [], preset: [] },
		era: false
	};
}

function normalizeBootstrap(raw: Partial<CompatBootstrapData> | null | undefined): CompatBootstrapData {
	const base = emptyBootstrap();
	if (!raw || typeof raw !== 'object') return base;
	return {
		personas: Array.isArray(raw.personas) ? raw.personas : base.personas,
		current_persona_id: raw.current_persona_id ?? base.current_persona_id,
		presets: Array.isArray(raw.presets) ? raw.presets : base.presets,
		in_use_preset_id: raw.in_use_preset_id ?? base.in_use_preset_id,
		in_use_preset_raw:
			raw.in_use_preset_raw && typeof raw.in_use_preset_raw === 'object'
				? raw.in_use_preset_raw
				: base.in_use_preset_raw,
		writing_presets_raw:
			raw.writing_presets_raw && typeof raw.writing_presets_raw === 'object'
				? raw.writing_presets_raw
				: base.writing_presets_raw,
		profiles: Array.isArray(raw.profiles) ? raw.profiles : base.profiles,
		background_profile:
			typeof raw.background_profile === 'string'
				? raw.background_profile
				: base.background_profile,
		characters: Array.isArray(raw.characters) ? raw.characters : base.characters,
		script_trees:
			raw.script_trees && typeof raw.script_trees === 'object'
				? {
						character: Array.isArray(raw.script_trees.character) ? raw.script_trees.character : [],
						preset: Array.isArray(raw.script_trees.preset) ? raw.script_trees.preset : []
					}
				: base.script_trees,
		era: Boolean(raw.era)
	};
}

function normalizeExtra(val: unknown): Record<string, unknown> {
	return val && typeof val === 'object' && !Array.isArray(val)
		? deepClone(val as Record<string, unknown>)
		: {};
}

export function deepClone<T>(val: T): T {
	if (val === null || typeof val !== 'object') return val;
	try {
		return structuredClone(val);
	} catch {
		return JSON.parse(JSON.stringify(val)) as T;
	}
}

export function parsePathSegments(path: string): string[] {
	const segments: string[] = [];
	let cur = '';
	let i = 0;
	while (i < path.length) {
		const ch = path[i];
		if (ch === '.') {
			if (cur !== '') {
				segments.push(cur);
				cur = '';
			}
			i++;
		} else if (ch === '[') {
			if (cur !== '') {
				segments.push(cur);
				cur = '';
			}
			const close = path.indexOf(']', i + 1);
			if (close === -1) {
				cur += path.slice(i);
				break;
			}
			let inner = path.slice(i + 1, close).trim();
			if (
				(inner.startsWith('"') && inner.endsWith('"')) ||
				(inner.startsWith("'") && inner.endsWith("'"))
			) {
				inner = inner.slice(1, -1);
			}
			segments.push(inner);
			i = close + 1;
		} else {
			cur += ch;
			i++;
		}
	}
	if (cur !== '') segments.push(cur);
	return segments;
}

export function getByPath(obj: unknown, path: string): unknown {
	if (!path) return obj;
	const segs = parsePathSegments(path);
	let cur: unknown = obj;
	for (const seg of segs) {
		if (cur === null || typeof cur !== 'object') return undefined;
		if (Array.isArray(cur)) {
			const idx = Number(seg);
			if (!Number.isInteger(idx) || idx < 0 || idx >= cur.length) return undefined;
			cur = cur[idx];
		} else {
			cur = (cur as Record<string, unknown>)[seg];
		}
	}
	return cur;
}

export function setByPath(obj: Record<string, unknown>, path: string, value: unknown): void {
	const segs = parsePathSegments(path);
	if (segs.length === 0) return;
	let cur: Record<string, unknown> | unknown[] = obj;
	for (let i = 0; i < segs.length - 1; i++) {
		const seg = segs[i];
		const nextSeg = segs[i + 1];
		const nextIsIndex = /^\d+$/.test(nextSeg);
		if (Array.isArray(cur)) {
			const idx = Number(seg);
			if (!cur[idx] || typeof cur[idx] !== 'object') {
				cur[idx] = nextIsIndex ? [] : {};
			}
			cur = cur[idx] as Record<string, unknown> | unknown[];
		} else {
			if (!cur[seg] || typeof cur[seg] !== 'object') {
				cur[seg] = nextIsIndex ? [] : {};
			}
			cur = cur[seg] as Record<string, unknown> | unknown[];
		}
	}
	const last = segs[segs.length - 1];
	if (Array.isArray(cur)) {
		cur[Number(last)] = value;
	} else {
		cur[last] = value;
	}
}

export function deleteByPath(obj: Record<string, unknown>, path: string): boolean {
	const segs = parsePathSegments(path);
	if (segs.length === 0) return false;
	let cur: unknown = obj;
	for (let i = 0; i < segs.length - 1; i++) {
		if (cur === null || typeof cur !== 'object') return false;
		const seg = segs[i];
		cur = Array.isArray(cur) ? cur[Number(seg)] : (cur as Record<string, unknown>)[seg];
	}
	if (cur === null || typeof cur !== 'object') return false;
	const last = segs[segs.length - 1];
	if (Array.isArray(cur)) {
		const idx = Number(last);
		if (!Number.isInteger(idx) || idx < 0 || idx >= cur.length) return false;
		cur.splice(idx, 1);
		return true;
	}
	const rec = cur as Record<string, unknown>;
	if (!(last in rec)) return false;
	delete rec[last];
	return true;
}

export function mergeDeep(
	target: Record<string, unknown>,
	source: Record<string, unknown>,
	insertOnly = false
): Record<string, unknown> {
	for (const [k, v] of Object.entries(source)) {
		if (
			v !== null &&
			typeof v === 'object' &&
			!Array.isArray(v) &&
			target[k] !== null &&
			typeof target[k] === 'object' &&
			!Array.isArray(target[k])
		) {
			mergeDeep(target[k] as Record<string, unknown>, v as Record<string, unknown>, insertOnly);
		} else if (!insertOnly || !(k in target)) {
			target[k] = deepClone(v);
		}
	}
	return target;
}

export function expandStateMacros<T>(value: T, userName: string, charName: string): T {
	if (!userName && !charName) return value;
	if (typeof value === 'string') {
		if (!value.includes('{{')) return value;
		let out: string = value;
		if (userName) out = out.replace(/\{\{user\}\}/gi, () => userName);
		if (charName) out = out.replace(/\{\{char\}\}/gi, () => charName);
		return out as unknown as T;
	}
	if (Array.isArray(value)) {
		return value.map((item) => expandStateMacros(item, userName, charName)) as unknown as T;
	}
	if (value && typeof value === 'object') {
		const out: Record<string, unknown> = {};
		for (const [k, v] of Object.entries(value as Record<string, unknown>)) {
			const nextKey = expandStateMacros(k, userName, charName);
			out[nextKey] = expandStateMacros(v, userName, charName);
		}
		return out as unknown as T;
	}
	return value;
}

export function combineMessageVars(
	compatVars: Record<string, unknown> | null | undefined,
	statData: Record<string, unknown> | null | undefined,
	hasStatData = false
): Record<string, unknown> {
	const out: Record<string, unknown> =
		compatVars && typeof compatVars === 'object' && !Array.isArray(compatVars)
			? deepClone(compatVars)
			: {};
	const statObj =
		statData && typeof statData === 'object' && !Array.isArray(statData) ? statData : null;
	if (statObj && (hasStatData || Object.keys(statObj).length > 0)) {
		out.stat_data = deepClone(statObj);
	}
	return out;
}

export function buildFloorSwipes(
	content: string,
	statData: Record<string, unknown>,
	swipeId: number,
	swipeTotal: number,
	compatVars: Record<string, unknown> = {}
): { swipes: string[]; swipes_data: Record<string, unknown>[] } {
	const len = Math.max(1, swipeTotal, swipeId + 1);
	const swipes = Array<string>(len).fill('');
	swipes[swipeId] = content;
	const swipes_data: Record<string, unknown>[] = Array.from({ length: len }, () => ({}));
	swipes_data[swipeId] = combineMessageVars(compatVars, statData, true);
	return { swipes, swipes_data };
}

function stableJson(val: unknown): string {
	try {
		return JSON.stringify(val);
	} catch {
		return '';
	}
}

export class CompatSyncCache {
	chatId = 0;
	characterId = 0;
	activePresetId: number | null = null;
	currentLeafId: number | null = null;
	chatDetail: ChatDetail | null = null;
	characterDetail: CharacterDetail | null = null;
	/** The card as SillyTavern stores it, for getContext().characters; null if unavailable. */
	stCharacter: Record<string, unknown> | null = null;
	bootstrap: CompatBootstrapData = emptyBootstrap();
	chatLorebooks: ChatLorebook[] = [];
	lorebooks: LorebookItem[] = [];
	/** Unfiltered regex scripts per scope (includes disabled and prompt-only rules). */
	regexes: {
		global: RegexScript[];
		character: RegexScript[];
		preset: RegexScript[];
	} = {
		global: [],
		character: [],
		preset: []
	};
	floors: CachedFloor[] = [];
	variables: {
		global: Record<string, unknown>;
		character: Record<string, unknown>;
		chat: Record<string, unknown>;
		preset: Record<string, unknown>;
		extensions: Record<string, Record<string, unknown>>;
		scripts: Record<string, Record<string, unknown>>;
	} = {
		global: {},
		character: {},
		chat: {},
		preset: {},
		extensions: {},
		scripts: {}
	};

	onVariablesChanged?: (scope: string, data: Record<string, unknown>, key?: string) => void;
	onStateChanged?: (floor: number, statData: Record<string, unknown>) => void;

	private writeQueues = new Map<string, Promise<void>>();
	private revisions = new Map<string, number>();

	private varBucketKey(scope: BackendVariableScope, owner: number, key = ''): string {
		return `${scope}:${owner}:${key}`;
	}

	private resolveScopeOwner(scope: BackendVariableScope): number {
		switch (scope) {
			case 'global':
			case 'extension':
				return 0;
			case 'character':
				return this.characterId;
			case 'chat':
			case 'script':
				return this.chatId;
			case 'preset':
				return this.activePresetId ?? 0;
		}
	}

	private enqueueWrite(bucketKey: string, label: string, task: () => Promise<void>): Promise<void> {
		const prev = this.writeQueues.get(bucketKey) ?? Promise.resolve();
		const next = prev
			.catch(() => {})
			.then(async () => {
				try {
					await task();
				} catch (err) {
					if (err instanceof ApiError && err.variableRevision !== undefined) {
						this.revisions.set(bucketKey, err.variableRevision);
					}
					const msg = err instanceof ApiError ? err.message : String(err);
					compatReport.recordWriteFailure(label, msg);
				}
			});
		this.writeQueues.set(bucketKey, next);
		void next.finally(() => {
			if (this.writeQueues.get(bucketKey) === next) {
				this.writeQueues.delete(bucketKey);
			}
		});
		return next;
	}

	async flushWrites(): Promise<void> {
		while (this.writeQueues.size > 0) {
			await Promise.allSettled([...this.writeQueues.values()]);
		}
	}

	async load(chatId: number): Promise<void> {
		const prevChatId = this.chatId;
		this.chatId = chatId;
		if (prevChatId !== chatId) {
			this.variables.scripts = {};
		}
		const chat = await api.getChat(chatId, { includeSwipes: true });
		this.chatDetail = chat;
		this.characterId = chat.character_id;

		const needsFallbackMsgVars = chat.messages.some(
			(m) => !Array.isArray(m.swipes) || m.swipes.length === 0
		);

		const [
			charDetail,
			stCharacter,
			globalRes,
			charRes,
			chatRes,
			presetRes,
			chatLorebooks,
			lorebooks,
			globalRegexes,
			charRegexes,
			presetRegexes,
			bootstrapData,
			fallbackRawStates,
			fallbackCompatVars
		] = await Promise.all([
			api.getCharacter(chat.character_id),
			api.getSTCharacter(chat.character_id).catch(() => null),
			api.getVariablesWithRevision('global', 0),
			api.getVariablesWithRevision('character', chat.character_id),
			api.getVariablesWithRevision('chat', chat.id),
			this.activePresetId
				? api.getVariablesWithRevision('preset', this.activePresetId).catch(() => ({
						data: {},
						revision: undefined
					}))
				: Promise.resolve(null),
			api.getChatLorebooks(chat.id),
			api.listLorebooks(),
			api.listRegex('global', 0).catch(() => []),
			api.listRegex('character', chat.character_id).catch(() => []),
			this.activePresetId
				? api.listRegex('preset', this.activePresetId).catch(() => [])
				: Promise.resolve([]),
			api.getCompatBootstrap(chatId).catch(() => emptyBootstrap()),
			needsFallbackMsgVars
				? Promise.all(
						chat.messages.map((m) =>
							Array.isArray(m.swipes) && m.swipes.length > 0
								? Promise.resolve(null)
								: api.getMessageRawState(m.id).catch(() => ({ data: {}, schema: null }))
						)
					)
				: Promise.resolve([]),
			needsFallbackMsgVars
				? Promise.all(
						chat.messages.map((m) =>
							Array.isArray(m.swipes) && m.swipes.length > 0
								? Promise.resolve(null)
								: api.getMessageCompatVars(m.id).catch(() => ({}))
						)
					)
				: Promise.resolve([])
		]);

		this.characterDetail = charDetail;
		this.stCharacter = stCharacter;
		this.bootstrap = normalizeBootstrap(bootstrapData);
		this.chatLorebooks = chatLorebooks;
		this.lorebooks = lorebooks;
		this.regexes = {
			global: Array.isArray(globalRegexes) ? globalRegexes : [],
			character: Array.isArray(charRegexes) ? charRegexes : [],
			preset: Array.isArray(presetRegexes) ? presetRegexes : []
		};

		if (globalRes.revision !== undefined) {
			this.revisions.set(this.varBucketKey('global', 0), globalRes.revision);
		}
		if (charRes.revision !== undefined) {
			this.revisions.set(this.varBucketKey('character', chat.character_id), charRes.revision);
		}
		if (chatRes.revision !== undefined) {
			this.revisions.set(this.varBucketKey('chat', chat.id), chatRes.revision);
		}
		if (presetRes && this.activePresetId && presetRes.revision !== undefined) {
			this.revisions.set(this.varBucketKey('preset', this.activePresetId), presetRes.revision);
		}

		this.variables = {
			global: globalRes.data ?? {},
			character: charRes.data ?? {},
			chat: chatRes.data ?? {},
			preset: presetRes ? (presetRes.data ?? {}) : (this.variables.preset ?? {}),
			extensions: this.variables.extensions ?? {},
			scripts: this.variables.scripts ?? {}
		};

		const macroUser = chat.display?.user_name || chat.persona_name || 'User';
		const macroChar = chat.display?.char_name || chat.character_name || '';

		this.floors = chat.messages.map((m: ChatMessage, idx: number) => {
			const name = m.role === 'user' ? chat.persona_name || 'User' : chat.character_name;
			const swipeId = Math.max(0, (m.swipe?.index ?? 1) - 1);
			const swipeTotal = m.swipe?.total ?? 1;
			const isHidden = Boolean(m.is_hidden);
			const extra = normalizeExtra(m.extra);

			if (Array.isArray(m.swipes) && m.swipes.length > 0) {
				const swipes = m.swipes.map((s) => s.content);
				const swipes_data = m.swipes.map((s) =>
					combineMessageVars(
						s.compat_vars,
						s.state_data && typeof s.state_data === 'object'
							? expandStateMacros(s.state_data, macroUser, macroChar)
							: s.state_data,
						s.state_data !== null && s.state_data !== undefined
					)
				);
				const swipes_info: Array<{ send_date?: string; extra?: Record<string, unknown> }> =
					m.swipes.map((s) => {
						const info: { send_date?: string; extra?: Record<string, unknown> } = {};
						if (s.created_at) info.send_date = s.created_at;
						info.extra = normalizeExtra(s.extra);
						return info;
					});
				const activeIdx = Math.max(
					0,
					m.swipes.findIndex((s) => s.id === m.id)
				);
				const activeSwipe = m.swipes[activeIdx] ?? m.swipes[Math.min(swipeId, m.swipes.length - 1)];
				const compatVars = deepClone(activeSwipe?.compat_vars ?? {});
				const hasStatData =
					activeSwipe?.state_data !== null && activeSwipe?.state_data !== undefined;
				const statData =
					activeSwipe?.state_data && typeof activeSwipe.state_data === 'object'
						? expandStateMacros(deepClone(activeSwipe.state_data), macroUser, macroChar)
						: {};
				const combined = combineMessageVars(compatVars, statData, hasStatData);
				return {
					dbId: m.id,
					message_id: m.floor,
					name,
					role: m.role,
					is_hidden: isHidden,
					message: m.content,
					data: combined,
					compatVars,
					hasStatData,
					extra,
					created_at: m.created_at,
					swipe_id: activeIdx,
					swipes,
					swipes_data,
					swipes_info,
					swipeTotal: Math.max(swipeTotal, m.swipes.length),
					siblingIds: m.swipe?.siblings ?? m.swipes.map((s) => s.id)
				};
			}

			const rawData = expandStateMacros(
				(fallbackRawStates[idx]?.data ?? {}) as Record<string, unknown>,
				macroUser,
				macroChar
			);
			const compatVars = deepClone((fallbackCompatVars[idx] ?? {}) as Record<string, unknown>);
			const hasStatData = Object.keys(rawData).length > 0;
			const { swipes, swipes_data } = buildFloorSwipes(
				m.content,
				rawData,
				swipeId,
				swipeTotal,
				compatVars
			);
			const swipes_info: Array<{ send_date?: string; extra?: Record<string, unknown> }> =
				Array.from({ length: swipes.length }, () => ({}));
			const activeInfo: { send_date?: string; extra?: Record<string, unknown> } = {
				extra: deepClone(extra)
			};
			if (m.created_at) activeInfo.send_date = m.created_at;
			swipes_info[swipeId] = activeInfo;
			return {
				dbId: m.id,
				message_id: m.floor,
				name,
				role: m.role,
				is_hidden: isHidden,
				message: m.content,
				data: combineMessageVars(compatVars, rawData, hasStatData),
				compatVars,
				hasStatData,
				extra,
				created_at: m.created_at,
				swipe_id: swipeId,
				swipes,
				swipes_data,
				swipes_info,
				swipeTotal,
				siblingIds: m.swipe?.siblings ?? [m.id]
			};
		});

		this.currentLeafId = chat.current_leaf_id ?? this.floors.at(-1)?.dbId ?? null;
	}

	async refreshBootstrap(): Promise<void> {
		const targetChatId = this.chatId;
		if (targetChatId <= 0) return;
		try {
			const data = await api.getCompatBootstrap(targetChatId);
			if (this.chatId === targetChatId) {
				this.bootstrap = normalizeBootstrap(data);
			}
		} catch {
			// Keep existing bootstrap cache on transient refresh failure.
		}
	}

	setRegexesCache(scope: 'global' | 'character' | 'preset', list: RegexScript[]): void {
		if (!this.regexes) {
			this.regexes = { global: [], character: [], preset: [] };
		}
		this.regexes[scope] = Array.isArray(list) ? deepClone(list) : [];
	}

	setMessageMetaLocal(
		floorId: number,
		patch: { is_hidden?: boolean; extra?: Record<string, unknown> }
	): void {
		const target = this.floors.find((f) => f.message_id === floorId);
		if (!target) return;
		if (patch.is_hidden !== undefined) {
			const nextHidden = Boolean(patch.is_hidden);
			for (const f of this.floors) {
				if (f.message_id === floorId) {
					f.is_hidden = nextHidden;
				}
			}
			if (this.chatDetail && Array.isArray(this.chatDetail.messages)) {
				for (const m of this.chatDetail.messages) {
					if (m.floor === floorId) {
						m.is_hidden = nextHidden;
						if (Array.isArray(m.swipes)) {
							for (const s of m.swipes) {
								s.is_hidden = nextHidden;
							}
						}
					}
				}
			}
		}
		if (patch.extra !== undefined) {
			const nextExtra = normalizeExtra(patch.extra);
			target.extra = nextExtra;
			if (Array.isArray(target.swipes_info)) {
				const sid = target.swipe_id ?? 0;
				if (sid >= 0 && sid < target.swipes_info.length) {
					target.swipes_info[sid] = {
						...(target.swipes_info[sid] ?? {}),
						extra: deepClone(nextExtra)
					};
				}
			}
			if (this.chatDetail && Array.isArray(this.chatDetail.messages)) {
				const msg = this.chatDetail.messages.find((m) => m.id === target.dbId);
				if (msg) {
					msg.extra = deepClone(nextExtra);
					if (Array.isArray(msg.swipes)) {
						const swipe = msg.swipes.find((s) => s.id === target.dbId);
						if (swipe) swipe.extra = deepClone(nextExtra);
					}
				}
			}
		}
	}

	async loadPresetVars(presetId: number | null): Promise<void> {
		this.activePresetId = presetId;
		if (!this.variables.preset) this.variables.preset = {};
		if (!presetId) {
			this.variables.preset = {};
			return;
		}
		try {
			const res = await api.getVariablesWithRevision('preset', presetId);
			this.variables.preset = res.data ?? {};
			if (res.revision !== undefined) {
				this.revisions.set(this.varBucketKey('preset', presetId), res.revision);
			}
		} catch (err) {
			this.variables.preset = {};
			compatReport.recordWriteFailure(
				`getVariables(preset:${presetId})`,
				err instanceof ApiError ? err.message : String(err)
			);
		}
	}

	async loadPresetRegexes(presetId: number | null): Promise<void> {
		if (!this.regexes) {
			this.regexes = { global: [], character: [], preset: [] };
		}
		if (!presetId) {
			this.regexes.preset = [];
			return;
		}
		try {
			const list = await api.listRegex('preset', presetId);
			this.regexes.preset = Array.isArray(list) ? list : [];
		} catch {
			this.regexes.preset = [];
		}
	}

	async ensureExtensionVars(extId: string): Promise<Record<string, unknown>> {
		if (!extId) throw new Error('extension_id is required for extension variable scope');
		if (!this.variables.extensions) this.variables.extensions = {};
		const res = await api.getVariablesWithRevision('extension', 0, extId);
		this.variables.extensions[extId] = res.data ?? {};
		if (res.revision !== undefined) {
			this.revisions.set(this.varBucketKey('extension', 0, extId), res.revision);
		}
		return deepClone(this.variables.extensions[extId]);
	}

	async ensureScriptVars(
		scriptId: string,
		ownerChatId = this.chatId
	): Promise<Record<string, unknown>> {
		if (!scriptId) throw new Error('script_id is required for script variable scope');
		if (!this.variables.scripts) this.variables.scripts = {};
		const res = await api.getVariablesWithRevision('script', ownerChatId, scriptId);
		this.variables.scripts[scriptId] = res.data ?? {};
		if (res.revision !== undefined) {
			this.revisions.set(this.varBucketKey('script', ownerChatId, scriptId), res.revision);
		}
		return deepClone(this.variables.scripts[scriptId]);
	}

	resolveLatestNonSystemIndex(): number {
		for (let i = this.floors.length - 1; i >= 0; i--) {
			if (this.floors[i].role !== 'system') return i;
		}
		return -1;
	}

	resolveFloorIndex(idOrDepth?: number | 'latest', options?: { skipSystem?: boolean }): number {
		const n = this.floors.length;
		if (n === 0) return -1;
		if (idOrDepth === undefined || idOrDepth === 'latest') {
			return options?.skipSystem ? this.resolveLatestNonSystemIndex() : n - 1;
		}
		if (!Number.isInteger(idOrDepth)) return -1;
		const idx = idOrDepth < 0 ? n + idOrDepth : idOrDepth;
		if (idx < 0 || idx >= n) return -1;
		return idx;
	}

	getScopeVars(scope: 'global' | 'character' | 'chat'): Record<string, unknown> {
		return this.getScopedVars(scope);
	}

	setScopeVars(scope: 'global' | 'character' | 'chat', next: Record<string, unknown>): void {
		void this.setScopedVars(scope, next);
	}

	getScopedVars(scope: BackendVariableScope, key?: string): Record<string, unknown> {
		switch (scope) {
			case 'global':
			case 'character':
			case 'chat':
				return deepClone(this.variables[scope] ?? {});
			case 'preset':
				if (!this.activePresetId) {
					throw new Error('No active preset for preset variable scope');
				}
				return deepClone(this.variables.preset ?? {});
			case 'extension':
				if (!key) throw new Error('extension_id is required for extension variable scope');
				return deepClone(this.variables.extensions?.[key] ?? {});
			case 'script':
				if (!key) throw new Error('script_id is required for script variable scope');
				return deepClone(this.variables.scripts?.[key] ?? {});
		}
	}

	setScopedVars(
		scope: BackendVariableScope,
		next: Record<string, unknown>,
		key?: string
	): Promise<void> {
		const copy = deepClone(next ?? {});
		if (scope === 'preset' && !this.activePresetId) {
			throw new Error('No active preset for preset variable scope');
		}
		if (scope === 'extension' && !key) {
			throw new Error('extension_id is required for extension variable scope');
		}
		if (scope === 'script' && !key) {
			throw new Error('script_id is required for script variable scope');
		}

		if (scope === 'global' || scope === 'character' || scope === 'chat' || scope === 'preset') {
			this.variables[scope] = copy;
		} else if (scope === 'extension') {
			if (!this.variables.extensions) this.variables.extensions = {};
			this.variables.extensions[key!] = copy;
		} else {
			if (!this.variables.scripts) this.variables.scripts = {};
			this.variables.scripts[key!] = copy;
		}

		const owner = this.resolveScopeOwner(scope);
		const normalizedKey = scope === 'extension' || scope === 'script' ? key! : '';
		const bucketKey = this.varBucketKey(scope, owner, normalizedKey);
		const label = normalizedKey
			? `putVariables(${scope}:${normalizedKey})`
			: `putVariables(${scope})`;

		this.onVariablesChanged?.(scope, deepClone(copy), normalizedKey || undefined);

		return this.enqueueWrite(bucketKey, label, async () => {
			const expectedRev = this.revisions.get(bucketKey);
			const res = await api.putVariablesWithRevision(
				scope,
				owner,
				copy,
				normalizedKey || undefined,
				expectedRev
			);
			if (res.revision !== undefined) {
				this.revisions.set(bucketKey, res.revision);
			}
		});
	}

	getMessageStateData(
		idOrDepth?: number | 'latest',
		options?: { skipSystem?: boolean }
	): Record<string, unknown> {
		const idx = this.resolveFloorIndex(idOrDepth, options);
		if (idx === -1) return {};
		return deepClone((this.floors[idx].data?.stat_data as Record<string, unknown>) ?? {});
	}

	getMessageVars(
		idOrDepth?: number | 'latest',
		options?: { skipSystem?: boolean }
	): Record<string, unknown> {
		const idx = this.resolveFloorIndex(idOrDepth, options);
		if (idx === -1) return {};
		const floor = this.floors[idx];
		const rawStat =
			floor.data?.stat_data && typeof floor.data.stat_data === 'object'
				? (floor.data.stat_data as Record<string, unknown>)
				: null;
		const hasStat = Boolean(floor.hasStatData || (rawStat && Object.keys(rawStat).length > 0));
		return combineMessageVars(floor.compatVars, rawStat, hasStat);
	}

	setMessageVars(
		idOrDepth: number | 'latest' | undefined,
		vars: Record<string, unknown>,
		options?: { skipSystem?: boolean }
	): number {
		const idx = this.resolveFloorIndex(idOrDepth, options);
		if (idx === -1) return -1;
		const floor = this.floors[idx];
		const input = vars && typeof vars === 'object' && !Array.isArray(vars) ? vars : {};

		const prevCompat = floor.compatVars ?? {};
		const nextCompat: Record<string, unknown> = {};
		for (const [k, v] of Object.entries(input)) {
			if (k !== 'stat_data') nextCompat[k] = deepClone(v);
		}
		const compatChanged = stableJson(prevCompat) !== stableJson(nextCompat);
		floor.compatVars = nextCompat;
		if (compatChanged) {
			const compatCopy = deepClone(nextCompat);
			void this.enqueueWrite(
				`msg:${floor.dbId}:compat`,
				`putMessageCompatVars(#${floor.message_id})`,
				async () => {
					await api.putMessageCompatVars(floor.dbId, compatCopy);
				}
			);
		}

		const hasStatKey = Object.prototype.hasOwnProperty.call(input, 'stat_data');
		if (hasStatKey) {
			const prevStat =
				floor.data?.stat_data && typeof floor.data.stat_data === 'object'
					? (floor.data.stat_data as Record<string, unknown>)
					: {};
			const nextStat =
				input.stat_data && typeof input.stat_data === 'object' && !Array.isArray(input.stat_data)
					? deepClone(input.stat_data as Record<string, unknown>)
					: {};
			const statChanged = !floor.hasStatData || stableJson(prevStat) !== stableJson(nextStat);
			floor.hasStatData = true;
			if (statChanged) {
				floor.data = combineMessageVars(floor.compatVars, nextStat, true);
				const statCopy = deepClone(nextStat);
				void this.enqueueWrite(
					`msg:${floor.dbId}:state`,
					`putMessageRawState(#${floor.message_id})`,
					async () => {
						await api.putMessageRawState(floor.dbId, statCopy);
					}
				);
				this.onStateChanged?.(floor.message_id, deepClone(statCopy));
			} else {
				floor.data = combineMessageVars(floor.compatVars, prevStat, true);
			}
		} else {
			const existingStat =
				floor.data?.stat_data && typeof floor.data.stat_data === 'object'
					? (floor.data.stat_data as Record<string, unknown>)
					: null;
			const hasExistingStat = Boolean(
				floor.hasStatData || (existingStat && Object.keys(existingStat).length > 0)
			);
			floor.data = combineMessageVars(floor.compatVars, existingStat, hasExistingStat);
		}

		if (Array.isArray(floor.swipes_data)) {
			const sid = floor.swipe_id ?? 0;
			if (sid >= 0 && sid < floor.swipes_data.length) {
				floor.swipes_data[sid] = deepClone(floor.data);
			}
		}
		return floor.message_id;
	}

	setMessageStateData(
		idOrDepth: number | 'latest' | undefined,
		statData: Record<string, unknown>,
		options?: { skipSystem?: boolean }
	): number {
		const idx = this.resolveFloorIndex(idOrDepth, options);
		if (idx === -1) return -1;
		const floor = this.floors[idx];
		const copy = deepClone(statData ?? {});
		floor.hasStatData = true;
		floor.data = combineMessageVars(floor.compatVars, copy, true);
		if (Array.isArray(floor.swipes_data)) {
			const sid = floor.swipe_id ?? 0;
			if (sid >= 0 && sid < floor.swipes_data.length) {
				floor.swipes_data[sid] = deepClone(floor.data);
			}
		}
		this.onStateChanged?.(floor.message_id, deepClone(copy));
		void this.enqueueWrite(
			`msg:${floor.dbId}:state`,
			`putMessageRawState(#${floor.message_id})`,
			async () => {
				await api.putMessageRawState(floor.dbId, copy);
			}
		);
		return floor.message_id;
	}
}
