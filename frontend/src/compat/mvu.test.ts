/**
 * Tests for the MVU compat layer (parseMessage, command extraction, schema,
 * event lifecycle, and multi-scope MvuData round-trip).
 *
 * Test cases adapted in part from MagicalAstrogy/MagVarUpdate (beta @ d8c59bf, MIT).
 */

import { before, beforeEach, describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { registerHooks } from 'node:module';
import type { ArraySchemaNode, ObjectSchemaNode } from './mvu/types.ts';
import type { MvuData, UpdateContext } from './mvu.ts';

// router.svelte.ts uses Svelte 5 $state runes that Node cannot execute directly.
registerHooks({
	resolve(specifier, context, nextResolve) {
		if (specifier.endsWith('/router.svelte.ts') || specifier === '../router.svelte.ts') {
			return {
				url: 'data:text/javascript,export function navigate() {}; export const currentRoute = { name: "home", params: {} };',
				shortCircuit: true
			};
		}
		return nextResolve(specifier, context);
	}
});

let CompatSyncCache: typeof import('./cache.ts').CompatSyncCache;
let CompatEventBus: typeof import('./events.ts').CompatEventBus;
let cleanUpMetadata: typeof import('./mvu.ts').cleanUpMetadata;
let createEmptyMvuData: typeof import('./mvu.ts').createEmptyMvuData;
let createMvuGlobal: typeof import('./mvu.ts').createMvuGlobal;
let EXTENSIBLE_MARKER: typeof import('./mvu.ts').EXTENSIBLE_MARKER;
let extractCommands: typeof import('./mvu.ts').extractCommands;
let generateSchema: typeof import('./mvu.ts').generateSchema;
let getSchemaForPath: typeof import('./mvu.ts').getSchemaForPath;
let isMvuData: typeof import('./mvu.ts').isMvuData;
let maybeAutoParseMvuMessage: typeof import('./mvu.ts').maybeAutoParseMvuMessage;
let MVU_EVENTS: typeof import('./mvu.ts').MVU_EVENTS;
let MVU_EXPORTED_EVENTS: typeof import('./mvu.ts').MVU_EXPORTED_EVENTS;
let parseCommandValue: typeof import('./mvu.ts').parseCommandValue;
let parseParameters: typeof import('./mvu.ts').parseParameters;
let pathFix: typeof import('./mvu.ts').pathFix;
let registerMvuExportedEventListeners: typeof import('./mvu.ts').registerMvuExportedEventListeners;
let updateVariables: typeof import('./mvu.ts').updateVariables;
let buildIframeSTContext: typeof import('./stContext.ts').buildIframeSTContext;
let createMacroRegistry: typeof import('./stContext.ts').createMacroRegistry;
let evaluateRegisteredMacros: typeof import('./stContext.ts').evaluateRegisteredMacros;
let st_event_types: typeof import('./stContext.ts').st_event_types;

before(async () => {
	const cacheMod = await import('./cache.ts');
	const eventsMod = await import('./events.ts');
	const mvuMod = await import('./mvu.ts');
	const stMod = await import('./stContext.ts');

	CompatSyncCache = cacheMod.CompatSyncCache;
	CompatEventBus = eventsMod.CompatEventBus;
	cleanUpMetadata = mvuMod.cleanUpMetadata;
	createEmptyMvuData = mvuMod.createEmptyMvuData;
	createMvuGlobal = mvuMod.createMvuGlobal;
	EXTENSIBLE_MARKER = mvuMod.EXTENSIBLE_MARKER;
	extractCommands = mvuMod.extractCommands;
	generateSchema = mvuMod.generateSchema;
	getSchemaForPath = mvuMod.getSchemaForPath;
	isMvuData = mvuMod.isMvuData;
	maybeAutoParseMvuMessage = mvuMod.maybeAutoParseMvuMessage;
	MVU_EVENTS = mvuMod.MVU_EVENTS;
	MVU_EXPORTED_EVENTS = mvuMod.MVU_EXPORTED_EVENTS;
	parseCommandValue = mvuMod.parseCommandValue;
	parseParameters = mvuMod.parseParameters;
	pathFix = mvuMod.pathFix;
	registerMvuExportedEventListeners = mvuMod.registerMvuExportedEventListeners;
	updateVariables = mvuMod.updateVariables;
	buildIframeSTContext = stMod.buildIframeSTContext;
	createMacroRegistry = stMod.createMacroRegistry;
	evaluateRegisteredMacros = stMod.evaluateRegisteredMacros;
	st_event_types = stMod.st_event_types;
});

function jsonResponse(body: unknown, status = 200): Response {
	return new Response(JSON.stringify(body), {
		status,
		headers: { 'Content-Type': 'application/json' }
	});
}

function makeCache() {
	const cache = new CompatSyncCache();
	cache.chatId = 1;
	cache.characterId = 10;
	cache.activePresetId = 7;
	cache.characterDetail = { id: 10, name: 'Alice', avatar: '/a.png' } as never;
	cache.variables = {
		global: {},
		character: {},
		chat: {},
		preset: {},
		extensions: {},
		scripts: {}
	};
	cache.floors = [
		{
			dbId: 100,
			message_id: 0,
			name: 'Alice',
			role: 'assistant',
			is_hidden: false,
			message: 'greeting',
			data: {},
			compatVars: {},
			hasStatData: false,
			extra: {},
			swipe_id: 0,
			swipes: ['greeting'],
			swipes_data: [{}],
			swipeTotal: 1,
			siblingIds: [100]
		},
		{
			dbId: 101,
			message_id: 1,
			name: 'System',
			role: 'system',
			is_hidden: false,
			message: 'sys',
			data: {},
			compatVars: {},
			hasStatData: false,
			extra: {},
			swipe_id: 0,
			swipes: ['sys'],
			swipes_data: [{}],
			swipeTotal: 1,
			siblingIds: [101]
		}
	];
	return cache;
}

describe('MVU events constants', () => {
	it('exports the full upstream event set with exact event names', () => {
		assert.deepEqual(MVU_EVENTS, {
			VARIABLE_INITIALIZED: 'mag_variable_initialized',
			VARIABLE_UPDATE_STARTED: 'mag_variable_update_started',
			COMMAND_PARSED: 'mag_command_parsed',
			VARIABLE_UPDATE_ENDED: 'mag_variable_update_ended',
			BEFORE_MESSAGE_UPDATE: 'mag_before_message_update',
			SINGLE_VARIABLE_UPDATED: 'mag_variable_updated'
		});
		assert.deepEqual(MVU_EXPORTED_EVENTS, {
			INVOKE_MVU_PROCESS: 'mag_invoke_mvu',
			UPDATE_VARIABLE: 'mag_update_variable'
		});
	});
});

describe('parseCommandValue & parseParameters & pathFix', () => {
	it('parses primitives, JSON, JSON5, YAML single-quoted strings, and math expressions safely', () => {
		assert.equal(parseCommandValue('true'), true);
		assert.equal(parseCommandValue('false'), false);
		assert.equal(parseCommandValue('null'), null);
		assert.equal(parseCommandValue('undefined'), undefined);
		assert.equal(parseCommandValue('42'), 42);
		assert.equal(parseCommandValue('"09:15"'), '09:15');
		assert.equal(parseCommandValue("'it''s a string'"), "it's a string");
		assert.equal(parseCommandValue("'10 + 2'"), '10 + 2');
		assert.equal(parseCommandValue(String.raw`'C:\Users\name'`), String.raw`C:\Users\name`);
		assert.deepEqual(parseCommandValue('{a: 1, b: "two",}'), { a: 1, b: 'two' });
		assert.deepEqual(parseCommandValue('[1, 2, {nested: "value)}"}]'), [
			1,
			2,
			{ nested: 'value)}' }
		]);
		assert.equal(parseCommandValue('10 + 2'), 12);
		assert.equal(parseCommandValue('Math.floor(3.9) + math.pow(2, 3)'), 11);
		assert.equal(parseCommandValue('sqrt(16)'), 4);
		assert.equal(parseCommandValue('2 ^ 3'), 8);
		assert.equal(parseCommandValue('0.1 + 0.2'), 0.3);
		assert.equal(parseCommandValue('hello_world'), 'hello_world');

		// Safety: assignments or JS expressions must not execute
		const originalRandom = Math.random;
		assert.equal(parseCommandValue('Math.random = 0'), 'Math.random = 0');
		assert.equal(Math.random, originalRandom);
		const marker = '__mvu_test_no_exec__';
		Reflect.deleteProperty(globalThis, marker);
		parseCommandValue(`{value: (globalThis.${marker} = true)}`);
		assert.equal(Reflect.get(globalThis, marker), undefined);
	});

	it('splits parameters respecting quotes and nested brackets/braces/parens', () => {
		assert.deepEqual(parseParameters('"path", "hello, world", "new"'), [
			'"path"',
			'"hello, world"',
			'"new"'
		]);
		assert.deepEqual(parseParameters('"data", [{id: 1, values: [1, 2]}], "next"'), [
			'"data"',
			'[{id: 1, values: [1, 2]}]',
			'"next"'
		]);
	});

	it('fixes quoted dot segments and bracket keys while preserving bare numeric indices', () => {
		assert.equal(pathFix('foo."bar".baz'), 'foo.bar.baz');
		assert.equal(pathFix("root.'字段 名'.子"), 'root["字段 名"].子');
		assert.equal(pathFix('foo[  12  ]'), 'foo[12]');
		assert.equal(pathFix('foo["0"]'), 'foo["0"]');
		assert.equal(pathFix('武器栏["衔尾蛇"]'), '武器栏[衔尾蛇]');
		assert.equal(pathFix('foo[hello world]'), 'foo["hello world"]');
		assert.equal(pathFix('foo[a"b c]'), 'foo["a\\"b c"]');
	});
});

describe('extractCommands', () => {
	it('extracts valid commands, nested literals, and ignores malformed calls', () => {
		const input = `
			_.set('悠纪.想对user说的事', ["设置\\"_.set('inner',null,'x');//fake\\""], []);//真实注释
			_.set('missing_paren'
			_.set('missing_semi', 1, 2)
			_.set('too_few');//bad
			_.add('only_one');//bad
			_.add('hp', -5); // 受伤
			_.assign('inv', 'sword');
			_.insert('arr', 0, 'first');
			_.remove('arr', 'old');
			_.unset('tmp');
			_.delete('obj', 'k');
		`;
		const cmds = extractCommands(input);
		assert.equal(cmds.length, 7);
		assert.deepEqual(
			cmds.map((c) => c.type),
			['set', 'add', 'assign', 'insert', 'remove', 'unset', 'delete']
		);
		assert.equal(cmds[0].reason, '真实注释');
		assert.equal(cmds[1].reason, '受伤');
	});

	it('extracts <JSONPatch> blocks while masking <thinking> and pseudo-tags in strings', () => {
		const msg = [
			'<thinking>示例 <Analysis> 未闭合',
			'<JSONPatch>[{"op":"replace","path":"/时间/分钟","value":99}]</JSONPatch>',
			'</thinking>',
			'<UpdateVariable>',
			'<Analysis>过去了五分钟。</Analysis>',
			'<JSONPatch>[{"op":"replace","path":"/时间/分钟","value":45},{"op":"move","from":"/a","to":"/b"}]</JSONPatch>',
			'</UpdateVariable>'
		].join('\n');
		const cmds = extractCommands(msg);
		assert.equal(cmds.length, 2);
		assert.equal(cmds[0].type, 'set');
		assert.deepEqual(cmds[0].args, ['["时间"]["分钟"]', '45']);
		assert.equal(cmds[0].reason, 'json_patch');
		assert.equal(cmds[1].type, 'move');
		assert.deepEqual(cmds[1].args, ['["a"]', '["b"]']);
	});
});

describe('Mvu.parseMessage', () => {
	let cache: ReturnType<typeof makeCache>;
	let bus: CompatEventBus;
	let mvu: ReturnType<typeof createMvuGlobal>;

	beforeEach(() => {
		cache = makeCache();
		bus = new CompatEventBus();
		mvu = createMvuGlobal(cache, bus, () => undefined, {
			substituteMacros: (s) => s.replace(/\{\{char\}\}/g, 'Alice')
		});
	});

	it('applies set/add/insert/assign/remove/unset/delete and formats display_data & delta_data', async () => {
		const initial: MvuData = {
			initialized_lorebooks: {},
			stat_data: {
				hp: 100,
				location: '图书馆',
				unchanged: 'keep',
				mood: ['平静', '当前情绪'],
				date: '2026-01-01T00:00:00.000Z',
				nested: {
					score: 10,
					note: ''
				},
				items: ['木钥匙'],
				bag: { old: 1, keep: 2 },
				$meta: { extensible: true }
			},
			display_data: {},
			delta_data: {},
			schema: {
				type: 'object',
				extensible: true,
				properties: {
					hp: { type: 'number', required: true },
					location: { type: 'string', required: true },
					unchanged: { type: 'string', required: true },
					mood: { type: 'array', elementType: { type: 'any' }, required: true },
					date: { type: 'string', required: true },
					nested: {
						type: 'object',
						extensible: true,
						properties: {
							score: { type: 'number', required: false },
							note: { type: 'string', required: false }
						},
						required: true
					},
					items: {
						type: 'array',
						extensible: true,
						elementType: { type: 'string' },
						required: true
					},
					bag: {
						type: 'object',
						extensible: true,
						properties: {
							old: { type: 'number', required: false },
							keep: { type: 'number', required: false }
						},
						required: true
					}
				}
			}
		};

		const message = `
<UpdateVariable>
<Analysis>test</Analysis>
_.set('location', '图书馆', '咖啡店');//移动
_.set('mood', '开心');//情绪变化
_.set('nested.note', '来自 {{char}} 的留言');//宏替换
_.add('hp', -15);//受伤
_.add('nested.score', 2.5);//加分
_.add('date', 60 * 1000);//一分钟后
_.assign('items', '银钥匙');//拾取
_.insert('items', 0, '铁钥匙');//插入头部
_.assign('bag', 'newKey', 99);//新键
_.remove('bag', 'old');//移除旧键
_.set('missing.path', 123);//忽略
</UpdateVariable>`;

		const updated = await mvu.parseMessage(message, initial);
		assert.ok(updated);
		// Original input must not be mutated
		assert.equal(initial.stat_data.hp, 100);
		assert.equal(initial.stat_data.location, '图书馆');

		// stat_data
		assert.equal(updated.stat_data.location, '咖啡店');
		assert.deepEqual(updated.stat_data.mood, ['开心', '当前情绪']);
		assert.equal((updated.stat_data.nested as Record<string, unknown>).note, '来自 Alice 的留言');
		assert.equal(updated.stat_data.hp, 85);
		assert.equal((updated.stat_data.nested as Record<string, unknown>).score, 12.5);
		assert.equal(updated.stat_data.date, '2026-01-01T00:01:00.000Z');
		assert.deepEqual(updated.stat_data.items, ['铁钥匙', '木钥匙', '银钥匙']);
		assert.deepEqual(updated.stat_data.bag, { keep: 2, newKey: 99 });

		// display_data keeps unchanged keys and formats changed ones
		assert.equal(updated.display_data?.unchanged, 'keep');
		assert.equal(updated.display_data?.location, '图书馆->咖啡店 (移动)');
		assert.equal(updated.display_data?.mood, '平静->开心 (情绪变化)');
		assert.equal(updated.display_data?.hp, '100->85 (受伤)');

		// delta_data only contains changed keys
		assert.equal(updated.delta_data?.unchanged, undefined);
		assert.equal(updated.delta_data?.location, '图书馆->咖啡店 (移动)');
		assert.equal(updated.delta_data?.hp, '100->85 (受伤)');
		assert.equal(updated.stat_data.$internal, undefined);
	});

	it('handles JSONPatch insert /- tail append, missing leading slash, and dots in keys', async () => {
		const initial = {
			initialized_lorebooks: {},
			stat_data: {
				主角: {
					持有物品: [{ name: '木钥匙' }],
					背包: {}
				}
			},
			schema: {
				type: 'object' as const,
				extensible: true,
				properties: {
					主角: {
						type: 'object' as const,
						extensible: true,
						properties: {
							持有物品: {
								type: 'array' as const,
								extensible: true,
								elementType: { type: 'object' as const, extensible: true, properties: {} }
							},
							背包: { type: 'object' as const, extensible: true, properties: {} }
						}
					}
				}
			}
		};
		const itemName = 'AXMC .338 LM Rifle';
		const msg = `<JsonPatch>${JSON.stringify([
			{ op: 'insert', path: '/主角/持有物品/-', value: { name: '铜钥匙' } },
			{ op: 'insert', path: `主角/背包/${itemName}`, value: 1 }
		])}</JsonPatch>`;

		const res = await mvu.parseMessage(msg, initial);
		assert.ok(res);
		const hero = res.stat_data.主角 as Record<string, unknown>;
		assert.deepEqual(hero.持有物品, [{ name: '木钥匙' }, { name: '铜钥匙' }]);
		assert.deepEqual(hero.背包, { [itemName]: 1 });
	});

	it('handles array element removal via delete path and value match, plus unset', async () => {
		const data: MvuData = {
			initialized_lorebooks: {},
			stat_data: {
				list: ['a', 'b', 'c'],
				temp: 'gone'
			},
			schema: {
				type: 'object',
				extensible: true,
				properties: {
					list: {
						type: 'array',
						extensible: true,
						elementType: { type: 'string' },
						required: true
					},
					temp: { type: 'string', required: false }
				}
			}
		};

		const res = await mvu.parseMessage(
			`_.delete('list[1]'); _.remove('list', 'c'); _.unset('temp');`,
			data
		);
		assert.ok(res);
		assert.deepEqual(res.stat_data.list, ['a']);
		assert.equal('temp' in res.stat_data, false);
	});

	it('enforces schema extensible and required constraints', async () => {
		const locked: MvuData = {
			initialized_lorebooks: {},
			stat_data: {
				hp: 100,
				fixed: { a: 1 },
				tags: ['one']
			},
			schema: {
				type: 'object',
				extensible: false,
				properties: {
					hp: { type: 'number', required: true },
					fixed: {
						type: 'object',
						extensible: false,
						properties: { a: { type: 'number', required: true } },
						required: true
					},
					tags: {
						type: 'array',
						extensible: false,
						elementType: { type: 'string' },
						required: true
					}
				}
			}
		};

		const errors: string[] = [];
		await updateVariables(
			`
			_.assign('fixed', 'b', 2);
			_.assign('fixed', { c: 3 });
			_.assign('tags', 'two');
			_.remove('tags', 'one');
			_.unset('hp');
			`,
			locked,
			{ errors }
		);
		assert.equal(locked.stat_data.hp, 100);
		assert.deepEqual(locked.stat_data.fixed, { a: 1 });
		assert.deepEqual(locked.stat_data.tags, ['one']);
		assert.equal(errors.length, 5);
	});

	it('emits lifecycle events in upstream order and allows listener mutations', async () => {
		const log: string[] = [];
		bus.on('t', MVU_EVENTS.VARIABLE_UPDATE_STARTED, (vars) => {
			log.push('started');
			const v = vars as MvuData;
			assert.ok(v.stat_data.$internal);
		});
		bus.on('t', MVU_EVENTS.COMMAND_PARSED, (_vars, cmds, content) => {
			log.push('command_parsed');
			assert.equal(typeof content, 'string');
			const list = cmds as Array<{
				type: string;
				full_match: string;
				args: string[];
				reason: string;
			}>;
			// Rewrite typo path
			list[0].args[0] = 'hp';
			// Push an extra command
			list.push({
				type: 'add',
				full_match: "_.add('hp', 5);",
				args: ['hp', '5'],
				reason: 'bonus'
			});
		});
		bus.on('t', `${MVU_EVENTS.COMMAND_PARSED}_for_zod`, () => {
			log.push('command_parsed_for_zod');
		});
		bus.on('t', `${MVU_EVENTS.COMMAND_PARSED}_ended_for_zod`, () => {
			log.push('command_parsed_ended_for_zod');
		});
		bus.on('t', MVU_EVENTS.SINGLE_VARIABLE_UPDATED, (_stat, path, oldVal, newVal) => {
			log.push(`single:${String(path)}:${String(oldVal)}->${String(newVal)}`);
		});
		bus.on('t', MVU_EVENTS.VARIABLE_UPDATE_ENDED, (vars, before) => {
			log.push('ended');
			const v = vars as MvuData;
			const b = before as MvuData;
			assert.equal(b.stat_data.hp, 100);
			assert.equal(v.stat_data.hp, 95);
			// Clamp floor to 98
			v.stat_data.hp = 98;
		});
		bus.on('t', `${MVU_EVENTS.VARIABLE_UPDATE_ENDED}_for_zod`, () => {
			log.push('ended_for_zod');
		});

		const start: MvuData = {
			initialized_lorebooks: {},
			stat_data: { hp: 100 },
			schema: { type: 'object', properties: { hp: { type: 'number', required: true } } }
		};
		const result = await mvu.parseMessage("_.set('h-p', 90);", start);
		assert.ok(result);
		assert.equal(result.stat_data.hp, 98);
		assert.equal(result.stat_data.$internal, undefined);
		assert.deepEqual(log, [
			'started',
			'command_parsed',
			'command_parsed_for_zod',
			'command_parsed_ended_for_zod',
			'single:hp:100->90',
			'single:hp:90->95',
			'ended',
			'ended_for_zod'
		]);
	});

	it('returns cloned data when no commands match (upstream parity)', async () => {
		const orig = createEmptyMvuData();
		orig.stat_data = { hp: 50 };
		const res = await mvu.parseMessage('plain story text with no commands', orig);
		assert.ok(res);
		assert.notEqual(res, orig);
		assert.deepEqual(res.stat_data, { hp: 50 });
		assert.deepEqual(res.display_data, { hp: 50 });
		assert.deepEqual(res.delta_data, {});
	});

	it('supports legacy deprecated helpers (setMvuVariable, getMvuVariable, getRecordFromMvuData, isDuringExtraAnalysis)', async () => {
		const data: MvuData = {
			initialized_lorebooks: {},
			stat_data: { hp: 100, vwd: [5, 'desc'] },
			display_data: { hp: '100' },
			delta_data: { hp: '-10' }
		};
		assert.equal(mvu.isDuringExtraAnalysis(), false);
		assert.equal(mvu.getMvuVariable(data, 'vwd'), 5);
		assert.equal(mvu.getMvuVariable(data, 'hp', { category: 'display' }), '100');
		assert.equal(mvu.getMvuVariable(data, 'hp', { category: 'delta' }), '-10');
		assert.equal(mvu.getMvuVariable(data, 'nope', { default_value: 'fb' }), 'fb');
		assert.equal(mvu.getRecordFromMvuData(data, 'stat'), data.stat_data);
		assert.equal(mvu.getRecordFromMvuData(data, 'display'), data.display_data);
		assert.equal(mvu.getRecordFromMvuData(data, 'delta'), data.delta_data);

		const ok = await mvu.setMvuVariable(data, 'hp', 80, { reason: 'hit' });
		assert.equal(ok, true);
		assert.equal(data.stat_data.hp, 80);
	});
});

describe('schema generation and cleanup', () => {
	it('handles $meta, EXTENSIBLE_MARKER, recursiveExtensible, getSchemaForPath, and cleanUpMetadata', () => {
		const sample = {
			root: {
				child: { field: 'value' },
				$meta: { recursiveExtensible: true }
			},
			arr: ['a', EXTENSIBLE_MARKER]
		};
		const schema = generateSchema(sample) as ObjectSchemaNode;
		const rootSchema = schema.properties.root as ObjectSchemaNode;
		const childSchema = rootSchema.properties.child as ObjectSchemaNode;
		const arrSchema = schema.properties.arr as ArraySchemaNode;
		assert.equal(rootSchema.extensible, true);
		assert.equal(childSchema.extensible, true);
		assert.equal(childSchema.properties.field.required, false);
		assert.equal(arrSchema.extensible, true);
		assert.deepEqual(getSchemaForPath(schema, 'arr[0]'), { type: 'string' });

		const dirty = { a: 1, $meta: { extensible: true }, items: ['x', EXTENSIBLE_MARKER] };
		cleanUpMetadata(dirty);
		assert.equal('$meta' in dirty, false);
		assert.deepEqual(dirty.items, ['x']);
		assert.equal(isMvuData({ stat_data: {}, schema }), true);
		assert.equal(isMvuData({ stat_data: {} }), false);
	});
});

describe('getMvuData & replaceMvuData round-trip across scopes', () => {
	it('defaults to chat scope and round-trips full MvuData across all 7 scopes', async () => {
		const cache = makeCache();
		const compatPuts: Array<{ url: string; body: Record<string, unknown> }> = [];
		const statePuts: Array<{ url: string; body: Record<string, unknown> }> = [];
		const varPuts: Array<{ url: string; body: Record<string, unknown> }> = [];

		(globalThis as Record<string, unknown>).fetch = (
			input: RequestInfo | URL,
			init?: RequestInit
		) => {
			const url = String(input);
			if (init?.method === 'PUT' && url.endsWith('/compat-vars')) {
				const body = JSON.parse(String(init.body)) as Record<string, unknown>;
				compatPuts.push({ url, body });
				return jsonResponse(body);
			}
			if (init?.method === 'PUT' && url.endsWith('/state/raw')) {
				const body = JSON.parse(String(init.body)) as Record<string, unknown>;
				statePuts.push({ url, body });
				return jsonResponse({ data: body.data, schema: null });
			}
			if (init?.method === 'PUT' && url.startsWith('/api/variables')) {
				const body = JSON.parse(String(init.body)) as Record<string, unknown>;
				varPuts.push({ url, body });
				return jsonResponse(body);
			}
			return jsonResponse({});
		};

		const bus = new CompatEventBus();
		const mvu = createMvuGlobal(cache, bus, () => undefined, {
			getScriptKey: () => 'my-script'
		});

		const makeFullData = (tag: string): MvuData => ({
			initialized_lorebooks: { [`book_${tag}`]: ['init1'] },
			stat_data: { hp: 88, tag },
			display_data: { hp: '100->88 (hit)', tag },
			delta_data: { hp: '100->88 (hit)' },
			schema: {
				type: 'object',
				extensible: true,
				properties: {
					hp: { type: 'number', required: true },
					tag: { type: 'string', required: false }
				}
			},
			custom_field: { nested: tag }
		});

		// Default scope (omitted options) is 'chat' and replaceMvuData is synchronous void
		const chatData = makeFullData('chat');
		assert.equal(mvu.replaceMvuData(chatData), undefined);
		assert.deepEqual(mvu.getMvuData(), chatData);
		assert.deepEqual(mvu.getMvuData({ type: 'chat' }), chatData);

		// Message scope splits stat_data -> state/raw and extra fields -> compat-vars
		const msgData = makeFullData('message');
		assert.equal(mvu.replaceMvuData(msgData, { type: 'message', message_id: 'latest' }), undefined);
		await cache.flushWrites();
		// 'latest' skips system floor #1 and resolves floor #0 (dbId 100)
		assert.equal(statePuts.length, 1);
		assert.equal(statePuts[0].url, '/api/messages/100/state/raw');
		assert.deepEqual(statePuts[0].body, { data: msgData.stat_data });
		assert.equal(compatPuts.length, 1);
		assert.equal(compatPuts[0].url, '/api/messages/100/compat-vars');
		assert.deepEqual(compatPuts[0].body, {
			initialized_lorebooks: msgData.initialized_lorebooks,
			display_data: msgData.display_data,
			delta_data: msgData.delta_data,
			schema: msgData.schema,
			custom_field: msgData.custom_field
		});
		assert.deepEqual(mvu.getMvuData({ type: 'message', message_id: 0 }), msgData);
		assert.deepEqual(mvu.getMvuData({ type: 'message', message_id: 'latest' }), msgData);

		// Other scopes round-trip inside the same scope variable bucket
		for (const opt of [
			{ type: 'global' as const },
			{ type: 'character' as const },
			{ type: 'preset' as const },
			{ type: 'extension' as const, extension_id: 'ext.one' },
			{ type: 'script' as const }
		]) {
			const data = makeFullData(opt.type);
			assert.equal(mvu.replaceMvuData(data, opt), undefined);
			assert.deepEqual(mvu.getMvuData(opt), data);
		}
		await cache.flushWrites();
		assert.ok(varPuts.some((p) => p.url.includes('scope=global')));
		assert.ok(varPuts.some((p) => p.url.includes('scope=character')));
		assert.ok(varPuts.some((p) => p.url.includes('scope=preset')));
		assert.ok(
			varPuts.some((p) => p.url.includes('scope=extension') && p.url.includes('key=ext.one'))
		);
		assert.ok(
			varPuts.some((p) => p.url.includes('scope=script') && p.url.includes('key=my-script'))
		);

		// Empty / unrelated scope variables do NOT fabricate display_data from stat_data or dump unrelated keys into stat_data
		cache.variables.global = { unrelated: 'stay' };
		const globalRead = mvu.getMvuData({ type: 'global' });
		assert.equal(globalRead.unrelated, 'stay');
		assert.deepEqual(globalRead.stat_data, {});
		assert.deepEqual(globalRead.display_data, {});
		assert.deepEqual(globalRead.delta_data, {});
		assert.deepEqual(globalRead.initialized_lorebooks, {});
		assert.deepEqual(globalRead.schema, { type: 'object', properties: {} });

		// Out-of-range message_id throws
		assert.throws(() => mvu.getMvuData({ type: 'message', message_id: 99 }), /out of range/);
		assert.throws(
			() => mvu.replaceMvuData(makeFullData('bad'), { type: 'message', message_id: 99 }),
			/out of range/
		);
	});
});

describe('Wave 3 MVU contracts: reloadInitVar, invokeExtraModelWithStrategy, exported events, auto-parse', () => {
	it('reloadInitVar deep-fills missing fields without overwriting existing values', async () => {
		const cases: Array<{
			name: string;
			status: number;
			template: unknown;
			initialStat: Record<string, unknown>;
			expectedChanged: boolean;
			expectedStat: Record<string, unknown>;
		}> = [
			{
				name: 'fills missing root and nested fields while preserving existing falsy values',
				status: 200,
				template: {
					schema: {},
					initial: {
						hp: 100,
						gold: 50,
						alive: true,
						note: 'default',
						stats: { str: 10, agi: 8, nested: { a: 1, b: 2 } }
					}
				},
				initialStat: { hp: 0, alive: false, note: '', stats: { str: 15, nested: { a: 9 } } },
				expectedChanged: true,
				expectedStat: {
					hp: 0,
					gold: 50,
					alive: false,
					note: '',
					stats: { str: 15, agi: 8, nested: { a: 9, b: 2 } }
				}
			},
			{
				name: 'returns false when all initial fields already exist',
				status: 200,
				template: { schema: {}, initial: { hp: 100, stats: { str: 10 } } },
				initialStat: { hp: 70, stats: { str: 12 } },
				expectedChanged: false,
				expectedStat: { hp: 70, stats: { str: 12 } }
			},
			{
				name: 'returns false on 404 state-template response',
				status: 404,
				template: { error: 'not found' },
				initialStat: { hp: 10 },
				expectedChanged: false,
				expectedStat: { hp: 10 }
			}
		];

		for (const tc of cases) {
			const cache = makeCache();
			cache.characterId = 42;
			(globalThis as Record<string, unknown>).fetch = (input: RequestInfo | URL) => {
				assert.equal(String(input), '/api/characters/42/state-template');
				return jsonResponse(tc.template, tc.status);
			};

			const mvu = createMvuGlobal(cache, new CompatEventBus(), () => undefined);
			const data = createEmptyMvuData();
			data.stat_data = structuredClone(tc.initialStat);

			const changed = await mvu.reloadInitVar(data);
			assert.equal(changed, tc.expectedChanged, tc.name);
			assert.deepEqual(data.stat_data, tc.expectedStat, tc.name);
		}
	});

	it('invokeExtraModelWithStrategy enforces concurrency lock, retries up to 2 times, and handles abort', async () => {
		const cache = makeCache();
		const bus = new CompatEventBus();
		const lock = { active: false };

		// Retry until validate_result succeeds on attempt 3 (2 retries)
		const calls: Array<{ user_input?: string; preset_name?: string }> = [];
		const responses = ['bad-1', 'bad-2', 'good-3'];
		let idx = 0;
		const mvu = createMvuGlobal(cache, bus, () => undefined, {
			duringExtraAnalysis: lock,
			getBackgroundProfile: () => 'BgProfile',
			runExtraGenerate: async (opts) => {
				assert.equal(mvu.isDuringExtraAnalysis(), true);
				calls.push({ user_input: opts.user_input, preset_name: opts.preset_name });
				return responses[idx++] ?? 'overflow';
			}
		});

		const res = await mvu.invokeExtraModelWithStrategy({
			task: 'TASK',
			user_input: 'INPUT',
			task_suffix: 'SUFFIX',
			validate_result: (s) => s === 'good-3'
		});
		assert.equal(res, 'good-3');
		assert.equal(calls.length, 3);
		assert.equal(calls[0].user_input, 'TASK\n\nINPUT\n\nSUFFIX');
		assert.equal(calls[0].preset_name, 'BgProfile');
		assert.equal(mvu.isDuringExtraAnalysis(), false);

		// Fails and returns null after 3 invalid attempts
		idx = 0;
		let failCount = 0;
		const mvuFail = createMvuGlobal(cache, bus, () => undefined, {
			duringExtraAnalysis: lock,
			runExtraGenerate: async () => {
				failCount += 1;
				return 'still-bad';
			}
		});
		assert.equal(
			await mvuFail.invokeExtraModelWithStrategy({ validate_result: () => false }),
			null
		);
		assert.equal(failCount, 3);
		assert.equal(lock.active, false);

		// Concurrency lock blocks overlapping invocation and returns null immediately
		let releaseFirst!: (v: string) => void;
		let startedCalls = 0;
		const mvuLock = createMvuGlobal(cache, bus, () => undefined, {
			duringExtraAnalysis: lock,
			runExtraGenerate: () => {
				startedCalls += 1;
				return new Promise<string>((resolve) => {
					releaseFirst = resolve;
				});
			}
		});
		const p1 = mvuLock.invokeExtraModelWithStrategy({ user_input: 'first' });
		assert.equal(mvuLock.isDuringExtraAnalysis(), true);
		const p2 = await mvuLock.invokeExtraModelWithStrategy({ user_input: 'second' });
		assert.equal(p2, null);
		assert.equal(startedCalls, 1);
		releaseFirst('done');
		assert.equal(await p1, 'done');
		assert.equal(mvuLock.isDuringExtraAnalysis(), false);

		// AbortError cancels immediately without retrying
		let abortAttempts = 0;
		const mvuAbort = createMvuGlobal(cache, bus, () => undefined, {
			duringExtraAnalysis: lock,
			runExtraGenerate: async () => {
				abortAttempts += 1;
				const err = new Error('aborted');
				err.name = 'AbortError';
				throw err;
			}
		});
		assert.equal(await mvuAbort.invokeExtraModelWithStrategy({ user_input: 'x' }), null);
		assert.equal(abortAttempts, 1);
		assert.equal(lock.active, false);
	});

	it('registerMvuExportedEventListeners handles mag_invoke_mvu, mag_update_variable, and sticky init', async () => {
		const cache = makeCache();
		const bus = new CompatEventBus();
		const mvu = createMvuGlobal(cache, bus, () => undefined);
		const sub = registerMvuExportedEventListeners(bus, cache, { mvu });

		try {
			// Sticky global_Mvu_initialized replays to late listeners
			const initArgs: unknown[] = [];
			bus.once('late-iframe', 'global_Mvu_initialized', (arg) => initArgs.push(arg));
			await Promise.resolve();
			await Promise.resolve();
			assert.equal(initArgs.length, 1);
			assert.equal(initArgs[0], mvu);

			// mag_invoke_mvu clones old_variables and writes result to new_variables
			const oldVars = createEmptyMvuData();
			oldVars.stat_data = { hp: 100 };
			const payload: { old_variables: MvuData; new_variables?: MvuData } = {
				old_variables: oldVars
			};
			await bus.emit(
				MVU_EXPORTED_EVENTS.INVOKE_MVU_PROCESS,
				'<UpdateVariable>_.set("hp", 100, 75);//hit</UpdateVariable>',
				payload
			);
			assert.equal(oldVars.stat_data.hp, 100);
			assert.equal(payload.new_variables?.stat_data.hp, 75);

			// mag_update_variable updates stat_data and emits SINGLE_VARIABLE_UPDATED when is_recursive=true
			const singleEvents: unknown[][] = [];
			bus.on('obs', MVU_EVENTS.SINGLE_VARIABLE_UPDATED, (...args) => singleEvents.push(args));
			const stat: Record<string, unknown> = { gold: 10 };
			await bus.emit(MVU_EXPORTED_EVENTS.UPDATE_VARIABLE, stat, 'gold', 25, 'loot', false);
			assert.equal(stat.gold, 25);
			assert.equal(singleEvents.length, 0);
			await bus.emit(MVU_EXPORTED_EVENTS.UPDATE_VARIABLE, stat, 'gold', 40, 'quest', true);
			assert.equal(stat.gold, 40);
			assert.equal(singleEvents.length, 1);
		} finally {
			sub.stop();
		}
	});

	it('maybeAutoParseMvuMessage handles pending commit, content mutation, 409 conflict, and non-pending skip', async () => {
		const cases = [
			{
				name: 'commits pending message using parentMvuData and BEFORE_MESSAGE_UPDATE content',
				extra: { mvu: { status: 'pending', content_hash: 'hash-1' } },
				commitStatus: 200,
				modifyContent: (ctx: UpdateContext) => {
					ctx.message_content = 'cleaned reply';
				},
				expectedResult: true,
				expectedCommitCalls: 1,
				expectedStateCallbacks: 1,
				expectedFloorHp: 80,
				expectedFloorMessage: 'cleaned reply',
				expectedFloorStatus: 'applied'
			},
			{
				name: 'silently skips when server returns 409 Conflict',
				extra: { mvu: { status: 'pending', content_hash: 'hash-stale' } },
				commitStatus: 409,
				modifyContent: undefined,
				expectedResult: false,
				expectedCommitCalls: 1,
				expectedStateCallbacks: 0,
				expectedFloorHp: 100,
				expectedFloorMessage: 'hello',
				expectedFloorStatus: undefined
			},
			{
				name: 'ignores non-pending messages without calling API',
				extra: { mvu: { status: 'applied', content_hash: 'hash-1' } },
				commitStatus: 200,
				modifyContent: undefined,
				expectedResult: false,
				expectedCommitCalls: 0,
				expectedStateCallbacks: 0,
				expectedFloorHp: 100,
				expectedFloorMessage: 'hello',
				expectedFloorStatus: undefined
			},
			{
				name: 'ignores pending messages missing content_hash',
				extra: { mvu: { status: 'pending' } },
				commitStatus: 200,
				modifyContent: undefined,
				expectedResult: false,
				expectedCommitCalls: 0,
				expectedStateCallbacks: 0,
				expectedFloorHp: 100,
				expectedFloorMessage: 'hello',
				expectedFloorStatus: undefined
			}
		];

		for (const tc of cases) {
			const cache = makeCache();
			cache.floors[0].message = 'hello';
			cache.floors[0].data = { stat_data: { hp: 100 } };
			const bus = new CompatEventBus();
			const commitBodies: Array<{ url: string; body: Record<string, unknown> }> = [];
			let stateChangedCalls = 0;
			let onCommittedCalls = 0;
			cache.onStateChanged = () => {
				stateChangedCalls += 1;
			};

			if (tc.modifyContent) {
				bus.on('mod', MVU_EVENTS.BEFORE_MESSAGE_UPDATE, (ctx) => {
					tc.modifyContent!(ctx as UpdateContext);
				});
			}

			(globalThis as Record<string, unknown>).fetch = (
				input: RequestInfo | URL,
				init?: RequestInit
			) => {
				const url = String(input);
				if (url.endsWith('/mvu-commit') && init?.method === 'POST') {
					commitBodies.push({
						url,
						body: JSON.parse(String(init.body)) as Record<string, unknown>
					});
					if (tc.commitStatus === 409) {
						return jsonResponse({ code: 'conflict', error: 'already applied' }, 409);
					}
					return jsonResponse({ ok: true, state_snapshot_id: 77 }, 200);
				}
				return jsonResponse({});
			};

			const parent = createEmptyMvuData();
			parent.stat_data = { hp: 100 };

			const ok = await maybeAutoParseMvuMessage({
				bus,
				cache,
				floor: 0,
				messageDbId: 100,
				messageContent: 'Story\n<UpdateVariable>_.set("hp", 100, 80);//damage</UpdateVariable>',
				extra: tc.extra,
				parentMvuData: parent,
				onCommitted: () => {
					onCommittedCalls += 1;
				}
			});

			assert.equal(ok, tc.expectedResult, tc.name);
			assert.equal(commitBodies.length, tc.expectedCommitCalls, tc.name);
			assert.equal(stateChangedCalls, tc.expectedStateCallbacks, tc.name);
			assert.equal(onCommittedCalls, tc.expectedResult ? 1 : 0, tc.name);
			assert.equal(
				(cache.floors[0].data.stat_data as Record<string, unknown>).hp,
				tc.expectedFloorHp,
				tc.name
			);
			assert.equal(cache.floors[0].message, tc.expectedFloorMessage, tc.name);

			if (tc.expectedCommitCalls === 1 && tc.commitStatus === 200) {
				assert.equal(commitBodies[0].url, '/api/messages/100/mvu-commit');
				assert.deepEqual(commitBodies[0].body, {
					expected_hash: 'hash-1',
					data: { hp: 80 },
					compat_vars: {
						initialized_lorebooks: {},
						schema: {
							type: 'object',
							properties: { hp: { type: 'number', required: true } },
							extensible: false,
							recursiveExtensible: false
						},
						display_data: { hp: '100->80 (damage</UpdateVariable>)' },
						delta_data: { hp: '100->80 (damage</UpdateVariable>)' }
					},
					content: 'cleaned reply'
				});
				assert.equal(
					(cache.floors[0].extra.mvu as Record<string, unknown>).status,
					tc.expectedFloorStatus,
					tc.name
				);
			}
		}
	});

	it('maybeAutoParseMvuMessage sends display_data, delta_data, initialized_lorebooks, schema, and extra keys in compat_vars', async () => {
		const cache = makeCache();
		cache.floors[0].message = 'hello';
		cache.floors[0].data = { stat_data: { hp: 100 } };
		const bus = new CompatEventBus();
		const commitBodies: Array<Record<string, unknown>> = [];

		(globalThis as Record<string, unknown>).fetch = (
			input: RequestInfo | URL,
			init?: RequestInit
		) => {
			const url = String(input);
			if (url.endsWith('/mvu-commit') && init?.method === 'POST') {
				commitBodies.push(JSON.parse(String(init.body)) as Record<string, unknown>);
				return jsonResponse({ ok: true, state_snapshot_id: 99 }, 200);
			}
			return jsonResponse({});
		};

		const parent = {
			...createEmptyMvuData(),
			stat_data: { hp: 100 },
			display_data: { hp: '100/100' },
			delta_data: { note: 'prev' },
			initialized_lorebooks: { main: ['entry1'] },
			schema: { type: 'object' },
			custom_extra: { tag: 'keep-me' }
		} as unknown as ReturnType<typeof createEmptyMvuData>;

		const ok = await maybeAutoParseMvuMessage({
			bus,
			cache,
			floor: 0,
			messageDbId: 100,
			messageContent: 'Story\n<UpdateVariable>\n_.set("hp", 100, 75);//hit\n</UpdateVariable>',
			extra: { mvu: { status: 'pending', content_hash: 'hash-compat' } },
			parentMvuData: parent
		});

		assert.equal(ok, true);
		assert.equal(commitBodies.length, 1);
		assert.deepEqual(commitBodies[0].data, { hp: 75 });
		assert.deepEqual(commitBodies[0].compat_vars, {
			initialized_lorebooks: { main: ['entry1'] },
			schema: {
				type: 'object',
				properties: { hp: { type: 'number', required: true } },
				extensible: false,
				recursiveExtensible: false
			},
			display_data: { hp: '100->75 (hit)' },
			delta_data: { hp: '100->75 (hit)' },
			custom_extra: { tag: 'keep-me' }
		});
		assert.deepEqual(cache.floors[0].compatVars, commitBodies[0].compat_vars);
	});
});

describe('stContext contracts: st_event_types, variables, macros.registry, buildIframeSTContext', () => {
	it('exposes exact ST event constants and working local/global variables and macro registry', async () => {
		assert.equal(st_event_types.APP_INITIALIZED, 'app_initialized');
		assert.equal(st_event_types.CHAT_LOADED, 'chatLoaded');
		assert.equal(st_event_types.CHARACTER_DELETED, 'characterDeleted');
		assert.equal(st_event_types.CHARACTER_MANAGEMENT_DROPDOWN, 'charManagementDropdown');
		assert.equal(st_event_types.GENERATE_BEFORE_COMBINE_PROMPTS, 'generate_before_combine_prompts');
		assert.equal(st_event_types.GENERATE_AFTER_COMBINE_PROMPTS, 'generate_after_combine_prompts');
		assert.equal(st_event_types.GENERATE_AFTER_DATA, 'generate_after_data');
		assert.equal(st_event_types.CHAT_COMPLETION_PROMPT_READY, 'chat_completion_prompt_ready');
		assert.equal(st_event_types.WORLDINFO_SCAN_DONE, 'worldinfo_scan_done');
		assert.equal(st_event_types.PRESET_CHANGED, 'preset_changed');

		const cache = makeCache();
		const puts: string[] = [];
		(globalThis as Record<string, unknown>).fetch = (input: RequestInfo | URL) => {
			puts.push(String(input));
			return jsonResponse({});
		};

		const registry = createMacroRegistry(() => 'TestCard');
		const bus = new CompatEventBus();
		const ctx = buildIframeSTContext({
			cache,
			macros: registry,
			substituteParams: (t) => evaluateRegisteredMacros(t, registry),
			executeSlashCommandsWithOptions: async (cmd) => ({
				interrupt: false,
				pipe: `ran:${cmd}`,
				isBreak: false,
				isAborted: false,
				isQuietlyAborted: false,
				abortReason: '',
				isError: false,
				errorMessage: ''
			}),
			eventSource: {
				on: (ev, fn) => bus.on('ctx', ev, fn),
				once: (ev, fn) => bus.once('ctx', ev, fn),
				off: (ev, fn) => bus.remove('ctx', ev, fn),
				removeListener: (ev, fn) => bus.remove('ctx', ev, fn),
				emit: (ev, ...args) => bus.emit(ev, ...args),
				emitAndWait: (ev, ...args) => bus.emitSync(ev, ...args)
			}
		});

		// local variables CRUD
		assert.equal(ctx.variables.local.has('gold'), false);
		ctx.variables.local.set('gold', 10);
		assert.equal(ctx.variables.local.has('gold'), true);
		assert.equal(ctx.variables.local.get('gold'), 10);
		assert.equal(ctx.variables.local.add('gold', 5), 15);
		assert.equal(ctx.variables.local.inc('gold'), 16);
		assert.equal(ctx.variables.local.dec('gold'), 15);
		assert.equal(ctx.variables.local.del('gold'), true);
		assert.equal(ctx.variables.local.has('gold'), false);
		assert.equal(ctx.variables.local.del('gold'), false);

		// global variables CRUD
		ctx.variables.global.set('theme', 'dark');
		assert.equal(ctx.variables.global.get('theme'), 'dark');
		assert.equal(ctx.variables.global.add('theme', '-mode'), 'dark-mode');
		assert.equal(ctx.variables.global.has('theme'), true);
		assert.equal(ctx.variables.global.del('theme'), true);

		// macros registry + alias + evaluation
		ctx.macros.register('greet', (who = 'world') => `hi ${who}`);
		ctx.macros.registerAlias('hello', 'greet');
		ctx.macros.register('staticTag', 'TAG');
		assert.equal(
			evaluateRegisteredMacros(
				'{{greet::Alice}} / {{HELLO::Bob}} / {{staticTag}} / {{char}}',
				registry
			),
			'hi Alice / hi Bob / TAG / {{char}}'
		);
		assert.equal(ctx.macros.unregister('greet'), true);
		assert.equal(
			evaluateRegisteredMacros('{{greet::Alice}} {{hello::Bob}}', registry),
			'{{greet::Alice}} {{hello::Bob}}'
		);

		// slash command passthrough
		const slashRes = await ctx.executeSlashCommandsWithOptions('/echo hi');
		assert.equal(slashRes.pipe, 'ran:/echo hi');
		assert.equal(ctx.eventTypes, st_event_types);

		await cache.flushWrites();
		assert.ok(puts.some((u) => u.includes('scope=chat')));
		assert.ok(puts.some((u) => u.includes('scope=global')));
	});
});
