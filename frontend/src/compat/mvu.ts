import { api, ApiError } from '../lib/api.ts';
import { compatReport } from '../lib/compatReport.ts';
import {
	combineMessageVars,
	deepClone,
	expandStateMacros,
	type CompatSyncCache
} from './cache.ts';
import type { CompatEventBus } from './events.ts';
import {
	createEmptyMvuData,
	isMvuData,
	isValueWithDescription,
	MVU_EVENTS,
	MVU_EXPORTED_EVENTS,
	type MvuData,
	type UpdateContext
} from './mvu/types.ts';
import { updateVariable, updateVariables } from './mvu/updateVariables.ts';
import { getPath } from './mvu/utils.ts';
import type { VariableOption } from './types.ts';

export {
	createEmptyMvuData,
	isMvuData,
	MVU_EVENTS,
	MVU_EXPORTED_EVENTS,
	type MvuData,
	type UpdateContext
} from './mvu/types.ts';
export {
	extractCommands,
	parseCommandValue,
	parseParameters,
	pathFix,
	updateVariable,
	updateVariables
} from './mvu/updateVariables.ts';
export {
	cleanUpMetadata,
	EXTENSIBLE_MARKER,
	generateSchema,
	getSchemaForPath,
	reconcileAndApplySchema
} from './mvu/schema.ts';

const MVU_EXPORTED_OWNER = 'mvu-exported';
const MAX_EXTRA_MODEL_RETRIES = 2;

export interface ExtraAnalysisLock {
	active: boolean;
}

export interface ExtraGenerateOptions {
	prompts?: Array<{ role: 'system' | 'user' | 'assistant'; content: string }>;
	user_input?: string;
	task?: string;
	task_suffix?: string;
	preset_name?: string;
	should_silence?: boolean;
}

export interface InvokeExtraModelOptions {
	task?: string;
	task_suffix?: string;
	user_input?: string;
	prompts?: Array<{ role: 'system' | 'user' | 'assistant'; content: string }>;
	preset_name?: string;
	validate_result?: (result: string) => boolean | Promise<boolean>;
}

export interface CreateMvuOptions {
	getScriptKey?: () => string;
	substituteMacros?: (text: string) => string;
	runExtraGenerate?: (opts: ExtraGenerateOptions) => Promise<string>;
	duringExtraAnalysis?: ExtraAnalysisLock;
	getBackgroundProfile?: () => string | undefined;
}

export interface RegisterMvuListenersOptions {
	substituteMacros?: (text: string) => string;
	mvu?: ReturnType<typeof createMvuGlobal>;
}

export interface AutoParseMvuOptions {
	bus: CompatEventBus;
	cache: CompatSyncCache;
	floor: number;
	messageDbId: number;
	messageContent: string;
	extra?: Record<string, unknown> | null;
	parentMvuData?: MvuData | null;
	substituteMacros?: (text: string) => string;
	onCommitted?: (result: {
		floor: number;
		messageDbId: number;
		mvuData: MvuData;
		content?: string;
		stateSnapshotId: number;
	}) => void | Promise<void>;
}

type ResolvedTarget =
	| { kind: 'scope'; scope: 'global' | 'character' | 'chat' | 'preset' }
	| { kind: 'extension'; key: string }
	| { kind: 'script'; key: string }
	| { kind: 'message'; floor: number | 'latest'; skipSystem: boolean };

function hasOwn(obj: Record<string, unknown>, key: string): boolean {
	return Object.prototype.hasOwnProperty.call(obj, key);
}

function isPlainRecord(val: unknown): val is Record<string, unknown> {
	return val !== null && typeof val === 'object' && !Array.isArray(val);
}

function isAbortError(err: unknown): boolean {
	if (!err || typeof err !== 'object') return false;
	const rec = err as { name?: unknown };
	return rec.name === 'AbortError';
}

/**
 * Recursively fills keys present in `source` that are missing or `undefined` in `target`.
 * Never overwrites existing values (including `null`, `0`, `false`, `""`, or arrays).
 * Returns `true` if `target` was modified.
 */
