import { compatReport } from '../lib/compatReport.ts';
import { deepClone, type CompatSyncCache } from './cache.ts';
import type { CompatEventBus } from './events.ts';
import {
	createEmptyMvuData,
	isMvuData,
	isValueWithDescription,
	MVU_EVENTS,
	MVU_EXPORTED_EVENTS,
	type MvuData
} from './mvu/types.ts';
import { updateVariable, updateVariables } from './mvu/updateVariables.ts';
import { getPath } from './mvu/utils.ts';
import type { VariableOption } from './types.ts';

export {
	createEmptyMvuData,
	isMvuData,
	MVU_EVENTS,
	MVU_EXPORTED_EVENTS,
	type MvuData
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

export interface CreateMvuOptions {
	getScriptKey?: () => string;
	substituteMacros?: (text: string) => string;
}

type ResolvedTarget =
	| { kind: 'scope'; scope: 'global' | 'character' | 'chat' | 'preset' }
	| { kind: 'extension'; key: string }
	| { kind: 'script'; key: string }
	| { kind: 'message'; floor: number | 'latest'; skipSystem: boolean };

function hasOwn(obj: Record<string, unknown>, key: string): boolean {
	return Object.prototype.hasOwnProperty.call(obj, key);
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

	const replaceMvuData = async (
		mvuData: MvuData,
		options: VariableOption = { type: 'chat' }
	): Promise<void> => {
		const target = resolveMvuTarget(options, cache, getBoundFloor(), getScriptKey());
		const copy = deepClone(mvuData ?? ({} as MvuData)) as Record<string, unknown>;
		if (target.kind === 'message') {
			cache.setMessageVars(target.floor, copy, { skipSystem: target.skipSystem });
			return;
		}
		if (target.kind === 'extension') {
			await cache.setScopedVars('extension', copy, target.key);
			return;
		}
		if (target.kind === 'script') {
			await cache.setScopedVars('script', copy, target.key);
			return;
		}
		await cache.setScopedVars(target.scope, copy);
	};

	return {
		events: MVU_EVENTS,

		getMvuData,
		replaceMvuData,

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
		async replaceCurrentMvuData(mvuData: MvuData): Promise<void> {
			await replaceMvuData(mvuData, { type: 'message', message_id: resolveCurrentMessageId() });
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
			return false;
		}
	};
}
