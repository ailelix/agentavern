import { before, beforeEach, describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { registerHooks } from 'node:module';
import { compatReport } from '../lib/compatReport.ts';
import type { CharacterDetail, CompatBootstrapData } from '../lib/types.ts';
import type { ThResourceDeps } from './types.ts';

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

type FetchCall = { url: string; method: string; body: unknown };
type FetchHandler = (call: FetchCall) => Promise<Response> | Response;

let fetchHandler: FetchHandler = () => jsonResponse({});
let fetchCalls: FetchCall[] = [];

let createThCrudApis: typeof import('./thCrud.ts').createThCrudApis;
let stRawJsonToThPreset: typeof import('./thCrud.ts').stRawJsonToThPreset;
let thPresetToStRawJson: typeof import('./thCrud.ts').thPresetToStRawJson;
let st_event_types: typeof import('./stContext.ts').st_event_types;

function jsonResponse(body: unknown, status = 200): Response {
	return new Response(JSON.stringify(body), {
		status,
		headers: { 'Content-Type': 'application/json' }
	});
}

function clone<T>(v: T): T {
	return JSON.parse(JSON.stringify(v)) as T;
}

function makeSampleRawPreset(overrides: Record<string, unknown> = {}): Record<string, unknown> {
	return {
		temperature: 0.75,
		top_p: 0.92,
		openai_max_context: 16384,
		openai_max_tokens: 1024,
		stream_openai: true,
		prompts: [
			{
				identifier: 'main',
				name: 'Main Prompt',
				role: 'system',
				content: 'You are helpful.',
				system_prompt: true,
				marker: false,
				injection_position: 0,
				injection_depth: 4,
				injection_order: 100,
				custom_flag: 'keep-me'
			},
			{
				identifier: 'depthNote',
				name: 'In-Chat Note',
				role: 'user',
				content: 'Stay in character.',
				injection_position: 1,
				injection_depth: 2,
				injection_order: 50,
				injection_trigger: ['normal', 'regenerate'],
				forbid_overrides: true
			},
			{
				identifier: 'unusedOne',
				name: 'Unused Prompt',
				role: 'assistant',
				content: 'Dormant',
				enabled: false,
				injection_position: 0
			}
		],
		prompt_order: [
			{
				character_id: 100000,
				order: [{ identifier: 'main', enabled: true }]
			},
			{
				character_id: 100001,
				order: [
					{ identifier: 'main', enabled: true },
					{ identifier: 'depthNote', enabled: false }
				]
			}
		],
		extensions: {
			tavern_helper: { scripts: [{ id: 's1', name: 'Helper' }] },
			custom_ext: { nested: [1, 2, 3] }
		},
		...overrides
	};
}

function makeBootstrap(overrides: Partial<CompatBootstrapData> = {}): CompatBootstrapData {
	const rawInUse = makeSampleRawPreset();
	const rawOther = makeSampleRawPreset({ temperature: 1.1, top_p: 0.8 });
	return {
		personas: [
			{ id: 1, name: 'Traveler', description: 'A wanderer', avatar_url: '/avatars/traveler.png' },
			{ id: 3, name: 'Scholar', description: 'Older duplicate', avatar_url: '/avatars/scholar3.png' },
			{ id: 2, name: 'Scholar', description: 'Smallest ID duplicate', avatar_url: '/avatars/scholar2.png' }
		],
		current_persona_id: 1,
		presets: [
			{ id: 10, name: 'ActivePreset', kind: 'writing', builtin: false, has_raw: true },
			{ id: 11, name: 'OtherPreset', kind: 'writing', builtin: false, has_raw: true },
			{ id: 12, name: 'BuiltinPreset', kind: 'writing', builtin: true, has_raw: true },
			{ id: 13, name: 'BgPreset', kind: 'background', builtin: true, has_raw: true },
			{ id: 14, name: 'UnloadedPreset', kind: 'writing', builtin: false, has_raw: true }
		],
		in_use_preset_id: 10,
		in_use_preset_raw: clone(rawInUse),
		writing_presets_raw: {
			ActivePreset: clone(rawInUse),
			OtherPreset: clone(rawOther),
			BuiltinPreset: clone(rawOther)
		},
		profiles: ['Default'],
		background_profile: 'BgProfile',
		characters: [
			{ id: 20, name: 'Alice', avatar: '/avatars/alice.png' },
			{ id: 35, name: 'DupChar', avatar: '/avatars/dup35.png' },
			{ id: 25, name: 'DupChar', avatar: '/avatars/dup25.png' }
		],
		script_trees: { character: [], preset: [] },
		...overrides
	};
}

function makeCharacterDetail(overrides: Partial<CharacterDetail> = {}): CharacterDetail {
	return {
		id: 20,
		created_at: '2026-01-01T00:00:00Z',
		updated_at: '2026-01-01T00:00:00Z',
		name: 'Alice',
		description: 'Curious explorer',
		personality: 'Brave',
		scenario: 'Wonderland',
		first_mes: 'Hello!',
		alt_greetings: ['Hi there!'],
		mes_example: '<START>',
		system_prompt: 'Act as Alice.',
		post_history_instructions: 'Keep it brief.',
		creator_notes: 'Sample card',
		tags: ['fantasy'],
		avatar: '/avatars/alice.png',
		source_format: 'ccv3',
		lorebook_id: null,
		footer_widget: '',
		report: {},
		state_template: null,
		card_scripts: [],
		nickname: 'Ali',
		creator: 'Tester',
		character_version: '1.0',
		group_only_greetings: [],
		source: ['https://example.com/alice'],
		assets: [],
		creation_date: 1700000000,
		modification_date: 1700000100,
		spec_version: '3.0',
		...overrides
	};
}

function createHarness(initialBoot?: CompatBootstrapData) {
	let boot = initialBoot ?? makeBootstrap();
	let refreshCount = 0;
	let currentCharId = 20;
	const events: Array<{ event: string; args: unknown[] }> = [];
	let onRefresh: (() => void) | null = null;

	const deps: ThResourceDeps = {
		getCardName: () => 'TestCard',
		getChatId: () => 100,
		getCharacterId: () => currentCharId,
		getActivePresetId: () => boot.in_use_preset_id,
		getBootstrap: () => boot,
		refreshBootstrap: async () => {
			refreshCount += 1;
			onRefresh?.();
		},
		getFloors: () => [],
		getRegexes: () => ({ global: [], character: [], preset: [] }),
		setRegexesCache: () => {},
		getWorldbookOps: () => ({
			createWorldbook: async () => true,
			deleteWorldbook: async () => true,
			getCharWorldbookNames: () => ({ primary: null, additional: [] }),
			rebindChatWorldbook: async () => {}
		}),
		getScriptButtonsAll: () => [],
		formatDisplayText: (raw) => raw,
		applyTavernRegex: (text) => text,
		emitEvent: async (event, ...args) => {
			events.push({ event, args });
		},
		emitStickyEvent: async (event, ...args) => {
			events.push({ event, args });
		},
		registerMacroLikeEntry: () => {},
		unregisterMacroLikeEntry: () => {}
	};

	const apis = createThCrudApis(deps);
	return {
		apis,
		deps,
		events,
		getBoot: () => boot,
		setBoot: (next: CompatBootstrapData) => {
			boot = next;
		},
		getRefreshCount: () => refreshCount,
		setOnRefresh: (fn: () => void) => {
			onRefresh = fn;
		},
		setCurrentCharId: (id: number) => {
			currentCharId = id;
		}
	};
}

before(async () => {
	(globalThis as Record<string, unknown>).fetch = async (
		input: RequestInfo | URL,
		init?: RequestInit
	) => {
		const method = init?.method ?? 'GET';
		const rawBody = typeof init?.body === 'string' ? init.body : undefined;
		const parsedBody = rawBody ? JSON.parse(rawBody) : undefined;
		const call: FetchCall = { url: String(input), method, body: parsedBody };
		fetchCalls.push(call);
		return fetchHandler(call);
	};

	const crudMod = await import('./thCrud.ts');
	const stMod = await import('./stContext.ts');
	createThCrudApis = crudMod.createThCrudApis;
	stRawJsonToThPreset = crudMod.stRawJsonToThPreset;
	thPresetToStRawJson = crudMod.thPresetToStRawJson;
	st_event_types = stMod.st_event_types;
});

beforeEach(() => {
	compatReport.reset();
	fetchCalls = [];
	fetchHandler = () => jsonResponse({});
});

// =============================================================================
// 1. Persona CRUD (11 APIs)
// =============================================================================

describe('thCrud: Persona APIs (11)', () => {
	it('sync getters return expected snapshots and isolate cache mutations', () => {
		const { apis, getBoot } = createHarness();

		assert.deepEqual(apis.getPersonaNames(), ['Traveler', 'Scholar', 'Scholar']);
		assert.deepEqual(apis.getPersonaIds(), ['1', '3', '2']);
		assert.equal(apis.getCurrentPersonaId(), '1');
		assert.equal(apis.getCurrentPersonaName(), 'Traveler');
		assert.equal(apis.getPersonaAvatarPath(), '/avatars/traveler.png');
		assert.equal(apis.getPersonaAvatarPath('2'), '/avatars/scholar2.png');
		assert.equal(apis.getPersonaAvatarPath('Scholar'), '/avatars/scholar2.png'); // smallest ID
		assert.equal(apis.getPersonaAvatarPath('Missing'), '');

		const cur = apis.getPersona('current');
		assert.deepEqual(cur, {
			id: '1',
			name: 'Traveler',
			description: 'A wanderer',
			avatar_url: '/avatars/traveler.png'
		});
		cur.description = 'mutated!';
		assert.equal(getBoot().personas[0].description, 'A wanderer');

		assert.equal(apis.getPersona('Scholar').id, '2');
		assert.equal(apis.getPersona('3').description, 'Older duplicate');
		assert.throws(() => apis.getPersona('NoSuchPersona'), /Persona not found/);
	});

	it('create/createOrReplace/delete/replace/updatePersonaWith contracts', async () => {
		const h = createHarness();

		const cases: Array<{ name: string; run: () => Promise<void> }> = [
			{
				name: 'createPersona returns false when duplicate exists',
				run: async () => {
					const ok = await h.apis.createPersona('Traveler', { description: 'dup' });
					assert.equal(ok, false);
					assert.equal(fetchCalls.length, 0);
				}
			},
			{
				name: 'createPersona creates new persona and refreshes bootstrap',
				run: async () => {
					fetchHandler = () => jsonResponse({ id: 4, name: 'Bard' }, 201);
					const ok = await h.apis.createPersona('Bard', { description: 'Sings' });
					assert.equal(ok, true);
					assert.equal(fetchCalls[0].method, 'POST');
					assert.equal(fetchCalls[0].url, '/api/personas');
					assert.deepEqual(fetchCalls[0].body, {
						name: 'Bard',
						description: 'Sings',
						is_default: false
					});
					assert.equal(h.getRefreshCount(), 1);
				}
			},
			{
				name: 'createOrReplacePersona returns true on create and false on replace',
				run: async () => {
					fetchHandler = () => jsonResponse({ id: 5, name: 'Knight' }, 201);
					assert.equal(await h.apis.createOrReplacePersona('Knight', { description: 'Tall' }), true);
					assert.equal(fetchCalls.at(-1)?.method, 'POST');

					fetchHandler = () => jsonResponse({ id: 2, name: 'Scholar' }, 200);
					assert.equal(
						await h.apis.createOrReplacePersona('Scholar', { description: 'Updated', is_default: true }),
						false
					);
					assert.equal(fetchCalls.at(-1)?.method, 'PATCH');
					assert.equal(fetchCalls.at(-1)?.url, '/api/personas/2'); // smallest ID
				}
			},
			{
				name: 'deletePersona returns false when missing and true when deleted',
				run: async () => {
					assert.equal(await h.apis.deletePersona('Ghost'), false);
					fetchHandler = () => jsonResponse({ ok: true });
					assert.equal(await h.apis.deletePersona('Scholar'), true);
					assert.equal(fetchCalls.at(-1)?.method, 'DELETE');
					assert.equal(fetchCalls.at(-1)?.url, '/api/personas/2');
				}
			},
			{
				name: 'replacePersona patches target or throws when missing',
				run: async () => {
					await assert.rejects(() => h.apis.replacePersona('Missing', { description: 'x' }));
					fetchHandler = () => jsonResponse({ id: 1, name: 'Traveler' });
					await h.apis.replacePersona('current', { description: 'New desc' });
					assert.equal(fetchCalls.at(-1)?.method, 'PATCH');
					assert.equal(fetchCalls.at(-1)?.url, '/api/personas/1');
					assert.deepEqual(fetchCalls.at(-1)?.body, { name: 'Traveler', description: 'New desc' });
				}
			},
			{
				name: 'updatePersonaWith reads, applies updater, patches, and returns latest',
				run: async () => {
					h.setOnRefresh(() => {
						h.getBoot().personas[0].description = 'A seasoned wanderer';
					});
					fetchHandler = () => jsonResponse({ id: 1, name: 'Traveler' });
					const updated = await h.apis.updatePersonaWith('Traveler', (p) => {
						p.description = 'A seasoned wanderer';
					});
					assert.equal(updated.description, 'A seasoned wanderer');
					assert.equal(fetchCalls.at(-1)?.method, 'PATCH');
					assert.deepEqual(fetchCalls.at(-1)?.body, {
						name: 'Traveler',
						description: 'A seasoned wanderer'
					});
				}
			}
		];

		for (const tc of cases) {
			fetchCalls = [];
			await tc.run();
		}
	});
});

// =============================================================================
// 2. Preset Converter & CRUD (10 APIs)
// =============================================================================

describe('thCrud: Preset bidirectional converter', () => {
	const cases: Array<{ name: string; raw: Record<string, unknown> }> = [
		{
			name: 'full ST preset with relative + in_chat + unused + secondary prompt_order',
			raw: makeSampleRawPreset()
		},
		{
			name: 'preset without prompt_order treats all prompts as active',
			raw: {
				temperature: 0.5,
				prompts: [
					{
						identifier: 'sys',
						name: 'System',
						role: 'system',
						content: 'Base',
						enabled: true,
						injection_position: 0
					}
				],
				extensions: {}
			}
		},
		{
			name: 'empty preset object',
			raw: {}
		}
	];

	for (const tc of cases) {
		it(`round-trips losslessly: ${tc.name}`, () => {
			const th = stRawJsonToThPreset(tc.raw);
			const back = thPresetToStRawJson(th, tc.raw);

			const expected = clone(tc.raw);
			if (!Array.isArray(expected.prompts)) expected.prompts = [];
			if (!expected.extensions) expected.extensions = {};
			if (!Array.isArray(expected.prompt_order)) {
				expected.prompt_order = [
					{
						character_id: 100001,
						order: th.prompts.map((p) => ({ identifier: p.id, enabled: p.enabled }))
					}
				];
			}

			assert.deepEqual(back, expected);

			// Verify deep-clone isolation from input raw object
			th.settings.temperature = 999;
			assert.notEqual(tc.raw.temperature, 999);
		});
	}

	it('maps injection_position=1 to in_chat and 0 to relative', () => {
		const th = stRawJsonToThPreset(makeSampleRawPreset());
		assert.deepEqual(th.prompts[0].position, { type: 'relative', order: 100 });
		assert.deepEqual(th.prompts[1].position, { type: 'in_chat', depth: 2, order: 50 });
		assert.deepEqual(th.prompts[1].should_trigger, ['normal', 'regenerate']);
		assert.equal(th.prompts[1].forbid_overrides, true);
		assert.deepEqual(th.prompts[0].extra, { custom_flag: 'keep-me' });
		assert.equal(th.prompts_unused.length, 1);
		assert.equal(th.prompts_unused[0].id, 'unusedOne');
	});
});

describe('thCrud: Preset APIs (10)', () => {
	it('sync reads filter background presets, return deep copies, and throw when missing/unloaded', () => {
		const { apis, getBoot } = createHarness();

		assert.deepEqual(apis.getPresetNames(), [
			'ActivePreset',
			'OtherPreset',
			'BuiltinPreset',
			'UnloadedPreset'
		]);

		const inUse = apis.getPreset('in_use');
		assert.equal(inUse instanceof Promise, false);
		assert.equal(inUse.settings.temperature, 0.75);
		inUse.settings.temperature = 0.01;
		assert.equal(getBoot().in_use_preset_raw?.temperature, 0.75);

		const other = apis.getPreset('OtherPreset');
		assert.equal(other.settings.temperature, 1.1);

		assert.throws(() => apis.getPreset('BgPreset'), /Preset not found/);
		assert.throws(() => apis.getPreset('Missing'), /Preset not found/);
		assert.throws(() => apis.getPreset('UnloadedPreset'), /not preloaded/);
	});

	it('loadPreset returns sync false and records unimplemented report', () => {
		const { apis } = createHarness();
		const res = apis.loadPreset('OtherPreset');
		assert.equal(res, false);
		const unimpl = compatReport.snapshot().unimplemented;
		assert.equal(unimpl.length, 1);
		assert.equal(unimpl[0].card, 'TestCard');
		assert.equal(unimpl[0].api, 'loadPreset');
	});

	it('createPreset handles success, bootstrap duplicate, and backend 409', async () => {
		const h = createHarness();

		assert.equal(await h.apis.createPreset('OtherPreset'), false);
		assert.equal(fetchCalls.length, 0);

		fetchHandler = () => jsonResponse({ error: 'conflict', code: 'conflict' }, 409);
		assert.equal(await h.apis.createPreset('RacePreset', { settings: { temperature: 0.9 } }), false);
		assert.equal(fetchCalls.length, 1);
		assert.equal(fetchCalls[0].method, 'POST');
		assert.equal(fetchCalls[0].url, '/api/presets');

		fetchCalls = [];
		fetchHandler = () => jsonResponse({ id: 99, name: 'NewPreset' }, 201);
		assert.equal(await h.apis.createPreset('NewPreset', { settings: { temperature: 0.6 } }), true);
		assert.equal(fetchCalls[0].method, 'POST');
		assert.equal((fetchCalls[0].body as { raw_json: Record<string, unknown> }).raw_json.temperature, 0.6);
		assert.equal(h.getRefreshCount(), 1);
		assert.equal(h.events.at(-1)?.event, st_event_types.SETTINGS_UPDATED);
	});

	it('createOrReplacePreset creates (true), replaces (false), and protects builtin', async () => {
		const h = createHarness();

		fetchHandler = () => jsonResponse({ id: 50, name: 'FreshPreset' }, 201);
		assert.equal(await h.apis.createOrReplacePreset('FreshPreset', { settings: { top_p: 0.5 } }), true);
		assert.equal(fetchCalls.at(-1)?.method, 'POST');

		fetchHandler = () => jsonResponse({ id: 11, name: 'OtherPreset' });
		assert.equal(await h.apis.createOrReplacePreset('OtherPreset', { settings: { top_p: 0.4 } }), false);
		assert.equal(fetchCalls.at(-1)?.method, 'PATCH');
		assert.equal(fetchCalls.at(-1)?.url, '/api/presets/11');

		await assert.rejects(() => h.apis.createOrReplacePreset('BuiltinPreset', {}), /builtin/);
	});

	it('deletePreset protects builtin presets and deletes writable ones', async () => {
		const h = createHarness();

		assert.equal(await h.apis.deletePreset('BuiltinPreset'), false);
		assert.equal(await h.apis.deletePreset('NoSuch'), false);
		assert.equal(fetchCalls.length, 0);

		fetchHandler = () => jsonResponse({ ok: true });
		assert.equal(await h.apis.deletePreset('OtherPreset'), true);
		assert.equal(fetchCalls[0].method, 'DELETE');
		assert.equal(fetchCalls[0].url, '/api/presets/11');
		assert.equal(h.getRefreshCount(), 1);
		assert.equal(h.events.at(-1)?.event, st_event_types.SETTINGS_UPDATED);
	});

	it('renamePreset protects builtin, rejects conflict, and emits SETTINGS_UPDATED', async () => {
		const h = createHarness();

		assert.equal(await h.apis.renamePreset('BuiltinPreset', 'Renamed'), false);
		assert.equal(await h.apis.renamePreset('OtherPreset', 'ActivePreset'), false);
		assert.equal(fetchCalls.length, 0);

		fetchHandler = () => jsonResponse({ error: 'conflict' }, 409);
		assert.equal(await h.apis.renamePreset('OtherPreset', 'ServerDup'), false);

		fetchCalls = [];
		fetchHandler = () => jsonResponse({ id: 11, name: 'RenamedPreset' });
		assert.equal(await h.apis.renamePreset('OtherPreset', 'RenamedPreset'), true);
		assert.equal(fetchCalls[0].method, 'PATCH');
		assert.equal(fetchCalls[0].url, '/api/presets/11');
		assert.deepEqual(fetchCalls[0].body, { name: 'RenamedPreset' });
		assert.equal(h.events.at(-1)?.event, st_event_types.SETTINGS_UPDATED);
	});

	it('replacePreset, updatePresetWith, and setPreset target in_use and preserve untouched fields', async () => {
		const h = createHarness();

		h.setOnRefresh(() => {
			if (h.getBoot().in_use_preset_raw) {
				h.getBoot().in_use_preset_raw!.temperature = 0.33;
			}
		});
		fetchHandler = () => jsonResponse({ id: 10, name: 'ActivePreset' });

		await h.apis.setPreset('in_use', {
			settings: { temperature: 0.33 },
			extensions: { plugin_x: { ok: true } }
		});
		assert.equal(fetchCalls[0].method, 'PATCH');
		assert.equal(fetchCalls[0].url, '/api/presets/10');
		const sentRaw = (fetchCalls[0].body as { raw_json: Record<string, unknown> }).raw_json;
		assert.equal(sentRaw.temperature, 0.33);
		assert.equal(sentRaw.top_p, 0.92); // preserved from existing preset
		assert.deepEqual((sentRaw.extensions as Record<string, unknown>).plugin_x, { ok: true });
		assert.ok((sentRaw.extensions as Record<string, unknown>).tavern_helper); // preserved

		const updated = await h.apis.updatePresetWith('in_use', (p) => {
			p.prompts[0].content = 'Updated main';
			p.prompts[1].enabled = true;
		});
		assert.equal(updated.settings.temperature, 0.33);
		const sentRaw2 = (fetchCalls[1].body as { raw_json: Record<string, unknown> }).raw_json;
		const prompts2 = sentRaw2.prompts as Array<Record<string, unknown>>;
		assert.equal(prompts2[0].content, 'Updated main');
		const orders2 = sentRaw2.prompt_order as Array<{
			character_id: number;
			order: Array<{ identifier: string; enabled: boolean }>;
		}>;
		const activeOrder = orders2.find((o) => o.character_id === 100001)!;
		assert.equal(activeOrder.order[1].enabled, true);

		// Builtin replace protection
		await assert.rejects(
			() => h.apis.replacePreset('BuiltinPreset', stRawJsonToThPreset({})),
			/builtin/
		);
		assert.equal(h.events.filter((e) => e.event === st_event_types.SETTINGS_UPDATED).length, 2);
	});
});

// =============================================================================
// 3. Character CRUD (6 APIs)
// =============================================================================

describe('thCrud: Character APIs (6)', () => {
	it('resolves duplicate names deterministically by smallest ID across CRUD', async () => {
		const h = createHarness();

		// getCharacter('current')
		fetchHandler = () => jsonResponse(makeCharacterDetail());
		const current = await h.apis.getCharacter('current');
		assert.equal(fetchCalls.at(-1)?.url, '/api/characters/20');
		assert.equal(current.name, 'Alice');
		assert.equal(current.character_version, '1.0');
		assert.deepEqual(current.source, ['https://example.com/alice']);

		// getCharacter('DupChar') picks id=25 over id=35
		fetchHandler = () => jsonResponse(makeCharacterDetail({ id: 25, name: 'DupChar' }));
		const dup = await h.apis.getCharacter('DupChar');
		assert.equal(fetchCalls.at(-1)?.url, '/api/characters/25');
		assert.equal(dup.name, 'DupChar');

		// getCharacter missing throws
		await assert.rejects(() => h.apis.getCharacter('Nobody'), /Character not found/);

		// createCharacter duplicate returns false
		fetchCalls = [];
		assert.equal(await h.apis.createCharacter('DupChar', { description: 'x' }), false);
		assert.equal(fetchCalls.length, 0);

		// createCharacter new returns true (supports aliases)
		fetchHandler = () => jsonResponse(makeCharacterDetail({ id: 40, name: 'Bob' }), 201);
		assert.equal(
			await h.apis.createCharacter('Bob', {
				description: 'Builder',
				first_greeting: 'Can we fix it?',
				alternate_greetings: ['Yes we can!'],
				version: '2.0'
			}),
			true
		);
		assert.equal(fetchCalls[0].method, 'POST');
		assert.equal(fetchCalls[0].url, '/api/characters');
		assert.equal((fetchCalls[0].body as Record<string, unknown>).first_mes, 'Can we fix it?');
		assert.deepEqual((fetchCalls[0].body as Record<string, unknown>).alt_greetings, ['Yes we can!']);
		assert.equal((fetchCalls[0].body as Record<string, unknown>).character_version, '2.0');

		// createCharacter 409 returns false
		fetchHandler = () => jsonResponse({ error: 'conflict' }, 409);
		assert.equal(await h.apis.createCharacter('NewRace'), false);

		// createOrReplaceCharacter: create -> true, replace -> false (smallest ID)
		fetchHandler = () => jsonResponse(makeCharacterDetail({ id: 41, name: 'Cara' }), 201);
		assert.equal(await h.apis.createOrReplaceCharacter('Cara', { description: 'New' }), true);
		assert.equal(fetchCalls.at(-1)?.method, 'POST');

		fetchHandler = () => jsonResponse(makeCharacterDetail({ id: 25, name: 'DupChar', description: 'Replaced' }));
		assert.equal(await h.apis.createOrReplaceCharacter('DupChar', { description: 'Replaced' }), false);
		assert.equal(fetchCalls.at(-1)?.method, 'PATCH');
		assert.equal(fetchCalls.at(-1)?.url, '/api/characters/25');

		// replaceCharacter
		fetchHandler = () => jsonResponse(makeCharacterDetail({ id: 25, name: 'DupChar', scenario: 'Lab' }));
		await h.apis.replaceCharacter('DupChar', { scenario: 'Lab' });
		assert.equal(fetchCalls.at(-1)?.method, 'PATCH');
		assert.equal(fetchCalls.at(-1)?.url, '/api/characters/25');
		assert.deepEqual(fetchCalls.at(-1)?.body, { scenario: 'Lab' });

		// updateCharacterWith
		fetchCalls = [];
		fetchHandler = (call) => {
			if (call.method === 'GET') {
				return jsonResponse(makeCharacterDetail({ id: 25, name: 'DupChar', description: 'Old' }));
			}
			return jsonResponse(makeCharacterDetail({ id: 25, name: 'DupChar', description: 'Updated' }));
		};
		const updated = await h.apis.updateCharacterWith('DupChar', (c) => {
			c.description = 'Updated';
		});
		assert.equal(fetchCalls[0].method, 'GET');
		assert.equal(fetchCalls[0].url, '/api/characters/25');
		assert.equal(fetchCalls[1].method, 'PATCH');
		assert.equal(fetchCalls[1].url, '/api/characters/25');
		assert.equal((fetchCalls[1].body as Record<string, unknown>).description, 'Updated');
		assert.equal(updated.description, 'Updated');

		// deleteCharacter
		assert.equal(await h.apis.deleteCharacter('Ghost'), false);
		fetchHandler = () => jsonResponse({ ok: true });
		assert.equal(await h.apis.deleteCharacter('DupChar'), true);
		assert.equal(fetchCalls.at(-1)?.method, 'DELETE');
		assert.equal(fetchCalls.at(-1)?.url, '/api/characters/25');
		assert.ok(h.getRefreshCount() >= 5);
	});
});
