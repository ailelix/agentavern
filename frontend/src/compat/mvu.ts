import { compatReport } from '../lib/compatReport.ts';
import { deepClone, type CompatSyncCache } from './cache.ts';
import type { CompatEventBus } from './events.ts';
import type { VariableOption } from './types.ts';

export const MVU_EVENTS = {
	VARIABLE_INITIALIZED: 'mag_variable_initialized',
	VARIABLE_UPDATE_STARTED: 'mag_variable_update_started',
	COMMAND_PARSED: 'mag_command_parsed',
	VARIABLE_UPDATE_ENDED: 'mag_variable_update_ended',
	BEFORE_MESSAGE_UPDATE: 'mag_before_message_update'
} as const;

export interface MvuData {
	initialized_lorebooks: Record<string, unknown[]>;
	stat_data: Record<string, unknown>;
	display_data: Record<string, unknown>;
	delta_data: Record<string, unknown>;
	[key: string]: unknown;
}

function resolveMvuScope(type: string, cache: CompatSyncCache): 'global' | 'character' | 'chat' {
	if (type === 'global' || type === 'character' || type === 'chat') {
		return type;
	}
	compatReport.recordUnimplemented(
		cache.characterDetail?.name ?? 'card',
		`Mvu.variables(${String(type)})`
	);
	throw new Error(`Unsupported MVU variable scope "${String(type)}"`);
}

export function createMvuGlobal(
	cache: CompatSyncCache,
	bus: CompatEventBus,
	getBoundFloor: () => number | undefined
) {
	const resolveOptFloor = (opt?: VariableOption): number | 'latest' => {
		if (opt?.message_id !== undefined) return opt.message_id;
		const bound = getBoundFloor();
		return bound !== undefined ? bound : 'latest';
	};

	return {
		events: MVU_EVENTS,

		getMvuData(options: VariableOption = { type: 'message' }): MvuData {
			const type = options?.type ?? 'message';
			if (type === 'message') {
				const stat = cache.getMessageStateData(resolveOptFloor(options));
				return {
					initialized_lorebooks: {},
					stat_data: stat,
					display_data: deepClone(stat),
					delta_data: {}
				};
			}
			const scope = resolveMvuScope(type, cache);
			const vars = cache.getScopeVars(scope);
			const stat = (vars.stat_data as Record<string, unknown>) ?? vars;
			return {
				initialized_lorebooks: {},
				stat_data: deepClone(stat),
				display_data: deepClone(stat),
				delta_data: {}
			};
		},

		async replaceMvuData(
			mvuData: Partial<MvuData> & Record<string, unknown>,
			options: VariableOption = { type: 'message' }
		): Promise<void> {
			const type = options?.type ?? 'message';
			const nextStat = deepClone((mvuData?.stat_data as Record<string, unknown>) ?? mvuData ?? {});
			if (type === 'message') {
				const target = resolveOptFloor(options);
				const prevStat = cache.getMessageStateData(target);
				const prev: MvuData = {
					initialized_lorebooks: {},
					stat_data: prevStat,
					display_data: deepClone(prevStat),
					delta_data: {}
				};
				cache.setMessageStateData(target, nextStat);
				const updated: MvuData = {
					initialized_lorebooks: {},
					stat_data: nextStat,
					display_data: deepClone(nextStat),
					delta_data: {}
				};
				await bus.emit(MVU_EVENTS.VARIABLE_UPDATE_ENDED, updated, prev);
				return;
			}
			const scope = resolveMvuScope(type, cache);
			const cur = cache.getScopeVars(scope);
			const prevStat = (cur.stat_data as Record<string, unknown>) ?? cur;
			cache.setScopeVars(scope, { ...cur, stat_data: nextStat });
			const prev: MvuData = {
				initialized_lorebooks: {},
				stat_data: deepClone(prevStat),
				display_data: deepClone(prevStat),
				delta_data: {}
			};
			const updated: MvuData = {
				initialized_lorebooks: {},
				stat_data: nextStat,
				display_data: deepClone(nextStat),
				delta_data: {}
			};
			await bus.emit(MVU_EVENTS.VARIABLE_UPDATE_ENDED, updated, prev);
		},

		async parseMessage(_msg: string, oldData: MvuData): Promise<MvuData> {
			compatReport.recordUnimplemented(cache.characterDetail?.name ?? 'card', 'Mvu.parseMessage');
			return oldData;
		}
	};
}
