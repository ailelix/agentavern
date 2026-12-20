import { before, beforeEach, describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { registerHooks } from 'node:module';
import { compatReport } from '../lib/compatReport.ts';
import type { CompatBootstrapData, RegexScript } from '../lib/types.ts';
import type { CachedFloor } from './cache.ts';
import { tavern_events } from './events.ts';
import type { ScriptButton, ThResourceDeps } from './types.ts';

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

interface RecordedFetch {
	url: string;
	method: string;
	body: unknown;
}

type FetchHandler = (url: string, init?: RequestInit) => Promise<Response> | Response;

let fetchHandler: FetchHandler = () => jsonResponse({});
let recordedFetches: RecordedFetch[] = [];

let createThMiscApis: typeof import('./thMisc.ts').createThMiscApis;
let toTavernRegex: typeof import('./thMisc.ts').toTavernRegex;
let fromTavernRegex: typeof import('./thMisc.ts').fromTavernRegex;
let parseRawChatMessages: typeof import('./thMisc.ts').parseRawChatMessages;
let wrapElementLike: typeof import('./thMisc.ts').wrapElementLike;

function jsonResponse(body: unknown, status = 200): Response {
	return new Response(JSON.stringify(body), {
		status,
		headers: { 'Content-Type': 'application/json' }
	});
}

async function flushAsync(turns = 6): Promise<void> {
	for (let i = 0; i < turns; i++) {
		await new Promise((resolve) => setImmediate(resolve));
	}
}

function makeRegex(overrides: Partial<RegexScript> = {}): RegexScript {
	return {
		id: 1,
		scope: 'global',
		owner_id: 0,
		name: 'rule',
		find_regex: '/foo/g',
		replace_string: 'bar',
		trim_strings: [],
		placement: [2],
		display_only: false,
		prompt_only: false,
		min_depth: null,
		max_depth: null,
		disabled: false,
		run_on_edit: false,
		substitute_regex: 0,
		order: 0,
		...overrides
	};
}

function makeBootstrap(overrides: Partial<CompatBootstrapData> = {}): CompatBootstrapData {
	return {
		personas: [{ id: 1, name: 'Bob', description: '', avatar_url: '' }],
		current_persona_id: 1,
		presets: [
			{ id: 100, name: 'DefaultPreset', kind: 'writing', builtin: false, has_raw: true },
			{ id: 101, name: 'AltPreset', kind: 'writing', builtin: false, has_raw: true }
		],
		in_use_preset_id: 100,
		in_use_preset_raw: {},
		writing_presets_raw: {},
		profiles: ['Main'],
		background_profile: '',
		characters: [
			{ id: 10, name: 'Alice', avatar: '' },
			{ id: 11, name: 'Carol', avatar: '' }
		],
		script_trees: {
			character: [
				{
					id: 1,
					character_id: 10,
					name: 'CharScript',
					content: 'console.log(1)',
					enabled: true,
					buttons: [{ name: 'Run', visible: true }],
					is_mvu_bundle: false,
					is_mvu_zod: false,
					is_era_bundle: false
				}
			],
			preset: [
				{
					key: 'preset-100-0',
					name: 'PresetScript',
					content: 'console.log(2)',
					enabled: true,
					buttons: []
				}
			]
		},
		...overrides
	};
}

function makeFloor(overrides: Partial<CachedFloor> = {}): CachedFloor {
	return {
		message_id: 0,
		dbId: 1000,
		name: 'Alice',
		role: 'assistant',
		is_hidden: false,
		message: 'hello',
		data: {},
		extra: {},
		swipeTotal: 1,
		siblingIds: [1000],
		...overrides
	};
}

function createHarness() {
	let bootstrap = makeBootstrap();
	let regexes: { global: RegexScript[]; character: RegexScript[]; preset: RegexScript[] } = {
		global: [],
		character: [],
		preset: []
	};
	let floors: CachedFloor[] = [
		makeFloor({ message_id: 0, dbId: 101, role: 'user', name: 'Bob' }),
		makeFloor({ message_id: 1, dbId: 102, role: 'assistant', name: 'Alice' })
	];
	let buttonsAll: Array<{ scriptId: string; buttons: ScriptButton[] }> = [];
	const events: Array<{ event: string; args: unknown[] }> = [];
	const refreshedMessages: number[] = [];
	const macroRegistered: Array<{ regex: RegExp; replace: unknown }> = [];
	const macroUnregistered: RegExp[] = [];
	const setRegexCalls: Array<{ scope: string; list: RegexScript[] }> = [];
	let bootstrapRefreshes = 0;
	let chatListChanges = 0;
	let elementLookup: (messageId: number) => HTMLElement | null = () => null;

	const deps: ThResourceDeps = {
		getCardName: () => 'TestCard',
		getChatId: () => 55,
		getCharacterId: () => 10,
		getActivePresetId: () => 100,
		getBootstrap: () => bootstrap,
		refreshBootstrap: async () => {
			bootstrapRefreshes += 1;
		},
		getFloors: () => floors,
		getRegexes: () => regexes,
		setRegexesCache: (scope, list) => {
			setRegexCalls.push({ scope, list });
			regexes[scope] = list;
		},
		getWorldbookOps: () => ({
			createWorldbook: async () => true,
			deleteWorldbook: async () => true,
			getCharWorldbookNames: () => ({ primary: null, additional: [] }),
			rebindChatWorldbook: async () => {}
		}),
		getScriptButtonsAll: () => buttonsAll,
		formatDisplayText: (raw, opts) => `<div data-role="${opts.role}" data-depth="${opts.depth}">${raw}</div>`,
		applyTavernRegex: (text) => text,
		retrieveMessageElement: (messageId) => elementLookup(messageId),
		refreshMessageView: async (messageId) => {
			refreshedMessages.push(messageId);
		},
		emitEvent: async (event, ...args) => {
			events.push({ event, args });
		},
		emitStickyEvent: async (event, ...args) => {
			events.push({ event, args });
		},
		registerMacroLikeEntry: (regex, replace) => {
			macroRegistered.push({ regex, replace });
		},
		unregisterMacroLikeEntry: (regex) => {
			macroUnregistered.push(regex);
		},
		onChatListChanged: async () => {
			chatListChanges += 1;
		}
	};

	const apis = createThMiscApis(deps);
	return {
		apis,
		deps,
		state: {
			get bootstrap() {
				return bootstrap;
			},
			set bootstrap(v: CompatBootstrapData) {
				bootstrap = v;
			},
			get regexes() {
				return regexes;
			},
			set regexes(v: { global: RegexScript[]; character: RegexScript[]; preset: RegexScript[] }) {
				regexes = v;
			},
			get floors() {
				return floors;
			},
			set floors(v: CachedFloor[]) {
				floors = v;
			},
			get buttonsAll() {
				return buttonsAll;
			},
			set buttonsAll(v: Array<{ scriptId: string; buttons: ScriptButton[] }>) {
				buttonsAll = v;
			},
			setElementLookup(fn: (messageId: number) => HTMLElement | null) {
				elementLookup = fn;
			},
			events,
			refreshedMessages,
			macroRegistered,
			macroUnregistered,
			setRegexCalls,
			get bootstrapRefreshes() {
				return bootstrapRefreshes;
			},
			get chatListChanges() {
				return chatListChanges;
			}
		}
	};
}

before(async () => {
	globalThis.fetch = (async (input: string | URL | Request, init?: RequestInit) => {
		const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
		const method = init?.method ?? 'GET';
		recordedFetches.push({ url, method, body: init?.body });
		return fetchHandler(url, init);
	}) as typeof fetch;

	const mod = await import('./thMisc.ts');
	createThMiscApis = mod.createThMiscApis;
	toTavernRegex = mod.toTavernRegex;
	fromTavernRegex = mod.fromTavernRegex;
	parseRawChatMessages = mod.parseRawChatMessages;
	wrapElementLike = mod.wrapElementLike;
});

beforeEach(() => {
	recordedFetches = [];
	fetchHandler = () => jsonResponse({});
	compatReport.reset();
	delete (globalThis as Record<string, unknown>).window;
});

describe('thMisc sync vs async contract table (all 21 APIs)', () => {
	it('enforces exact sync/async return types across all 21 APIs', async () => {
		const h = createHarness();
		fetchHandler = (url, init) => {
			if (url.startsWith('/api/regex') && init?.method === 'PUT') return jsonResponse([]);
			if (url.startsWith('/api/regex')) return jsonResponse([]);
			if (url.includes('/messages/rotate')) return jsonResponse({ ok: true, current_leaf_id: 102 });
			if (url.includes('/chats?')) return jsonResponse([]);
			if (url.endsWith('/chats')) return jsonResponse([{ id: 1, title: 'Chat1', updated_at: '', floor_count: 1 }]);
			if (url.includes('/api/chats/1')) return jsonResponse({ id: 1, messages: [] });
			if (url === '/api/import') return jsonResponse({ kind: 'card', id: 1, report: {} });
			if (url.includes('/scripts')) return jsonResponse([]);
			return jsonResponse({});
		};

		const table: Array<{ name: keyof typeof h.apis; isAsync: boolean; invoke: () => unknown }> = [
			{
				name: 'formatAsTavernRegexedString',
				isAsync: false,
				invoke: () => h.apis.formatAsTavernRegexedString('hi', 'ai_output', 'display')
			},
			{
				name: 'replaceTavernRegexes',
				isAsync: true,
				invoke: () => h.apis.replaceTavernRegexes([], { type: 'global' })
			},
			{
				name: 'updateTavernRegexesWith',
				isAsync: true,
				invoke: () => h.apis.updateTavernRegexesWith((cur) => cur, { type: 'global' })
			},
			{
				name: 'rotateChatMessages',
				isAsync: true,
				invoke: () => h.apis.rotateChatMessages(0, 1, 2)
			},
			{
				name: 'retrieveDisplayedMessage',
				isAsync: false,
				invoke: () => h.apis.retrieveDisplayedMessage(0)
			},
			{
				name: 'formatAsDisplayedMessage',
				isAsync: false,
				invoke: () => h.apis.formatAsDisplayedMessage('hi')
			},
			{
				name: 'refreshOneMessage',
				isAsync: true,
				invoke: () => h.apis.refreshOneMessage(0)
			},
			{
				name: 'getChatHistoryBrief',
				isAsync: true,
				invoke: () => h.apis.getChatHistoryBrief()
			},
			{
				name: 'getChatHistoryDetail',
				isAsync: true,
				invoke: () => h.apis.getChatHistoryDetail(1)
			},
			{
				name: 'importRawCharacter',
				isAsync: true,
				invoke: () => h.apis.importRawCharacter('c.json', '{}')
			},
			{
				name: 'importRawPreset',
				isAsync: true,
				invoke: () => h.apis.importRawPreset('p.json', '{}')
			},
			{
				name: 'importRawWorldbook',
				isAsync: true,
				invoke: () => h.apis.importRawWorldbook('w.json', '{}')
			},
			{
				name: 'importRawChat',
				isAsync: true,
				invoke: () => h.apis.importRawChat('chat.jsonl', '')
			},
			{
				name: 'importRawTavernRegex',
				isAsync: false,
				invoke: () => h.apis.importRawTavernRegex('r.json', 'bad')
			},
			{
				name: 'getAllEnabledScriptButtons',
				isAsync: false,
				invoke: () => h.apis.getAllEnabledScriptButtons()
			},
			{
				name: 'getScriptTrees',
				isAsync: false,
				invoke: () => h.apis.getScriptTrees()
			},
			{
				name: 'replaceScriptTrees',
				isAsync: false,
				invoke: () => h.apis.replaceScriptTrees([])
			},
			{
				name: 'updateScriptTreesWith',
				isAsync: true,
				invoke: () => h.apis.updateScriptTreesWith((cur) => cur)
			},
			{
				name: 'registerMacroLike',
				isAsync: false,
				invoke: () => h.apis.registerMacroLike(/{{x}}/g, 'y')
			},
			{
				name: 'unregisterMacroLike',
				isAsync: false,
				invoke: () => h.apis.unregisterMacroLike(/{{x}}/g)
			},
			{
				name: 'registerVariableSchema',
				isAsync: false,
				invoke: () => h.apis.registerVariableSchema({ type: 'object' })
			}
		];

		assert.equal(table.length, 21);
		for (const row of table) {
			const ret = row.invoke();
			assert.equal(
				ret instanceof Promise,
				row.isAsync,
				`${row.name}: expected isAsync=${String(row.isAsync)}, got ${typeof ret}`
			);
			if (ret instanceof Promise) {
				await ret;
			}
		}
		await flushAsync();
	});
});

describe('Group 1: Tavern Regex format & write', () => {
	it('round-trips TavernRegex <-> backend payload accurately', () => {
		const cases: RegexScript[] = [
			makeRegex({ id: 1, display_only: true, prompt_only: false, placement: [1, 2], run_on_edit: true, min_depth: 1, max_depth: 5 }),
			makeRegex({ id: 2, display_only: false, prompt_only: true, placement: [3, 5, 6], disabled: true }),
			makeRegex({ id: 3, display_only: false, prompt_only: false, placement: [2], trim_strings: ['x', 'y'] })
		];
		for (const orig of cases) {
			const tr = toTavernRegex(orig);
			const back = fromTavernRegex(tr, orig.order);
			assert.equal(back.name, orig.name);
			assert.equal(back.find_regex, orig.find_regex);
			assert.equal(back.replace_string, orig.replace_string);
			assert.deepEqual(back.trim_strings, orig.trim_strings);
			assert.deepEqual(back.placement, orig.placement);
			assert.equal(back.display_only, orig.display_only);
			assert.equal(back.prompt_only, orig.prompt_only);
			assert.equal(back.min_depth, orig.min_depth);
			assert.equal(back.max_depth, orig.max_depth);
			assert.equal(back.disabled, orig.disabled);
			assert.equal(back.run_on_edit, orig.run_on_edit);
		}
	});

	it('formatAsTavernRegexedString enforces global -> preset -> character order and filters', () => {
		const h = createHarness();
		h.state.regexes = {
			global: [
				makeRegex({ id: 1, scope: 'global', order: 99, find_regex: '/start/g', replace_string: 'G', placement: [2], display_only: true }),
				makeRegex({ id: 2, scope: 'global', order: 1, find_regex: '/editOnly/g', replace_string: 'E', placement: [2], run_on_edit: true }),
				makeRegex({ id: 3, scope: 'global', order: 2, find_regex: '/deep/g', replace_string: 'D', placement: [2], min_depth: 2, max_depth: 4 }),
				makeRegex({ id: 4, scope: 'global', order: 3, find_regex: '/promptOnly/g', replace_string: 'P', placement: [5], prompt_only: true })
			],
			preset: [
				makeRegex({ id: 10, scope: 'preset', order: 50, find_regex: '/G/g', replace_string: 'G->PR', placement: [2], display_only: true })
			],
			character: [
				makeRegex({ id: 20, scope: 'character', order: 0, find_regex: '/G->PR/g', replace_string: 'G->PR->CH({{char}})', placement: [2], display_only: true })
			]
		};

		assert.equal(
			h.apis.formatAsTavernRegexedString('start', 'ai_output', 'display', { character_name: 'Elena' }),
			'G->PR->CH(Elena)'
		);
		assert.equal(
			h.apis.formatAsTavernRegexedString('editOnly', 'ai_output', 'display', { is_edit: true }),
			'E'
		);
		assert.equal(
			h.apis.formatAsTavernRegexedString('deep', 'ai_output', 'display', { depth: 3 }),
			'D'
		);
		assert.equal(
			h.apis.formatAsTavernRegexedString('deep', 'ai_output', 'display', { depth: 1 }),
			'deep'
		);
		assert.equal(
			h.apis.formatAsTavernRegexedString('promptOnly', 'world_info', 'prompt'),
			'P'
		);
		assert.equal(
			h.apis.formatAsTavernRegexedString('promptOnly', 'world_info', 'display'),
			'promptOnly'
		);
	});

	it('replaceTavernRegexes converts payloads, handles all scopes, and protects active cache', async () => {
		const h = createHarness();
		h.state.regexes = {
			global: [makeRegex({ id: 1, scope: 'global' })],
			preset: [makeRegex({ id: 2, scope: 'preset', owner_id: 100 })],
			character: [makeRegex({ id: 3, scope: 'character', owner_id: 10 })]
		};
		fetchHandler = (url, init) => {
			if (url.includes('scope=character&owner_id=11')) {
				assert.equal(init?.method, 'PUT');
				return jsonResponse([makeRegex({ id: 99, scope: 'character', owner_id: 11, name: 'CarolRule' })]);
			}
			const parsed = JSON.parse(String(init?.body ?? '[]')) as Array<{ name: string }>;
			return jsonResponse(parsed.map((p, i) => makeRegex({ id: 200 + i, name: p.name })));
		};

		// Updating a non-active character must NOT overwrite active character cache.
		await h.apis.replaceTavernRegexes([toTavernRegex(makeRegex({ name: 'CarolRule' }))], {
			type: 'character',
			name: 'Carol'
		});
		assert.equal(h.state.regexes.character[0].id, 3);
		assert.equal(h.state.setRegexCalls.length, 0);

		// Default option targets global and updates cache.
		const updated = await h.apis.updateTavernRegexesWith(
			async (cur) => [...cur, toTavernRegex(makeRegex({ id: 0, name: 'AddedGlobal' }))],
			{ type: 'global' }
		);
		assert.equal(updated.length, 2);
		assert.equal(h.state.regexes.global.length, 2);
		assert.equal(h.state.setRegexCalls[0].scope, 'global');

		// Scope "all" groups existing IDs across global/preset/character.
		await h.apis.replaceTavernRegexes(
			[
				toTavernRegex(makeRegex({ id: 200, name: 'G1' })),
				toTavernRegex(makeRegex({ id: 2, name: 'P1' })),
				toTavernRegex(makeRegex({ id: 3, name: 'C1' }))
			],
			{ type: 'all' }
		);
		const putUrls = recordedFetches.filter((f) => f.method === 'PUT').map((f) => f.url);
		assert.ok(putUrls.some((u) => u.includes('scope=global&owner_id=0')));
		assert.ok(putUrls.some((u) => u.includes('scope=preset&owner_id=100')));
		assert.ok(putUrls.some((u) => u.includes('scope=character&owner_id=10')));
	});
});

describe('Group 2: Displayed Messages & Rotate', () => {
	it('rotateChatMessages sends leaf_id, refreshes bootstrap, and emits events', async () => {
		const h = createHarness();
		fetchHandler = () => jsonResponse({ ok: true, current_leaf_id: 102 });

		await h.apis.rotateChatMessages(0, 1, 2);
		assert.equal(recordedFetches.length, 1);
		assert.equal(recordedFetches[0].url, '/api/chats/55/messages/rotate');
		assert.deepEqual(JSON.parse(String(recordedFetches[0].body)), {
			leaf_id: 102,
			begin: 0,
			middle: 1,
			end: 2
		});
		assert.equal(h.state.bootstrapRefreshes, 1);
		assert.deepEqual(h.state.events, [
			{ event: tavern_events.MESSAGE_UPDATED, args: [0] },
			{ event: tavern_events.CHAT_CHANGED, args: ['55'] }
		]);

		// Missing leaf_id throws explicitly.
		h.state.floors = [];
		await assert.rejects(() => h.apis.rotateChatMessages(0, 1, 2), /leaf_id/);
	});

	it('retrieveDisplayedMessage supports fallback JQueryLike and window.$ delegation', () => {
		const h = createHarness();
		const child = { textContent: 'inner', innerHTML: '<b>inner</b>', querySelectorAll: () => [] } as unknown as HTMLElement;
		const el = {
			textContent: 'hello inner',
			innerHTML: '<span>hello inner</span>',
			querySelectorAll: (sel: string) => (sel === '.child' ? [child] : [])
		} as unknown as HTMLElement;
		h.state.setElementLookup((id) => (id === 1 ? el : null));

		const wrapped = h.apis.retrieveDisplayedMessage(1) as ReturnType<typeof wrapElementLike>;
		assert.equal(wrapped.length, 1);
		assert.equal(wrapped[0], el);
		assert.equal(wrapped.text(), 'hello inner');
		assert.equal(wrapped.html(), '<span>hello inner</span>');
		assert.equal(wrapped.find('.child').text(), 'inner');

		const empty = h.apis.retrieveDisplayedMessage(999) as ReturnType<typeof wrapElementLike>;
		assert.equal(empty.length, 0);
		assert.equal(empty.text(), '');
		assert.equal(empty.html(), '');

		// When window.$ exists, delegate directly to it.
		(globalThis as Record<string, unknown>).window = {
			$: (target?: unknown) => ({ jqWrapped: true, target })
		};
		assert.deepEqual(h.apis.retrieveDisplayedMessage(1), { jqWrapped: true, target: el });
		assert.deepEqual(h.apis.retrieveDisplayedMessage(999), { jqWrapped: true, target: undefined });
	});

	it('formatAsDisplayedMessage and refreshOneMessage follow exact contracts', async () => {
		const h = createHarness();
		assert.equal(
			h.apis.formatAsDisplayedMessage('hi'),
			'<div data-role="assistant" data-depth="0">hi</div>'
		);
		assert.equal(
			h.apis.formatAsDisplayedMessage('yo', { role: 'user', depth: 2 }),
			'<div data-role="user" data-depth="2">yo</div>'
		);

		await h.apis.refreshOneMessage(0);
		await h.apis.refreshOneMessage(1);
		assert.deepEqual(h.state.refreshedMessages, [0, 1]);
		assert.deepEqual(h.state.events, [
			{ event: tavern_events.USER_MESSAGE_RENDERED, args: [0] },
			{ event: tavern_events.CHARACTER_MESSAGE_RENDERED, args: [1, 'normal'] }
		]);
	});
});

describe('Group 3: Chat History & Raw Import', () => {
	it('getChatHistoryBrief and getChatHistoryDetail resolve IDs and titles', async () => {
		const h = createHarness();
		fetchHandler = (url) => {
			if (url === '/api/characters/10/chats') {
				return jsonResponse([
					{ id: 7, title: 'Arc One', updated_at: '2026-01-01T00:00:00Z', floor_count: 12 },
					{ id: 8, title: '', updated_at: '2026-01-02T00:00:00Z', floor_count: 3 }
				]);
			}
			if (url === '/api/chats/7?include_swipes=1') {
				return jsonResponse({ id: 7, title: 'Arc One', messages: [] });
			}
			return jsonResponse({}, 404);
		};

		const brief = await h.apis.getChatHistoryBrief();
		assert.deepEqual(brief, [
			{ id: 7, title: 'Arc One', file_name: 'Arc One', updated_at: '2026-01-01T00:00:00Z', floor_count: 12 },
			{ id: 8, title: '', file_name: 'chat-8', updated_at: '2026-01-02T00:00:00Z', floor_count: 3 }
		]);

		const detailByTitle = await h.apis.getChatHistoryDetail('Arc One');
		assert.equal(detailByTitle.id, 7);

		const detailById = await h.apis.getChatHistoryDetail(7);
		assert.equal(detailById.id, 7);

		await assert.rejects(() => h.apis.getChatHistoryDetail('Missing Chat'), /Chat not found/);
	});

	it('importRawCharacter/Preset/Worldbook post FormData and refresh bootstrap only on ok', async () => {
		const h = createHarness();
		fetchHandler = () => jsonResponse({ kind: 'card', id: 1, report: {} }, 200);

		const r1 = await h.apis.importRawCharacter('alice.png', new Blob(['png'], { type: 'image/png' }));
		assert.equal(r1 instanceof Response, true);
		assert.equal(r1.ok, true);

		const r2 = await h.apis.importRawPreset('preset.json', { prompts: [] });
		assert.equal(r2.ok, true);

		const r3 = await h.apis.importRawWorldbook('wb.json', '{"entries":{}}');
		assert.equal(r3.ok, true);
		assert.equal(h.state.bootstrapRefreshes, 3);
		assert.ok(recordedFetches.every((f) => f.url === '/api/import' && f.body instanceof FormData));

		fetchHandler = () => jsonResponse({ error: 'bad' }, 400);
		const bad = await h.apis.importRawPreset('bad.json', '{}');
		assert.equal(bad.ok, false);
		assert.equal(h.state.bootstrapRefreshes, 3);
	});

	it('importRawChat parses ST JSONL and JSON arrays and appends messages', async () => {
		const h = createHarness();
		const jsonl = [
			JSON.stringify({ user_name: 'Bob', character_name: 'Alice', chat_metadata: {} }),
			JSON.stringify({ is_user: true, mes: 'Hi Alice' }),
			JSON.stringify({ is_user: false, mes: 'Hi Bob', is_hidden: true, extra: { tag: 'x' } }),
			JSON.stringify({ is_system: true, mes: 'System note' })
		].join('\n');

		assert.equal(parseRawChatMessages(jsonl).length, 3);
		assert.equal(parseRawChatMessages({ messages: [{ role: 'user', content: 'A' }] }).length, 1);

		const res = await h.apis.importRawChat('history.jsonl', jsonl);
		assert.deepEqual(res, { chat_id: 55, imported_count: 3, filename: 'history.jsonl' });
		const posts = recordedFetches.filter((f) => f.url === '/api/chats/55/messages');
		assert.equal(posts.length, 3);
		assert.deepEqual(JSON.parse(String(posts[1].body)), {
			role: 'assistant',
			content: 'Hi Bob',
			is_hidden: true,
			extra: { tag: 'x' }
		});
		assert.equal(h.state.bootstrapRefreshes, 1);
		assert.equal(h.state.chatListChanges, 1);
		assert.deepEqual(h.state.events, [{ event: tavern_events.CHAT_CHANGED, args: ['55'] }]);
	});

	it('importRawTavernRegex validates synchronously and queues valid imports in background', async () => {
		const h = createHarness();
		const invalidCases: unknown[] = [
			'not json',
			'{}',
			'[]',
			JSON.stringify({ findRegex: '' }),
			JSON.stringify([{ scriptName: 'missing' }]),
			null,
			42
		];
		for (const bad of invalidCases) {
			assert.equal(h.apis.importRawTavernRegex('r.json', bad), false);
		}
		assert.equal(recordedFetches.length, 0);

		fetchHandler = (url) => {
			if (url === '/api/import') return jsonResponse({ kind: 'regex', id: 5, report: {} });
			if (url.startsWith('/api/regex')) {
				return jsonResponse([makeRegex({ id: 5, name: 'Imported' })]);
			}
			return jsonResponse({});
		};

		const ok = h.apis.importRawTavernRegex('r.json', JSON.stringify([{ findRegex: '/a/g', scriptName: 'A' }]));
		assert.equal(ok, true);
		await flushAsync();
		assert.equal(recordedFetches[0].url, '/api/import');
		assert.equal(h.state.regexes.global.length, 1);
		assert.equal(h.state.regexes.global[0].name, 'Imported');

		// Background failure is captured in compatReport without unhandled rejection.
		fetchHandler = () => jsonResponse({ error: 'boom' }, 500);
		assert.equal(h.apis.importRawTavernRegex('r2.json', { findRegex: '/b/g' }), true);
		await flushAsync();
		assert.equal(compatReport.snapshot().writeFailures.length, 1);
	});
});

describe('Group 4: Scripts, MacroLike, and VariableSchema', () => {
	it('getAllEnabledScriptButtons filters hidden buttons and omits empty scripts', () => {
		const h = createHarness();
		h.state.buttonsAll = [
			{
				scriptId: 's1',
				buttons: [
					{ name: 'Shown', visible: true },
					{ name: 'ImplicitShown' },
					{ name: 'Hidden', visible: false }
				]
			},
			{ scriptId: 's2', buttons: [{ name: 'OnlyHidden', visible: false }] }
		];
		assert.deepEqual(h.apis.getAllEnabledScriptButtons(), {
			s1: [{ name: 'Shown', visible: true }, { name: 'ImplicitShown' }]
		});
	});

	it('getScriptTrees / replaceScriptTrees / updateScriptTreesWith honor sync & queue contracts', async () => {
		const h = createHarness();
		const trees = h.apis.getScriptTrees({ type: 'character' });
		assert.equal(trees.length, 1);
		(trees[0] as Record<string, unknown>).name = 'MutatedLocally';
		// Deep clone prevents caller mutation from leaking into bootstrap.
		assert.equal(h.state.bootstrap.script_trees.character[0].name, 'CharScript');
		assert.deepEqual(h.apis.getScriptTrees({ type: 'global' }), []);

		fetchHandler = () => jsonResponse([]);
		const ret = h.apis.replaceScriptTrees(
			[{ id: 2, character_id: 10, name: 'Next', content: '', enabled: true, buttons: [], is_mvu_bundle: false, is_mvu_zod: false, is_era_bundle: false }],
			{ type: 'character' }
		);
		assert.equal(ret, undefined);
		// Local cache updated synchronously before microtask flush.
		assert.equal(h.state.bootstrap.script_trees.character[0].name, 'Next');

		await flushAsync();
		assert.equal(recordedFetches[0].url, '/api/characters/10/scripts');
		assert.equal(recordedFetches[0].method, 'PUT');

		// Non-active target name does not clobber active cache.
		h.apis.replaceScriptTrees(
			[{ key: 'k', name: 'OtherPreset', content: '', enabled: true, buttons: [] }],
			{ type: 'preset', name: 'AltPreset' }
		);
		assert.equal(h.state.bootstrap.script_trees.preset[0].name, 'PresetScript');
		await flushAsync();
		assert.equal(recordedFetches[1].url, '/api/presets/101/scripts');

		// updateScriptTreesWith supports async updater.
		const nextTrees = await h.apis.updateScriptTreesWith(
			async (cur) => [...cur, { key: 'k2', name: 'Added', content: '', enabled: true, buttons: [] }],
			{ type: 'preset' }
		);
		assert.equal(nextTrees.length, 2);
		await flushAsync();
		assert.equal(recordedFetches[2].url, '/api/presets/100/scripts');

		// Global scope records unimplemented without hitting network.
		const beforeCount = recordedFetches.length;
		h.apis.replaceScriptTrees([], { type: 'global' });
		assert.equal(recordedFetches.length, beforeCount);
		assert.ok(compatReport.snapshot().unimplemented.some((u) => u.api === 'replaceScriptTrees(global)'));
	});

	it('registerMacroLike / unregisterMacroLike report C12 and registerVariableSchema never throws', () => {
		const h = createHarness();
		const re = /\{\{custom\}\}/g;
		h.apis.registerMacroLike(re, 'VALUE');
		h.apis.unregisterMacroLike(re);

		assert.equal(h.state.macroRegistered.length, 1);
		assert.equal(h.state.macroUnregistered[0], re);
		assert.ok(
			compatReport
				.snapshot()
				.unimplemented.some((u) => u.api.includes('registerMacroLike') && u.api.includes('runtime-partial'))
		);

		assert.doesNotThrow(() => h.apis.registerVariableSchema({ parse: () => ({}), type: 'zod-like' }, { type: 'chat' }));
	});
});