function mergeMissingDeep(
	target: Record<string, unknown>,
	source: Record<string, unknown>
): boolean {
	let changed = false;
	for (const [k, v] of Object.entries(source)) {
		if (!hasOwn(target, k) || target[k] === undefined) {
			target[k] = deepClone(v);
			changed = true;
		} else if (isPlainRecord(target[k]) && isPlainRecord(v)) {
			if (mergeMissingDeep(target[k], v)) {
				changed = true;
			}
		}
	}
	return changed;
}

/**
 * Fills only missing standard MvuData fields with upstream `createEmptyGameData()`
 * defaults, preserving stored fields and any extra keys verbatim without fabricating
 * derived data (e.g., never clones `stat_data` into `display_data`).
 */
export function normalizeMvuData(raw: Record<string, unknown> | null | undefined): MvuData {
	const out: Record<string, unknown> =
		raw && typeof raw === 'object' && !Array.isArray(raw) ? deepClone(raw) : {};
	const defaults = createEmptyMvuData();
	if (!hasOwn(out, 'initialized_lorebooks') || out.initialized_lorebooks === undefined) {
		out.initialized_lorebooks = defaults.initialized_lorebooks;
	}
	if (!hasOwn(out, 'stat_data') || out.stat_data === undefined) {
		out.stat_data = defaults.stat_data;
	}
	if (!hasOwn(out, 'schema') || out.schema === undefined) {
		out.schema = defaults.schema;
	}
	if (!hasOwn(out, 'display_data') || out.display_data === undefined) {
		out.display_data = defaults.display_data;
	}
	if (!hasOwn(out, 'delta_data') || out.delta_data === undefined) {
		out.delta_data = defaults.delta_data;
	}
	return out as MvuData;
}

