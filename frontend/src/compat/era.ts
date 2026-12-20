import type { CompatEventBus } from './events.ts';

export const ERA_VERSION = '2.0.14';
export const ERA_FEATURES = ['version', 'getVarsAt', 'commit', 'applyText'] as const;
const ERA_EVENT_OWNER = 'era-runtime';

export interface EraFloorSnapshot {
	floor: number;
	dbId: number;
	isUser: boolean;
	stat: Record<string, unknown>;
}

export interface EraApplyResult {
	data: unknown;
	issues: Array<{ kind?: string; path?: string; reason?: string }>;
}

export interface EraDeps {
	getFloors: () => EraFloorSnapshot[];
	getLatestAIFloor: () => EraFloorSnapshot | null;
	eraApply: (msgId: number, text: string) => Promise<EraApplyResult>;
	refreshCache: () => Promise<void>;
	bus: CompatEventBus;
	recordUnimplemented: (apiName: string) => void;
}

export interface EraWriteOptions {
	mk?: string;
	message_id?: number;
	atomic?: boolean;
	key?: string;
}

export interface EraCommitOp {
	insert?: unknown;
	edit?: unknown;
	delete?: unknown;
	patch?: unknown;
	call?: unknown;
}

export interface EraWriteDoneDetail {
	mk: string;
	message_id: number;
	is_user: boolean;
	actions: {
		rollback: boolean;
		apply: boolean;
		resync: boolean;
		api: boolean;
		apiWrite: boolean;
		editedResync: boolean;
		swipedRollback: boolean;
	};
	selectedMks: string[];
	editLogs: Record<string, unknown>;
	stat: Record<string, unknown>;
	statWithoutMeta: Record<string, unknown>;
	consecutiveProcessingCount: number;
}

export interface EraSnapshotResult {
	mk: string;
	message_id: number;
	is_user: boolean;
	stat: Record<string, unknown>;
	statWithoutMeta: Record<string, unknown>;
}

export interface EraGlobal {
	version: string;
	features: string[];
	getCurrentVars: () => { stat: Record<string, unknown>; statWithoutMeta: Record<string, unknown> };
	getVarsAt: (where: number | string | { message_id?: number; mk?: string }) => Promise<EraSnapshotResult>;
	commit: (
		operations: EraCommitOp | EraCommitOp[],
		options?: EraWriteOptions
	) => Promise<{ mk: string; stat: Record<string, unknown>; statWithoutMeta: Record<string, unknown> }>;
	applyText: (
		text: string,
		options?: EraWriteOptions
	) => Promise<{ mk: string; stat: Record<string, unknown>; statWithoutMeta: Record<string, unknown> }>;
	sync: () => Promise<void>;
	hasSchema: () => boolean;
	hasHook: (id?: string, phase?: string) => boolean;
	hasTool: (name?: string) => boolean;
	hasExprFn: (name?: string) => boolean;
	hasEntryFilter: (id?: string) => boolean;
	registerSchema: (...args: unknown[]) => void;
	unregisterSchema: (...args: unknown[]) => void;
	onBeforeApply: (...args: unknown[]) => void;
	onAfterApply: (...args: unknown[]) => void;
	registerTool: (...args: unknown[]) => void;
	registerExprFn: (...args: unknown[]) => void;
	registerEntryFilter: (...args: unknown[]) => void;
	simulate: (...args: unknown[]) => Promise<null>;
	parseCommands: (...args: unknown[]) => unknown[];
	setMessageText: (...args: unknown[]) => Promise<void>;
	keepMessageKey: (...args: unknown[]) => void;
	checkSchema: (...args: unknown[]) => unknown[];
	describeSchema: (...args: unknown[]) => null;
	extra: Record<string, unknown>;
	emitWriteDone: (opts?: { resync?: boolean; apiWrite?: boolean }) => Promise<EraWriteDoneDetail | null>;
	replayLastWriteDone: () => Promise<void>;
}

export function makeEraMk(dbId: number): string {
	return `era_mk_${dbId}`;
}

function cloneObj(val: unknown): Record<string, unknown> {
	if (!val || typeof val !== 'object' || Array.isArray(val)) return {};
	try {
		return structuredClone(val as Record<string, unknown>);
	} catch {
		return JSON.parse(JSON.stringify(val)) as Record<string, unknown>;
	}
}

