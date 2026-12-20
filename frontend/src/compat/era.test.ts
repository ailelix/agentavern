import assert from 'node:assert/strict';
import test from 'node:test';
import { CompatEventBus } from './events.ts';
import {
	createEraGlobal,
	makeEraMk,
	registerEraEventListeners,
	type EraDeps,
	type EraFloorSnapshot
} from './era.ts';

function makeHarness() {
	const bus = new CompatEventBus();
	const applied: Array<{ msgId: number; text: string }> = [];
	const unimplemented: string[] = [];
	let refreshes = 0;

	let floors: EraFloorSnapshot[] = [
		{ floor: 0, dbId: 101, isUser: false, stat: { player: { hp: 100, gold: 10 } } },
		{ floor: 1, dbId: 102, isUser: true, stat: { player: { hp: 100, gold: 10 } } },
		{ floor: 2, dbId: 103, isUser: false, stat: { player: { hp: 80, gold: 25 } } }
	];

	const deps: EraDeps = {
		getFloors: () => floors,
		getLatestAIFloor: () => {
			for (let i = floors.length - 1; i >= 0; i--) {
				if (!floors[i].isUser) return floors[i];
			}
			return null;
		},
		eraApply: async (msgId, text) => {
			applied.push({ msgId, text });
			return { data: { player: { hp: 50, gold: 25 } }, issues: [] };
		},
		refreshCache: async () => {
			refreshes++;
			floors = floors.map((f, i) =>
				i === floors.length - 1 ? { ...f, stat: { player: { hp: 50, gold: 25 } } } : f
			);
		},
		bus,
		recordUnimplemented: (apiName) => {
			unimplemented.push(apiName);
		}
	};

	const era = createEraGlobal(deps);
	registerEraEventListeners(bus, era, deps);

	return { bus, era, deps, applied, unimplemented, getRefreshes: () => refreshes };
}

test('Era.getCurrentVars returns latest floor stat', () => {
	const h = makeHarness();
	const cur = h.era.getCurrentVars();
	assert.deepEqual(cur.stat, { player: { hp: 80, gold: 25 } });
	assert.deepEqual(cur.statWithoutMeta, { player: { hp: 80, gold: 25 } });
});

test('Era.getVarsAt(0) returns floor 0 snapshot and getVarsAt(-1) returns latest', async () => {
	const h = makeHarness();
	const f0 = await h.era.getVarsAt(0);
	assert.equal(f0.message_id, 0);
	assert.equal(f0.mk, makeEraMk(101));
	assert.deepEqual(f0.stat, { player: { hp: 100, gold: 10 } });

	const last = await h.era.getVarsAt(-1);
	assert.equal(last.message_id, 2);
	assert.deepEqual(last.stat, { player: { hp: 80, gold: 25 } });

	const byMk = await h.era.getVarsAt(makeEraMk(101));
	assert.equal(byMk.message_id, 0);

	await assert.rejects(() => h.era.getVarsAt('era_mk_unknown_xyz'), /MK 查询暂不支持/);
});

test('Era.commit sends <VariableEdit>, emits exactly one era:writeDone with apiWrite=true', async () => {
	const h = makeHarness();
	const events: Array<Record<string, unknown>> = [];
	h.bus.on('test', 'era:writeDone', (detail) => {
		events.push(detail as Record<string, unknown>);
	});

	const res = await h.era.commit([{ edit: { player: { hp: 50 } } }]);
	assert.equal(h.applied.length, 1);
	assert.equal(h.applied[0].msgId, 103);
	assert.equal(h.applied[0].text, '<VariableEdit>{"player":{"hp":50}}</VariableEdit>');
	assert.equal(res.mk, makeEraMk(103));
	assert.deepEqual(res.stat, { player: { hp: 50, gold: 25 } });
	assert.deepEqual(res.statWithoutMeta, { player: { hp: 50, gold: 25 } });

	assert.equal(events.length, 1);
	const actions = events[0].actions as Record<string, boolean>;
	assert.equal(actions.apiWrite, true);
	assert.equal(h.getRefreshes(), 1);
});

test('era:writeDone listener re-emitting write event does not infinitely loop', async () => {
	const h = makeHarness();
	let writeDoneCount = 0;
	let reEmitted = false;
	h.bus.on('test', 'era:writeDone', () => {
		writeDoneCount++;
		if (!reEmitted) {
			reEmitted = true;
			void h.bus.emit('era:updateByPath', { path: 'player.hp', value: 40 });
		}
	});
	await h.era.commit([{ edit: { player: { hp: 50 } } }]);
	assert.equal(writeDoneCount, 1);
});

test('era:updateByPath translates dot path to <VariableEdit>', async () => {
	const h = makeHarness();
	await h.bus.emit('era:updateByPath', { path: 'player.hp', value: 40 });
	assert.equal(h.applied.length, 1);
	assert.equal(h.applied[0].text, '<VariableEdit>{"player":{"hp":40}}</VariableEdit>');
});

test('Era.commit rejects empty ops, call ops, and non-latest target', async () => {
	const h = makeHarness();
	await assert.rejects(() => h.era.commit([]), /没有要写入的内容/);
	await assert.rejects(
		() => h.era.commit([{ call: { name: 'atk', args: {} } }]),
		/工具调用暂不支持/
	);
	await assert.rejects(
		() => h.era.commit([{ edit: { player: { hp: 1 } } }], { message_id: 0 }),
		/只能写入最新的 AI 消息/
	);
});

test('era:requestWriteDone replays last writeDone detail', async () => {
	const h = makeHarness();
	const events: unknown[] = [];
	h.bus.on('test', 'era:writeDone', (d) => events.push(d));
	await h.era.commit([{ edit: { player: { hp: 50 } } }]);
	assert.equal(events.length, 1);
	await h.bus.emit('era:requestWriteDone');
	assert.equal(events.length, 2);
	assert.deepEqual(events[1], events[0]);
});

test('unimplemented Era methods do not throw and record compat log', async () => {
	const h = makeHarness();
	h.era.registerSchema({});
	h.era.onBeforeApply('id', () => {});
	assert.equal(h.era.hasSchema(), false);
	assert.equal(h.era.hasHook('id'), false);
	assert.equal(h.era.hasTool('t'), false);
	assert.equal(h.era.hasExprFn('f'), false);
	assert.equal(h.era.hasEntryFilter('e'), false);
	await h.era.simulate('text');
	assert.ok(h.unimplemented.includes('Era.registerSchema'));
	assert.ok(h.unimplemented.includes('Era.onBeforeApply'));
	assert.ok(h.unimplemented.includes('Era.simulate'));
});

test('era query events emit era:queryResult', async () => {
	const h = makeHarness();
	const results: Array<Record<string, unknown>> = [];
	h.bus.on('test', 'era:queryResult', (d) => results.push(d as Record<string, unknown>));

	await h.bus.emit('era:getCurrentVars');
	await h.bus.emit('era:getSnapshotAtMId', { message_id: 0 });
	await h.bus.emit('era:getSnapshotAtMk', { mk: makeEraMk(101) });
	await h.bus.emit('era:getSnapshotsBetweenMIds', { startId: 0, endId: 2 });

	assert.equal(results.length, 4);
	assert.equal((results[1].result as Record<string, unknown>).message_id, 0);
	assert.equal((results[2].result as Record<string, unknown>).message_id, 0);
	assert.equal((results[3].result as unknown[]).length, 3);
});