function resolveMvuTarget(
	option: VariableOption | undefined,
	cache: CompatSyncCache,
	boundFloor: number | undefined,
	scriptKey: string
): ResolvedTarget {
	const t = option?.type ?? 'chat';
	if (t === 'global' || t === 'character' || t === 'chat') {
		return { kind: 'scope', scope: t };
	}
	if (t === 'preset') {
		if (!cache.activePresetId) {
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
		return { kind: 'script', key: optId || scriptKey || 'default' };
	}
	if (t === 'message') {
		if (option?.message_id !== undefined && option.message_id !== 'latest') {
			const rawId = option.message_id;
			const n = cache.floors.length;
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
	compatReport.recordUnimplemented(
		cache.characterDetail?.name ?? 'card',
		`Mvu.variables(${String(t)})`
	);
	throw new Error(`Unsupported MVU variable scope "${String(t)}"`);
}

export function createMvuGlobal(
	cache: CompatSyncCache,
	bus: CompatEventBus,
	getBoundFloor: () => number | undefined,
	opts: CreateMvuOptions = {}
) {
	const getScriptKey = opts.getScriptKey ?? (() => 'default');
	const extraLock: ExtraAnalysisLock = opts.duringExtraAnalysis ?? { active: false };

	const resolveCurrentMessageId = (): number => {
		const bound = getBoundFloor();
		if (typeof bound === 'number') return bound;
		return Math.max(0, cache.floors.length - 1);
	};

	const emitEvent = (event: string, ...args: unknown[]) => bus.emit(event, ...args);

	const getMvuData = (options: VariableOption = { type: 'chat' }): MvuData => {
		const target = resolveMvuTarget(options, cache, getBoundFloor(), getScriptKey());
		if (target.kind === 'message') {
			return normalizeMvuData(
				cache.getMessageVars(target.floor, { skipSystem: target.skipSystem })
			);
		}
		if (target.kind === 'extension') {
			return normalizeMvuData(cache.getScopedVars('extension', target.key));
		}
		if (target.kind === 'script') {
			return normalizeMvuData(cache.getScopedVars('script', target.key));
		}
		return normalizeMvuData(cache.getScopedVars(target.scope));
	};

	/**
	 * Synchronously replaces cached MVU data and enqueues the backend write (C18).
	 * Throws synchronously for invalid scopes or out-of-range message IDs.
	 */
	const replaceMvuData = (mvuData: MvuData, options: VariableOption = { type: 'chat' }): void => {
		const target = resolveMvuTarget(options, cache, getBoundFloor(), getScriptKey());
		const copy = deepClone(mvuData ?? ({} as MvuData)) as Record<string, unknown>;
		if (target.kind === 'message') {
			cache.setMessageVars(target.floor, copy, { skipSystem: target.skipSystem });
			return;
		}
		if (target.kind === 'extension') {
			void cache.setScopedVars('extension', copy, target.key);
			return;
		}
		if (target.kind === 'script') {
			void cache.setScopedVars('script', copy, target.key);
			return;
		}
		void cache.setScopedVars(target.scope, copy);
	};

	/**
	 * Loads the character's state template `initial` tree and deep-fills missing
	 * keys into `mvuData.stat_data` without overwriting existing values (C4).
	 */
	const reloadInitVar = async (mvuData: MvuData): Promise<boolean> => {
		if (!mvuData || typeof mvuData !== 'object' || !cache.characterId) {
			return false;
		}
		let initial: unknown;
		try {
			const template = await api.getCharacterStateTemplate(cache.characterId);
			initial = template?.initial;
		} catch (err) {
			if (err instanceof ApiError && err.status === 404) {
				return false;
			}
			console.warn('[AgenTavernCompat] reloadInitVar failed:', err);
			return false;
		}
		if (!isPlainRecord(initial)) {
			return false;
		}
		const macroUser =
			cache.chatDetail?.display?.user_name || cache.chatDetail?.persona_name || 'User';
		const macroChar =
			cache.chatDetail?.display?.char_name || cache.chatDetail?.character_name || '';
		const resolvedInitial = expandStateMacros(initial, macroUser, macroChar);
		if (!isPlainRecord(mvuData.stat_data)) {
			mvuData.stat_data = {};
			mergeMissingDeep(mvuData.stat_data, resolvedInitial);
			return true;
		}
		return mergeMissingDeep(mvuData.stat_data, resolvedInitial);
	};

	/**
	 * Runs an extra-model analysis call with concurrency locking and up to 2 retries (C5).
	 * Returns `null` when locked, cancelled, unavailable, or all attempts fail validation.
	 */
	const invokeExtraModelWithStrategy = async (
		options: InvokeExtraModelOptions = {}
	): Promise<string | null> => {
		if (extraLock.active) {
			return null;
		}
		const runExtraGenerate = opts.runExtraGenerate;
		if (!runExtraGenerate) {
			return null;
		}
		extraLock.active = true;
		try {
			const parts: string[] = [];
			if (options.task) parts.push(options.task);
			if (options.user_input) parts.push(options.user_input);
			if (options.task_suffix) parts.push(options.task_suffix);
			const presetName = options.preset_name ?? opts.getBackgroundProfile?.();
			const genOpts: ExtraGenerateOptions = {
				user_input: parts.join('\n\n'),
				task: options.task,
				task_suffix: options.task_suffix,
				...(options.prompts ? { prompts: options.prompts } : {}),
				...(presetName ? { preset_name: presetName } : {}),
				should_silence: true
			};

			for (let attempt = 0; attempt <= MAX_EXTRA_MODEL_RETRIES; attempt++) {
				try {
					const raw = await runExtraGenerate(genOpts);
					if (typeof raw !== 'string') {
						continue;
					}
					if (options.validate_result) {
						const valid = await options.validate_result(raw);
						if (!valid) {
							continue;
						}
					}
					return raw;
				} catch (err) {
					if (isAbortError(err)) {
						return null;
					}
					if (attempt >= MAX_EXTRA_MODEL_RETRIES) {
						return null;
					}
				}
			}
			return null;
		} finally {
			extraLock.active = false;
		}
	};

	return {
		events: MVU_EVENTS,

		getMvuData,
		replaceMvuData,
		reloadInitVar,
		invokeExtraModelWithStrategy,

		async parseMessage(message: string, oldData: MvuData): Promise<MvuData | undefined> {
			const result = deepClone(oldData);
			await updateVariables(message, result, {
				emit: emitEvent,
				substituteMacros: opts.substituteMacros
			});
			return result;
		},

		/** @deprecated */
		getCurrentMvuData(): MvuData {
			return getMvuData({ type: 'message', message_id: resolveCurrentMessageId() });
		},

		/** @deprecated */
		replaceCurrentMvuData(mvuData: MvuData): void {
			replaceMvuData(mvuData, { type: 'message', message_id: resolveCurrentMessageId() });
		},

		/** @deprecated */
		async setMvuVariable(
			mvuData: MvuData,
			path: string,
			newValue: unknown,
			{ reason = '', is_recursive = false }: { reason?: string; is_recursive?: boolean } = {}
		): Promise<boolean> {
			return updateVariable(mvuData.stat_data, path, newValue, reason, is_recursive, emitEvent);
		},

		/** @deprecated */
		getMvuVariable(
			mvuData: MvuData,
			path: string,
			{
				category = 'stat',
				default_value = undefined
			}: { category?: 'stat' | 'display' | 'delta'; default_value?: unknown } = {}
		): unknown {
			let data: Record<string, unknown> | undefined;
			switch (category) {
				case 'stat':
					data = mvuData.stat_data;
					break;
				case 'display':
					data = mvuData.display_data;
					break;
				case 'delta':
					data = mvuData.delta_data;
					break;
			}
			const value = getPath(data, path, default_value);
			if (isValueWithDescription(value)) {
				return value[0];
			}
			return value;
		},

		/** @deprecated */
		getRecordFromMvuData(
			mvuData: MvuData,
			category: 'stat' | 'display' | 'delta'
		): Record<string, unknown> | undefined {
			switch (category) {
				case 'stat':
					return mvuData.stat_data;
				case 'display':
					return mvuData.display_data;
				case 'delta':
					return mvuData.delta_data;
			}
		},

		isDuringExtraAnalysis(): boolean {
			return Boolean(extraLock.active);
		}
	};
}

/**
 * Registers MVU exported event listeners (`mag_invoke_mvu`, `mag_update_variable`)
 * on `bus` and emits the sticky `global_Mvu_initialized` event (C3).
 */
export function registerMvuExportedEventListeners(
	bus: CompatEventBus,
	_cache: CompatSyncCache,
	opts: RegisterMvuListenersOptions = {}
): { stop: () => void } {
	bus.clearOwner(MVU_EXPORTED_OWNER);
	const emitEvent = (event: string, ...args: unknown[]) => bus.emit(event, ...args);

	bus.on(MVU_EXPORTED_OWNER, MVU_EXPORTED_EVENTS.INVOKE_MVU_PROCESS, async (msgContent, payload) => {
		if (typeof msgContent !== 'string' || !isPlainRecord(payload)) {
			return;
		}
		const rec = payload as { old_variables?: MvuData; new_variables?: MvuData };
		if (!isPlainRecord(rec.old_variables)) {
			return;
		}
		const cloned = deepClone(rec.old_variables);
		await updateVariables(msgContent, cloned, {
			emit: emitEvent,
			substituteMacros: opts.substituteMacros
		});
		rec.new_variables = cloned;
	});

	bus.on(
		MVU_EXPORTED_OWNER,
		MVU_EXPORTED_EVENTS.UPDATE_VARIABLE,
		async (statData, path, newValue, reason, isRecursive) => {
			if (!isPlainRecord(statData) || typeof path !== 'string') {
				return;
			}
			await updateVariable(
				statData,
				path,
				newValue,
				typeof reason === 'string' ? reason : '',
				Boolean(isRecursive),
				emitEvent
			);
		}
	);

	void bus.emitSticky('global_Mvu_initialized', ...(opts.mvu ? [opts.mvu] : []));

	return {
		stop: () => bus.clearOwner(MVU_EXPORTED_OWNER)
	};
}

/**
 * Idempotently parses and atomically commits a pending MVU assistant message (B4).
 * Uses `parentMvuData` (pre-turn snapshot) as the baseline, emits `BEFORE_MESSAGE_UPDATE`
 * so listeners may modify `message_content`, and commits via `POST /api/messages/:id/mvu-commit`.
 * Returns `false` silently if not pending, missing `content_hash`, or server returns 409 Conflict.
 */
export async function maybeAutoParseMvuMessage(opts: AutoParseMvuOptions): Promise<boolean> {
	const { bus, cache, floor, messageDbId, messageContent, extra, parentMvuData } = opts;
	const mvuMeta = isPlainRecord(extra) && isPlainRecord(extra.mvu) ? extra.mvu : null;
	if (!mvuMeta || mvuMeta.status !== 'pending') {
		return false;
	}
	const expectedHash = typeof mvuMeta.content_hash === 'string' ? mvuMeta.content_hash.trim() : '';
	if (!expectedHash) {
		return false;
	}

	const updated = normalizeMvuData(parentMvuData ?? null);
	await updateVariables(messageContent, updated, {
		emit: (event, ...args) => bus.emit(event, ...args),
		substituteMacros: opts.substituteMacros
	});

	const cachedFloor = cache.floors.find((f) => f.dbId === messageDbId) ?? cache.floors[floor];
	const context: UpdateContext = {
		variables: updated,
		message_id: floor,
		swipe_id: cachedFloor?.swipe_id ?? 0,
		message_content: messageContent
	};
	await bus.emit(MVU_EVENTS.BEFORE_MESSAGE_UPDATE, context);
	const modifiedContent =
		context.message_content !== messageContent ? context.message_content : undefined;

	const nextCompat: Record<string, unknown> = {};
	for (const [k, v] of Object.entries(updated)) {
		if (k !== 'stat_data') nextCompat[k] = deepClone(v);
	}

	let commitRes: { ok: boolean; state_snapshot_id: number };
	try {
		commitRes = await api.commitMessageMVU(messageDbId, {
			expected_hash: expectedHash,
			data: deepClone(updated.stat_data),
			...(Object.keys(nextCompat).length > 0 ? { compat_vars: nextCompat } : {}),
			...(modifiedContent !== undefined ? { content: modifiedContent } : {})
		});
	} catch (err) {
		if (err instanceof ApiError && err.status === 409) {
			return false;
		}
		throw err;
	}

	// Update local cache without re-enqueueing PUT /state/raw.
	if (cachedFloor) {
		cachedFloor.compatVars = nextCompat;
		cachedFloor.hasStatData = true;
		cachedFloor.data = combineMessageVars(nextCompat, updated.stat_data, true);
		const sid = cachedFloor.swipe_id ?? 0;
		if (Array.isArray(cachedFloor.swipes_data) && sid >= 0 && sid < cachedFloor.swipes_data.length) {
			cachedFloor.swipes_data[sid] = deepClone(cachedFloor.data);
		}
		if (modifiedContent !== undefined) {
			cachedFloor.message = modifiedContent;
			if (Array.isArray(cachedFloor.swipes) && sid >= 0 && sid < cachedFloor.swipes.length) {
				cachedFloor.swipes[sid] = modifiedContent;
			}
		}
		const prevExtra = isPlainRecord(cachedFloor.extra) ? cachedFloor.extra : {};
		cachedFloor.extra = {
			...prevExtra,
			mvu: {
				...mvuMeta,
				status: 'applied'
			}
		};
	}

	cache.onStateChanged?.(floor, deepClone(updated.stat_data));
	await opts.onCommitted?.({
		floor,
		messageDbId,
		mvuData: updated,
		...(modifiedContent !== undefined ? { content: modifiedContent } : {}),
		stateSnapshotId: commitRes.state_snapshot_id
	});

	return true;
}