export function setByDotPath(
	target: Record<string, unknown>,
	path: string,
	value: unknown
): Record<string, unknown> {
	const parts = path.split('.').filter((p) => p.length > 0);
	if (parts.length === 0) return target;
	let cur: Record<string, unknown> = target;
	for (let i = 0; i < parts.length - 1; i++) {
		const k = parts[i];
		const existing = cur[k];
		if (!existing || typeof existing !== 'object' || Array.isArray(existing)) {
			cur[k] = {};
		}
		cur = cur[k] as Record<string, unknown>;
	}
	cur[parts[parts.length - 1]] = value;
	return target;
}

function formatSnapshot(f: EraFloorSnapshot): EraSnapshotResult {
	const stat = cloneObj(f.stat);
	return {
		mk: makeEraMk(f.dbId),
		message_id: f.floor,
		is_user: f.isUser,
		stat,
		statWithoutMeta: cloneObj(stat)
	};
}

function resolveFloorByWhere(
	floors: EraFloorSnapshot[],
	where: number | string | { message_id?: number; mk?: string }
): EraFloorSnapshot {
	if (typeof where === 'string') {
		const hit = floors.find((f) => makeEraMk(f.dbId) === where);
		if (!hit) throw new Error('MK 查询暂不支持');
		return hit;
	}
	if (typeof where === 'object' && where !== null) {
		if (where.mk !== undefined) {
			return resolveFloorByWhere(floors, where.mk);
		}
		if (where.message_id !== undefined) {
			return resolveFloorByWhere(floors, where.message_id);
		}
		throw new Error('目标消息不存在');
	}
	if (typeof where === 'number') {
		if (where < 0) {
			const idx = floors.length + where;
			if (idx < 0 || idx >= floors.length) throw new Error('目标消息不存在');
			return floors[idx];
		}
		const hit = floors.find((f) => f.floor === where);
		if (!hit) throw new Error('目标消息不存在');
		return hit;
	}
	throw new Error('目标消息不存在');
}

function opsToCommandText(operations: EraCommitOp | EraCommitOp[]): string {
	const list = Array.isArray(operations) ? operations : operations ? [operations] : [];
	if (list.length === 0) {
		throw new Error('没有要写入的内容');
	}
	const parts: string[] = [];
	for (const op of list) {
		if (!op || typeof op !== 'object') {
			throw new Error('每项写入必须是 { insert } / { edit } / { delete } / { patch } / { call } 之一');
		}
		const keys = Object.keys(op).filter((k) => (op as Record<string, unknown>)[k] !== undefined);
		if (keys.length !== 1) {
			throw new Error('每项写入必须是 { insert } / { edit } / { delete } / { patch } / { call } 之一');
		}
		const key = keys[0];
		if (key === 'call') {
			throw new Error('工具调用暂不支持');
		}
		let tag: string;
		switch (key) {
			case 'insert':
				tag = 'VariableInsert';
				break;
			case 'edit':
				tag = 'VariableEdit';
				break;
			case 'delete':
				tag = 'VariableDelete';
				break;
			case 'patch':
				tag = 'VariablePatch';
				break;
			default:
				throw new Error('每项写入必须是 { insert } / { edit } / { delete } / { patch } / { call } 之一');
		}
		let json: string;
		try {
			json = JSON.stringify((op as Record<string, unknown>)[key]);
		} catch (err) {
			throw new Error(`写入的内容无法转换成 JSON: ${err instanceof Error ? err.message : String(err)}`);
		}
		parts.push(`<${tag}>${json}</${tag}>`);
	}
	return parts.join('\n');
}

export function createEraGlobal(deps: EraDeps): EraGlobal {
	let lastWriteDone: EraWriteDoneDetail | null = null;
	let emittingWriteDone = false;

	const getCurrentVars = () => {
		const floors = deps.getFloors();
		const last = floors.length > 0 ? floors[floors.length - 1] : null;
		const stat = last ? cloneObj(last.stat) : {};
		return { stat, statWithoutMeta: cloneObj(stat) };
	};

	const emitWriteDone = async (opts?: {
		resync?: boolean;
		apiWrite?: boolean;
	}): Promise<EraWriteDoneDetail | null> => {
		if (emittingWriteDone) return null;
		const floors = deps.getFloors();
		const last = floors.length > 0 ? floors[floors.length - 1] : null;
		if (!last) return null;
		const stat = cloneObj(last.stat);
		const detail: EraWriteDoneDetail = {
			mk: makeEraMk(last.dbId),
			message_id: last.floor,
			is_user: last.isUser,
			actions: {
				rollback: false,
				apply: false,
				resync: Boolean(opts?.resync),
				api: false,
				apiWrite: Boolean(opts?.apiWrite),
				editedResync: false,
				swipedRollback: false
			},
			selectedMks: floors.map((f) => makeEraMk(f.dbId)),
			editLogs: {},
			stat,
			statWithoutMeta: cloneObj(stat),
			consecutiveProcessingCount: 1
		};
		lastWriteDone = detail;
		emittingWriteDone = true;
		try {
			await deps.bus.emit('era:writeDone', detail);
		} finally {
			emittingWriteDone = false;
		}
		return detail;
	};

	const replayLastWriteDone = async (): Promise<void> => {
		if (!lastWriteDone || emittingWriteDone) return;
		emittingWriteDone = true;
		try {
			await deps.bus.emit('era:writeDone', lastWriteDone);
		} finally {
			emittingWriteDone = false;
		}
	};

	const applyToLatestAI = async (text: string, options?: EraWriteOptions) => {
		if (options?.atomic !== undefined) {
			deps.recordUnimplemented('Era.commit.atomic');
		}
		if (options?.key !== undefined) {
			deps.recordUnimplemented('Era.commit.key');
		}
		const latestAI = deps.getLatestAIFloor();
		if (!latestAI) {
			throw new Error('没有可以写入的消息');
		}
		if (options?.mk !== undefined || options?.message_id !== undefined) {
			const floors = deps.getFloors();
			const target = resolveFloorByWhere(floors, {
				mk: options.mk,
				message_id: options.message_id
			});
			if (target.dbId !== latestAI.dbId) {
				throw new Error('只能写入最新的 AI 消息');
			}
		}
		await deps.eraApply(latestAI.dbId, text);
		await deps.refreshCache();
		await emitWriteDone({ apiWrite: true });
		const { stat, statWithoutMeta } = getCurrentVars();
		return {
			mk: makeEraMk(latestAI.dbId),
			stat,
			statWithoutMeta
		};
	};

	const stubVoid = (name: string) => () => {
		deps.recordUnimplemented(name);
		return undefined;
	};
	const stubPromiseVoid = (name: string) => async () => {
		deps.recordUnimplemented(name);
		return undefined;
	};
	const stubNull = (name: string) => () => {
		deps.recordUnimplemented(name);
		return null;
	};
	const stubArray = (name: string) => () => {
		deps.recordUnimplemented(name);
		return [];
	};
	const stubPromiseNull = (name: string) => async () => {
		deps.recordUnimplemented(name);
		return null;
	};

	const extra = new Proxy<Record<string, unknown>>(
		{},
		{
			get(_target, prop) {
				if (typeof prop === 'symbol') return undefined;
				return () => {
					deps.recordUnimplemented(`Era.extra.${prop}`);
					return undefined;
				};
			}
		}
	);

	return {
		version: ERA_VERSION,
		features: [...ERA_FEATURES],
		getCurrentVars,
		async getVarsAt(where) {
			const floor = resolveFloorByWhere(deps.getFloors(), where);
			return formatSnapshot(floor);
		},
		async commit(operations, options) {
			const text = opsToCommandText(operations);
			return applyToLatestAI(text, options);
		},
		async applyText(text, options) {
			if (typeof text !== 'string') {
				throw new Error('text 必须是字符串');
			}
			return applyToLatestAI(text, options);
		},
		async sync() {
			await deps.refreshCache();
			await emitWriteDone({ resync: true });
		},
		hasSchema: () => false,
		hasHook: () => false,
		hasTool: () => false,
		hasExprFn: () => false,
		hasEntryFilter: () => false,
		registerSchema: stubVoid('Era.registerSchema'),
		unregisterSchema: stubVoid('Era.unregisterSchema'),
		onBeforeApply: stubVoid('Era.onBeforeApply'),
		onAfterApply: stubVoid('Era.onAfterApply'),
		registerTool: stubVoid('Era.registerTool'),
		registerExprFn: stubVoid('Era.registerExprFn'),
		registerEntryFilter: stubVoid('Era.registerEntryFilter'),
		simulate: stubPromiseNull('Era.simulate'),
		parseCommands: stubArray('Era.parseCommands'),
		setMessageText: stubPromiseVoid('Era.setMessageText'),
		keepMessageKey: stubVoid('Era.keepMessageKey'),
		checkSchema: stubArray('Era.checkSchema'),
		describeSchema: stubNull('Era.describeSchema'),
		extra,
		emitWriteDone,
		replayLastWriteDone
	};
}

export function unregisterEraEventListeners(bus: CompatEventBus): void {
	bus.clearOwner(ERA_EVENT_OWNER);
}

export function registerEraEventListeners(
	bus: CompatEventBus,
	era: EraGlobal,
	deps: EraDeps
): void {
	bus.clearOwner(ERA_EVENT_OWNER);

	const emitQuery = async (queryType: string, request: unknown, result: unknown) => {
		const floors = deps.getFloors();
		await bus.emit('era:queryResult', {
			queryType,
			request,
			result,
			selectedMks: floors.map((f) => makeEraMk(f.dbId)),
			editLogs: {}
		});
	};

	const safeCommit = async (ops: EraCommitOp | EraCommitOp[], options?: EraWriteOptions) => {
		try {
			await era.commit(ops, options);
		} catch (err) {
			console.warn('[Era]', err instanceof Error ? err.message : String(err));
		}
	};

	bus.on(ERA_EVENT_OWNER, 'era:requestWriteDone', () => {
		void era.replayLastWriteDone();
	});
	bus.on(ERA_EVENT_OWNER, 'era:forceSync', () => {
		void era.sync();
	});

	bus.on(ERA_EVENT_OWNER, 'era:getCurrentVars', () => {
		return emitQuery('currentVars', undefined, era.getCurrentVars());
	});
	bus.on(ERA_EVENT_OWNER, 'era:getSnapshotAtMId', (detail: unknown) => {
		const req = detail as { message_id?: number } | undefined;
		try {
			const floor = resolveFloorByWhere(deps.getFloors(), req?.message_id ?? -1);
			return emitQuery('snapshotAtMId', detail, formatSnapshot(floor));
		} catch (err) {
			return emitQuery('snapshotAtMId', detail, {
				error: err instanceof Error ? err.message : String(err)
			});
		}
	});
	bus.on(ERA_EVENT_OWNER, 'era:getSnapshotAtMk', (detail: unknown) => {
		const req = detail as { mk?: string } | undefined;
		try {
			const floor = resolveFloorByWhere(deps.getFloors(), req?.mk ?? '');
			return emitQuery('snapshotAtMk', detail, formatSnapshot(floor));
		} catch (err) {
			return emitQuery('snapshotAtMk', detail, {
				error: err instanceof Error ? err.message : String(err)
			});
		}
	});
	bus.on(ERA_EVENT_OWNER, 'era:getSnapshotsBetweenMIds', (detail: unknown) => {
		const req = detail as { startId?: number; endId?: number } | undefined;
		const floors = deps.getFloors();
		const start = req?.startId ?? 0;
		const end = req?.endId ?? (floors.length > 0 ? floors[floors.length - 1].floor : 0);
		const snaps = floors
			.filter((f) => f.floor >= start && f.floor <= end)
			.map(formatSnapshot);
		return emitQuery('snapshotsBetweenMIds', detail, snaps);
	});

	bus.on(ERA_EVENT_OWNER, 'era:insertByObject', (detail: unknown) => {
		return safeCommit({ insert: detail });
	});
	bus.on(ERA_EVENT_OWNER, 'era:updateByObject', (detail: unknown) => {
		return safeCommit({ edit: detail });
	});
	bus.on(ERA_EVENT_OWNER, 'era:deleteByObject', (detail: unknown) => {
		return safeCommit({ delete: detail });
	});
	bus.on(ERA_EVENT_OWNER, 'era:insertByPath', (detail: unknown) => {
		const d = detail as { path?: string; value?: unknown } | undefined;
		if (!d?.path) return;
		return safeCommit({ insert: setByDotPath({}, d.path, d.value) });
	});
	bus.on(ERA_EVENT_OWNER, 'era:updateByPath', (detail: unknown) => {
		const d = detail as { path?: string; value?: unknown } | undefined;
		if (!d?.path) return;
		return safeCommit({ edit: setByDotPath({}, d.path, d.value) });
	});
	bus.on(ERA_EVENT_OWNER, 'era:deleteByPath', (detail: unknown) => {
		const d = detail as { path?: string } | undefined;
		if (!d?.path) return;
		return safeCommit({ delete: setByDotPath({}, d.path, {}) });
	});
	bus.on(ERA_EVENT_OWNER, 'era:patch', (detail: unknown) => {
		const ops = Array.isArray(detail) ? detail : detail ? [detail] : [];
		return safeCommit({ patch: ops });
	});
	bus.on(ERA_EVENT_OWNER, 'era:commit', (detail: unknown) => {
		const d = detail as { operations?: EraCommitOp | EraCommitOp[] } & EraWriteOptions | undefined;
		if (!d) return;
		const { operations, ...opts } = d;
		return safeCommit(operations ?? [], opts);
	});
}
