import { before, beforeEach, describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { registerHooks } from 'node:module';
import { compatReport } from '../lib/compatReport.ts';
import { tavern_events } from './events.ts';
import { KNOWN_TAVERN_HELPER_APIS } from './knownApis.ts';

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

type FetchHandler = (url: string, init?: RequestInit) => Promise<Response> | Response;

let fetchHandler: FetchHandler = () => new Response('{}', { status: 200 });
let windowObj: Record<string, unknown> = {};
let storage = new Map<string, string>();

let installCompatHost: typeof import('./index.ts').installCompatHost;
let buildFloorSwipes: typeof import('./cache.ts').buildFloorSwipes;
let createMvuGlobal: typeof import('./mvu.ts').createMvuGlobal;
let MVU_EVENTS: typeof import('./mvu.ts').MVU_EVENTS;
let st_event_types: typeof import('./stContext.ts').st_event_types;
let CompatSyncCache: typeof import('./cache.ts').CompatSyncCache;
let CompatEventBus: typeof import('./events.ts').CompatEventBus;

function jsonResponse(body: unknown, status = 200, headers: Record<string, string> = {}): Response {
	return new Response(JSON.stringify(body), {
		status,
		headers: { 'Content-Type': 'application/json', ...headers }
	});
}

function makeSampleChat(messages: Array<Record<string, unknown>>) {
	return {
		id: 1,
		character_id: 10,
		character_name: 'Alice',
		character_avatar: '/avatar.png',
		persona_id: 1,
		persona_name: 'Bob',
		profile_id: null,
		title: 'Test Chat',
		has_state: true,
		current_leaf_id: 1,
		display: { char_name: 'Alice', user_name: 'Bob' },
		messages
	};
}

before(async () => {
	windowObj = {};
	(globalThis as Record<string, unknown>).window = windowObj;
	(globalThis as Record<string, unknown>).localStorage = {
		getItem: (k: string) => storage.get(k) ?? null,
		setItem: (k: string, v: string) => storage.set(k, v),
		removeItem: (k: string) => storage.delete(k)
	};
	(globalThis as Record<string, unknown>).fetch = (input: RequestInfo | URL, init?: RequestInit) =>
		fetchHandler(String(input), init);

	const indexMod = await import('./index.ts');
	const cacheMod = await import('./cache.ts');
	const mvuMod = await import('./mvu.ts');
	const stMod = await import('./stContext.ts');
	const eventsMod = await import('./events.ts');

	installCompatHost = indexMod.installCompatHost;
	buildFloorSwipes = cacheMod.buildFloorSwipes;
	CompatSyncCache = cacheMod.CompatSyncCache;
	createMvuGlobal = mvuMod.createMvuGlobal;
	MVU_EVENTS = mvuMod.MVU_EVENTS;
	st_event_types = stMod.st_event_types;
	CompatEventBus = eventsMod.CompatEventBus;
});

beforeEach(() => {
	compatReport.reset();
	storage.clear();
	fetchHandler = () => jsonResponse({});
});

function setupMockChat(
	host: ReturnType<typeof installCompatHost>,
	messages: Array<Record<string, unknown>>
) {
	const chat = makeSampleChat(messages);
	host.cache.chatId = 1;
	host.cache.characterId = 10;
	host.cache.chatDetail = chat as never;
	host.cache.characterDetail = { id: 10, name: 'Alice', avatar: '/avatar.png' } as never;
	host.cache.stCharacter = { name: 'Alice' };
	host.cache.activePresetId = null;
	host.cache.variables = {
		global: { g: 1 },
		character: { c: 2 },
		chat: { existing: 'keep-me' },
		preset: {},
		extensions: {},
		scripts: {}
	};
	host.cache.floors = messages.map((m) => {
		const swipe = (m.swipe as { index: number; total: number; siblings: number[] }) ?? {
			index: 1,
			total: 1,
			siblings: [Number(m.id)]
		};
		const swipeId = Math.max(0, swipe.index - 1);
		const { swipes, swipes_data } = buildFloorSwipes(String(m.content), {}, swipeId, swipe.total);
		return {
			dbId: Number(m.id),
			message_id: Number(m.floor),
			name: m.role === 'user' ? 'Bob' : 'Alice',
			role: m.role as 'system' | 'user' | 'assistant',
			is_hidden: false,
			message: String(m.content),
			data: { stat_data: {} },
			extra: {},
			swipe_id: swipeId,
			swipes,
			swipes_data,
			swipeTotal: swipe.total,
			siblingIds: swipe.siblings
		};
	});
	return chat;
}

describe('A1: eventEmitAndWait and errorCatched', () => {
	it('eventEmitAndWait runs listeners synchronously and returns void', async () => {
		const host = installCompatHost();
		const bindings = host.createIframeBindings({ iframeId: 'iframe-a1-sync', floor: 0 });
		const eventOn = bindings.eventOn as (ev: string, fn: (...a: unknown[]) => unknown) => void;
		const eventEmitAndWait = bindings.eventEmitAndWait as (ev: string, ...a: unknown[]) => unknown;

		const log: string[] = [];
		eventOn('a1-ev', async () => {
			log.push('start');
			await Promise.resolve();
			log.push('after-await');
		});
		eventOn('a1-ev', () => {
			log.push('second');
		});

		const ret = eventEmitAndWait('a1-ev');
		assert.equal(ret, undefined);
		assert.deepEqual(log, ['start', 'second']);
		await Promise.resolve();
		assert.deepEqual(log, ['start', 'second', 'after-await']);
		host.unregisterIframe('iframe-a1-sync');
	});

	it('errorCatched records and rethrows synchronous errors and re-rejects Promises', async () => {
		const host = installCompatHost();
		setupMockChat(host, []);
		const boomSync = new Error('sync boom');
		const boomAsync = new Error('async boom');

		const wrappedSync = host.errorCatched(() => {
			throw boomSync;
		});
		assert.throws(
			() => wrappedSync(),
			(err) => err === boomSync
		);

		const wrappedAsync = host.errorCatched(async () => {
			throw boomAsync;
		});
		await assert.rejects(
			() => wrappedAsync(),
			(err) => err === boomAsync
		);

		const snap = compatReport.snapshot();
		assert.equal(snap.errors.length, 2);
		assert.equal(snap.errors[0].message, 'sync boom');
		assert.equal(snap.errors[1].message, 'async boom');
	});
});

describe('A2: variable scope safety, swipe cache, and message ops', () => {
	it('throws and records unimplemented for unknown scopes instead of falling back to chat', () => {
		const host = installCompatHost();
		setupMockChat(host, []);
		const bindings = host.createIframeBindings({ iframeId: 'iframe-a2-vars', floor: 0 });
		const getVariables = bindings.getVariables as (opt?: unknown) => unknown;
		const replaceVariables = bindings.replaceVariables as (
			v: Record<string, unknown>,
			opt?: unknown
		) => void;

		assert.throws(() => getVariables({ type: 'bogus' }), /Unsupported variable scope/);
		assert.throws(
			() => replaceVariables({ hacked: true }, { type: 'bogus' }),
			/Unsupported variable scope/
		);
		assert.deepEqual(host.cache.variables.chat, { existing: 'keep-me' });
		const apis = compatReport.snapshot().unimplemented.map((u) => u.api);
		assert.ok(apis.includes('variables(bogus)'));
		host.unregisterIframe('iframe-a2-vars');
	});

	it('builds swipes and swipes_data aligned at swipe_id', () => {
		const res = buildFloorSwipes('third swipe', { hp: 80 }, 2, 3);
		assert.equal(res.swipes.length, 3);
		assert.equal(res.swipes[2], 'third swipe');
		assert.equal(res.swipes_data.length, 3);
		assert.deepEqual(res.swipes_data[2], { stat_data: { hp: 80 } });

		const clamped = buildFloorSwipes('overflow', { mp: 5 }, 3, 2);
		assert.equal(clamped.swipes.length, 4);
		assert.equal(clamped.swipes[3], 'overflow');
		assert.deepEqual(clamped.swipes_data[3], { stat_data: { mp: 5 } });
	});

	it('refreshes cache on swipe_id change and emits role-specific rendered events when refresh is affected', async () => {
		const host = installCompatHost();
		const messages = [
			{
				id: 100,
				floor: 0,
				role: 'assistant',
				content: 'Hello swipe 0',
				swipe: { index: 1, total: 2, siblings: [100, 101] }
			},
			{
				id: 102,
				floor: 1,
				role: 'user',
				content: 'Hi there',
				swipe: { index: 1, total: 1, siblings: [102] }
			}
		];
		setupMockChat(host, messages);

		let selectCalled = false;
		let chatGets = 0;
		fetchHandler = (url, init) => {
			if (url.includes('/api/messages/101/select') && init?.method === 'POST') {
				selectCalled = true;
				return jsonResponse(
					makeSampleChat([
						{
							id: 101,
							floor: 0,
							role: 'assistant',
							content: 'Hello swipe 1',
							swipe: { index: 2, total: 2, siblings: [100, 101] }
						},
						messages[1]
					])
				);
			}
			if (url.startsWith('/api/chats/1')) {
				chatGets += 1;
				return jsonResponse(
					makeSampleChat([
						{
							id: 101,
							floor: 0,
							role: 'assistant',
							content: 'Hello swipe 1',
							swipe: { index: 2, total: 2, siblings: [100, 101] }
						},
						messages[1]
					])
				);
			}
			if (url.startsWith('/api/variables')) return jsonResponse({});
			if (url.includes('/state/raw')) return jsonResponse({ data: {}, schema: null });
			if (url.includes('/lorebooks')) return jsonResponse([]);
			if (url.startsWith('/api/characters/')) return jsonResponse({ id: 10, name: 'Alice' });
			return jsonResponse({});
		};

		const events: Array<{ ev: string; args: unknown[] }> = [];
		const bindings = host.createIframeBindings({ iframeId: 'iframe-a2-set', floor: 0 });
		const eventOn = bindings.eventOn as (ev: string, fn: (...a: unknown[]) => void) => void;
		for (const ev of [
			tavern_events.MESSAGE_UPDATED,
			tavern_events.USER_MESSAGE_RENDERED,
			tavern_events.CHARACTER_MESSAGE_RENDERED
		]) {
			eventOn(ev, (...args) => events.push({ ev, args }));
		}

		const setChatMessages = bindings.setChatMessages as (
			u: Array<{ message_id: number; swipe_id?: number; message?: string }>,
			o?: { refresh?: string }
		) => Promise<void>;

		await setChatMessages([{ message_id: 0, swipe_id: 1 }, { message_id: 1 }], {
			refresh: 'affected'
		});

		assert.equal(selectCalled, true);
		assert.ok(chatGets >= 1);
		assert.equal(host.cache.floors[0].swipe_id, 1);
		assert.equal(host.cache.floors[0].message, 'Hello swipe 1');
		assert.equal(host.cache.floors[0].swipes?.[1], 'Hello swipe 1');
		assert.deepEqual(events, [
			{ ev: tavern_events.MESSAGE_UPDATED, args: [0] },
			{ ev: tavern_events.CHARACTER_MESSAGE_RENDERED, args: [0, 'normal'] },
			{ ev: tavern_events.MESSAGE_UPDATED, args: [1] },
			{ ev: tavern_events.USER_MESSAGE_RENDERED, args: [1] }
		]);
		host.unregisterIframe('iframe-a2-set');
	});

	it('deleteChatMessages uses splice-delete (never DELETE /api/messages) and emits MESSAGE_DELETED only for deleted_floors', async () => {
		const host = installCompatHost();
		setupMockChat(host, [
			{ id: 10, floor: 0, role: 'assistant', content: 'greeting' },
			{ id: 11, floor: 1, role: 'user', content: 'ok' },
			{ id: 12, floor: 2, role: 'assistant', content: 'keep' }
		]);
		host.cache.currentLeafId = 12;

		let legacyDeleteCalls = 0;
		const splicePayloads: Array<{ leaf_id: number; floors: number[] }> = [];
		fetchHandler = (url, init) => {
			if (url.startsWith('/api/messages/') && init?.method === 'DELETE') {
				legacyDeleteCalls++;
				return new Response(null, { status: 204 });
			}
			if (url === '/api/chats/1/messages/splice-delete' && init?.method === 'POST') {
				const body = JSON.parse(String(init.body ?? '{}')) as {
					leaf_id: number;
					floors: number[];
				};
				splicePayloads.push(body);
				if (body.floors.includes(99)) {
					return jsonResponse({ error: 'boom' }, 500);
				}
				return jsonResponse({ deleted_floors: [1], current_leaf_id: 12 });
			}
			if (url.startsWith('/api/chats/1')) {
				return jsonResponse(
					makeSampleChat([
						{ id: 10, floor: 0, role: 'assistant', content: 'greeting' },
						{ id: 12, floor: 1, role: 'assistant', content: 'keep' }
					])
				);
			}
			if (url.startsWith('/api/variables')) return jsonResponse({});
			if (url.includes('/state/raw')) return jsonResponse({ data: {}, schema: null });
			if (url.includes('/lorebooks')) return jsonResponse([]);
			if (url.startsWith('/api/characters/')) return jsonResponse({ id: 10, name: 'Alice' });
			return jsonResponse({});
		};

		const deleted: unknown[] = [];
		const bindings = host.createIframeBindings({ iframeId: 'iframe-a2-del', floor: 0 });
		const eventOn = bindings.eventOn as (ev: string, fn: (...a: unknown[]) => void) => void;
		eventOn(tavern_events.MESSAGE_DELETED, (floor) => deleted.push(floor));

		const deleteChatMessages = bindings.deleteChatMessages as (
			ids: number[],
			opt?: { refresh?: string }
		) => Promise<void>;
		await deleteChatMessages([0, 1, 2], { refresh: 'none' });

		assert.equal(legacyDeleteCalls, 0);
		assert.deepEqual(splicePayloads, [{ leaf_id: 12, floors: [1, 2] }]);
		assert.deepEqual(deleted, [1]);

		// Verify 500 failure records a writeFailure without emitting MESSAGE_DELETED
		fetchHandler = (url, init) => {
			if (url === '/api/chats/1/messages/splice-delete' && init?.method === 'POST') {
				return jsonResponse({ error: 'boom' }, 500);
			}
			if (url.startsWith('/api/chats/1')) {
				return jsonResponse(makeSampleChat([{ id: 10, floor: 0, role: 'assistant', content: 'g' }]));
			}
			if (url.startsWith('/api/variables')) return jsonResponse({});
			if (url.includes('/state/raw')) return jsonResponse({ data: {}, schema: null });
			if (url.includes('/lorebooks')) return jsonResponse([]);
			if (url.startsWith('/api/characters/')) return jsonResponse({ id: 10, name: 'Alice' });
			return jsonResponse({});
		};
		await deleteChatMessages([1], { refresh: 'none' });
		assert.deepEqual(deleted, [1]);
		assert.equal(compatReport.snapshot().writeFailures.length, 1);
		host.unregisterIframe('iframe-a2-del');
	});
});

describe('A3: injectPrompts, SillyTavern context parity, and Mvu', () => {
	it('injectPrompts returns uninject handle and defers once removal until finishGenerationInjects', () => {
		const host = installCompatHost();
		setupMockChat(host, []);

		const handle = host.injectPrompts([
			{ id: 'once-a', role: 'system', content: 'temp once', once: true },
			{ id: 'perm-b', role: 'system', content: 'persistent' }
		]);
		assert.equal(typeof handle.uninject, 'function');

		const first = host.consumeInjectedPrompts();
		assert.equal(first.length, 2);

		// Still present while generation is in flight
		const second = host.consumeInjectedPrompts();
		assert.equal(second.length, 2);

		// Inject a new once prompt during generation; finishGenerationInjects must keep it
		host.injectPrompts([{ id: 'once-c', role: 'user', content: 'next turn' }], { once: true });
		host.finishGenerationInjects();

		const afterFinish = host.consumeInjectedPrompts();
		assert.deepEqual(
			afterFinish.map((p) => p.content),
			['persistent', 'next turn']
		);

		host.finishGenerationInjects();
		handle.uninject();
		assert.deepEqual(host.consumeInjectedPrompts(), []);
	});

	it('unifies SillyTavern.getContext() between top window and iframe and installs window.Mvu', () => {
		const host = installCompatHost();
		setupMockChat(host, [{ id: 1, floor: 0, role: 'assistant', content: 'hi' }]);

		assert.ok(windowObj.Mvu, 'window.Mvu should be installed by installCompatHost()');

		const topCtx = (
			windowObj.SillyTavern as { getContext: () => Record<string, unknown> }
		).getContext();
		const bindings = host.createIframeBindings({ iframeId: 'iframe-a3-ctx', floor: 0 });
		const iframeCtx = (
			bindings.SillyTavern as { getContext: () => Record<string, unknown> }
		).getContext();

		assert.equal(topCtx.characterId, '0');
		assert.equal(iframeCtx.characterId, '0');
		assert.deepEqual(iframeCtx.characters, topCtx.characters);
		assert.equal(topCtx.eventTypes, st_event_types);
		assert.equal(topCtx.event_types, st_event_types);
		assert.equal(iframeCtx.eventTypes, st_event_types);
		assert.equal(iframeCtx.event_types, st_event_types);

		for (const ctx of [topCtx, iframeCtx]) {
			const es = ctx.eventSource as Record<string, unknown>;
			for (const method of ['on', 'once', 'off', 'removeListener', 'emit', 'emitAndWait']) {
				assert.equal(typeof es[method], 'function');
			}
		}

		// When stCharacter is missing, characterId is undefined on both
		host.cache.stCharacter = null;
		const topNoChar = (
			windowObj.SillyTavern as { getContext: () => Record<string, unknown> }
		).getContext();
		const iframeNoChar = (
			bindings.SillyTavern as { getContext: () => Record<string, unknown> }
		).getContext();
		assert.equal(topNoChar.characterId, undefined);
		assert.equal(iframeNoChar.characterId, undefined);
		host.unregisterIframe('iframe-a3-ctx');
	});

	it('matches upstream MVU_EVENTS, default scope, non-emitting replaceMvuData, and scope validation', async () => {
		assert.equal(MVU_EVENTS.VARIABLE_INITIALIZED, 'mag_variable_initialized');
		assert.equal(MVU_EVENTS.SINGLE_VARIABLE_UPDATED, 'mag_variable_updated');

		const cache = new CompatSyncCache();
		cache.chatId = 1;
		cache.characterDetail = { name: 'Alice' } as never;
		cache.variables = {
			global: {},
			character: {},
			chat: { stat_data: { gold: 10 } },
			preset: {},
			extensions: {},
			scripts: {}
		};
		cache.floors = [
			{
				dbId: 1,
				message_id: 0,
				name: 'Alice',
				role: 'assistant',
				is_hidden: false,
				message: 'hello',
				data: { stat_data: { hp: 100 } },
				compatVars: {},
				hasStatData: true,
				extra: {},
				swipe_id: 0,
				swipes: ['hello'],
				swipes_data: [{ stat_data: { hp: 100 } }],
				swipeTotal: 1,
				siblingIds: [1]
			}
		];

		fetchHandler = () => jsonResponse({});

		const bus = new CompatEventBus();
		const mvu = createMvuGlobal(cache, bus, () => undefined);
		const emitted: Array<{ updated: unknown; prev: unknown }> = [];
		bus.on('test', MVU_EVENTS.VARIABLE_UPDATE_ENDED, (updated, prev) => {
			emitted.push({ updated, prev });
		});

		// Default scope is 'chat' and replaceMvuData is synchronous void without emitting MVU events (matching upstream)
		assert.deepEqual(mvu.getMvuData().stat_data, { gold: 10 });
		const msgReplaceRet = mvu.replaceMvuData(
			{ initialized_lorebooks: {}, stat_data: { hp: 50 }, display_data: {}, delta_data: {} },
			{ type: 'message', message_id: 0 }
		);
		const chatReplaceRet = mvu.replaceMvuData({
			initialized_lorebooks: {},
			stat_data: { gold: 25 },
			display_data: {},
			delta_data: {}
		});
		assert.equal(msgReplaceRet, undefined);
		assert.equal(chatReplaceRet, undefined);
		assert.equal(emitted.length, 0);
		assert.deepEqual(mvu.getMvuData({ type: 'message', message_id: 0 }).stat_data, { hp: 50 });
		assert.deepEqual(mvu.getMvuData({ type: 'chat' }).stat_data, { gold: 25 });
		// Missing display_data is NOT fabricated as a clone of stat_data
		assert.deepEqual(mvu.getMvuData({ type: 'message', message_id: 0 }).display_data, {});

		// Scope validation delegates to the same rules as getVariables/replaceVariables
		assert.throws(() => mvu.getMvuData({ type: 'preset' }), /No active preset/);
		assert.throws(
			() => mvu.replaceMvuData({ initialized_lorebooks: {}, stat_data: {} }, { type: 'extension' }),
			/extension_id is required/
		);
		assert.throws(
			() => mvu.getMvuData({ type: 'bogus' as never }),
			/Unsupported MVU variable scope/
		);
	});
});

describe('B2: 6-scope variables, compat_vars separation, multi-swipe, write queue, and stContext', () => {
	it('supports all 6 variable scopes with stable script IDs and no __script__ leakage into chat vars', async () => {
		const host = installCompatHost();
		setupMockChat(host, [{ id: 10, floor: 0, role: 'assistant', content: 'hi' }]);

		const puts: Array<{ url: string; body: Record<string, unknown> }> = [];
		fetchHandler = (url, init) => {
			if (init?.method === 'PUT' && url.startsWith('/api/variables')) {
				puts.push({ url, body: JSON.parse(String(init.body)) as Record<string, unknown> });
				return jsonResponse(JSON.parse(String(init.body)), 200, { 'X-Variable-Revision': '2' });
			}
			return jsonResponse({}, 200, { 'X-Variable-Revision': '1' });
		};

		const bindings = host.createIframeBindings({
			iframeId: 'script-7',
			scriptId: 'script-7',
			scriptName: 'MyHelper'
		});
		const getVariables = bindings.getVariables as (opt?: unknown) => Record<string, unknown>;
		const replaceVariables = bindings.replaceVariables as (
			v: Record<string, unknown>,
			opt?: unknown
		) => void;
		const getAllVariables = bindings.getAllVariables as () => Record<string, unknown>;

		// preset throws when no preset is active
		assert.throws(() => getVariables({ type: 'preset' }), /No active preset/);
		assert.throws(() => replaceVariables({ p: 1 }, { type: 'preset' }), /No active preset/);

		// extension throws when extension_id is missing/empty
		assert.throws(() => getVariables({ type: 'extension' }), /extension_id/);
		assert.throws(() => getVariables({ type: 'extension', extension_id: '   ' }), /extension_id/);

		// Activate preset and write preset, extension, and script scopes
		host.cache.activePresetId = 9;
		replaceVariables({ temp: 0.7 }, { type: 'preset' });
		replaceVariables({ extFlag: true }, { type: 'extension', extension_id: 'my.ext' });
		replaceVariables({ counter: 3 }, { type: 'script' });
		await host.flushWrites();

		assert.deepEqual(getVariables({ type: 'preset' }), { temp: 0.7 });
		assert.deepEqual(getVariables({ type: 'extension', extension_id: 'my.ext' }), {
			extFlag: true
		});
		assert.deepEqual(getVariables({ type: 'script' }), { counter: 3 });

		// No __script__.* leakage in chat scope or getAllVariables()
		assert.deepEqual(host.cache.variables.chat, { existing: 'keep-me' });
		const all = getAllVariables();
		assert.equal(all.existing, 'keep-me');
		assert.equal(all.g, 1);
		assert.equal(all.c, 2);
		assert.equal('__script__.script-7' in all, false);

		assert.ok(puts.some((p) => p.url.includes('scope=preset') && p.url.includes('owner=9')));
		assert.ok(puts.some((p) => p.url.includes('scope=extension') && p.url.includes('key=my.ext')));
		assert.ok(
			puts.some(
				(p) =>
					p.url.includes('scope=script') &&
					p.url.includes('owner=1') &&
					p.url.includes('key=script-7')
			)
		);
		host.unregisterIframe('script-7');
	});

	it('separates message compat_vars from stat_data, throws on OOB message_id, and skips system on latest', async () => {
		const host = installCompatHost();
		setupMockChat(host, [
			{ id: 10, floor: 0, role: 'assistant', content: 'first' },
			{ id: 11, floor: 1, role: 'system', content: 'sys note' }
		]);
		host.cache.floors[0].compatVars = { custom_key: 'hello' };
		host.cache.floors[0].data = { custom_key: 'hello', stat_data: { hp: 80 } };
		host.cache.floors[0].hasStatData = true;

		const compatPuts: Array<{ id: string; body: unknown }> = [];
		const statePuts: Array<{ id: string; body: unknown }> = [];
		fetchHandler = (url, init) => {
			if (init?.method === 'PUT' && url.endsWith('/compat-vars')) {
				compatPuts.push({ id: url, body: JSON.parse(String(init.body)) });
				return jsonResponse(JSON.parse(String(init.body)));
			}
			if (init?.method === 'PUT' && url.endsWith('/state/raw')) {
				statePuts.push({ id: url, body: JSON.parse(String(init.body)) });
				return jsonResponse({ data: JSON.parse(String(init.body)).data, schema: null });
			}
			return jsonResponse({});
		};

		const stateEvents: Array<{ floor: number; data: Record<string, unknown> }> = [];
		const varEvents: Array<{ scope: string; data: Record<string, unknown> }> = [];
		host.setHooks({
			onStateChanged: (floor, data) => stateEvents.push({ floor, data }),
			onVariablesChanged: (scope, data) => varEvents.push({ scope, data })
		});

		const bindings = host.createIframeBindings({ iframeId: 'script-msg-test', scriptId: 's1' });
		const getVariables = bindings.getVariables as (opt?: unknown) => Record<string, unknown>;
		const replaceVariables = bindings.replaceVariables as (
			v: Record<string, unknown>,
			opt?: unknown
		) => void;

		// 'latest' skips system floor #1 and resolves floor #0
		assert.deepEqual(getVariables({ type: 'message', message_id: 'latest' }), {
			custom_key: 'hello',
			stat_data: { hp: 80 }
		});
		assert.deepEqual(getVariables({ type: 'message' }), {
			custom_key: 'hello',
			stat_data: { hp: 80 }
		});

		// OOB numeric message_id throws
		assert.throws(() => getVariables({ type: 'message', message_id: 2 }), /out of range/);
		assert.throws(() => getVariables({ type: 'message', message_id: -3 }), /out of range/);
		assert.throws(
			() => replaceVariables({ x: 1 }, { type: 'message', message_id: 5 }),
			/out of range/
		);

		// Writing arbitrary key ONLY writes compat-vars, NOT state/raw
		replaceVariables({ arbitrary: 'val', stat_data: { hp: 80 } }, { type: 'message' });
		await host.flushWrites();
		assert.equal(compatPuts.length, 1);
		assert.deepEqual(compatPuts[0].body, { arbitrary: 'val' });
		assert.equal(statePuts.length, 0);

		// Writing changed stat_data writes state/raw and fires onStateChanged
		replaceVariables({ arbitrary: 'val', stat_data: { hp: 65 } }, { type: 'message' });
		await host.flushWrites();
		assert.equal(statePuts.length, 1);
		assert.deepEqual(statePuts[0].body, { data: { hp: 65 } });
		assert.deepEqual(stateEvents, [{ floor: 0, data: { hp: 65 } }]);

		// Writing without stat_data does NOT touch state/raw
		replaceVariables({ only_compat: 123 }, { type: 'message' });
		await host.flushWrites();
		assert.equal(statePuts.length, 1);
		assert.deepEqual(compatPuts[1].body, { only_compat: 123 });

		// Chat var mutation fires onVariablesChanged
		replaceVariables({ foo: 'bar' }, { type: 'chat' });
		await host.flushWrites();
		assert.deepEqual(varEvents, [{ scope: 'chat', data: { foo: 'bar' } }]);
		host.unregisterIframe('script-msg-test');
	});

	it('loads real multi-swipe arrays from GET /api/chats/:id?include_swipes=1', async () => {
		const cache = new CompatSyncCache();
		let requestedUrl = '';
		fetchHandler = (url) => {
			if (url.includes('/lorebooks')) return jsonResponse([]);
			if (url.endsWith('/compat-bootstrap')) return jsonResponse({});
			if (url.startsWith('/api/chats/42')) {
				requestedUrl = url;
				return jsonResponse({
					id: 42,
					character_id: 10,
					character_name: 'Alice',
					persona_name: 'Bob',
					messages: [
						{
							id: 201,
							floor: 0,
							role: 'assistant',
							content: 'swipe B',
							swipe: { index: 2, total: 2, siblings: [200, 201] },
							swipes: [
								{
									id: 200,
									content: 'swipe A',
									compat_vars: { tag: 'a' },
									state_data: { hp: 100 }
								},
								{
									id: 201,
									content: 'swipe B',
									compat_vars: { tag: 'b' },
									state_data: { hp: 90 }
								}
							]
						}
					]
				});
			}
			if (url.startsWith('/api/characters/10')) return jsonResponse({ id: 10, name: 'Alice' });
			if (url.startsWith('/api/variables'))
				return jsonResponse({}, 200, { 'X-Variable-Revision': '1' });
			if (url.includes('/lorebooks')) return jsonResponse([]);
			return jsonResponse({});
		};

		await cache.load(42);
		assert.equal(requestedUrl, '/api/chats/42?include_swipes=1');
		assert.equal(cache.floors.length, 1);
		assert.equal(cache.floors[0].swipe_id, 1);
		assert.deepEqual(cache.floors[0].swipes, ['swipe A', 'swipe B']);
		assert.deepEqual(cache.floors[0].swipes_data, [
			{ tag: 'a', stat_data: { hp: 100 } },
			{ tag: 'b', stat_data: { hp: 90 } }
		]);
		assert.deepEqual(cache.getMessageVars(0), { tag: 'b', stat_data: { hp: 90 } });
	});

	it('serializes per-key variable writes strictly in FIFO order with revision tracking', async () => {
		const cache = new CompatSyncCache();
		cache.chatId = 1;
		cache.characterId = 10;

		const timeline: string[] = [];
		const seenRevs: Array<string | null> = [];
		let revCounter = 1;

		fetchHandler = async (url, init) => {
			if (init?.method === 'PUT' && url.startsWith('/api/variables')) {
				const body = JSON.parse(String(init.body)) as { seq: number };
				const u = new URL(url, 'http://localhost');
				seenRevs.push(u.searchParams.get('expected_revision'));
				timeline.push(`start-${body.seq}`);
				await new Promise((r) => setTimeout(r, body.seq === 1 ? 25 : 5));
				timeline.push(`end-${body.seq}`);
				revCounter += 1;
				return jsonResponse(body, 200, { 'X-Variable-Revision': String(revCounter) });
			}
			return jsonResponse({});
		};

		void cache.setScopedVars('chat', { seq: 1 });
		void cache.setScopedVars('chat', { seq: 2 });
		void cache.setScopedVars('chat', { seq: 3 });
		await cache.flushWrites();

		assert.deepEqual(timeline, ['start-1', 'end-1', 'start-2', 'end-2', 'start-3', 'end-3']);
		assert.deepEqual(seenRevs, [null, '2', '3']);
	});

	it('migrates legacy localStorage extensionSettings and chatMetadata to backend on first load', async () => {
		const host = installCompatHost();
		storage.set('at_st_extension_settings', JSON.stringify({ theme: 'dark' }));
		storage.set('at_st_chat_metadata_99', JSON.stringify({ note: 'migrated' }));

		const puts: Array<{ url: string; body: Record<string, unknown> }> = [];
		fetchHandler = (url, init) => {
			if (url.startsWith('/api/variables') && init?.method === 'PUT') {
				const body = JSON.parse(String(init.body)) as Record<string, unknown>;
				puts.push({ url, body });
				return jsonResponse(body);
			}
			return jsonResponse({});
		};

		await host.topST.setChat(99);
		const ctx = (
			windowObj.SillyTavern as { getContext: () => Record<string, unknown> }
		).getContext();
		assert.deepEqual(ctx.extensionSettings, { theme: 'dark' });
		assert.deepEqual(ctx.chatMetadata, { note: 'migrated' });
		assert.ok(
			puts.some(
				(p) =>
					p.url.includes('scope=extension') &&
					p.url.includes('key=__st_extension_settings__') &&
					p.body.theme === 'dark'
			)
		);
		assert.ok(
			puts.some(
				(p) =>
					p.url.includes('scope=chat') &&
					p.url.includes('owner=99') &&
					p.url.includes('key=__st_chat_metadata__') &&
					p.body.note === 'migrated'
			)
		);
	});
});

describe('B3 Frontend: replaceWorldbook void return and Worldbook CRUD APIs', () => {
	it('returns void from replaceWorldbook, array from updateWorldbookWith, and implements CRUD APIs', async () => {
		const host = installCompatHost();
		setupMockChat(host, []);

		let nextBookId = 10;
		let nextEntryId = 100;
		const books: Array<{
			id: number;
			name: string;
			character_id: number | null;
			entry_count: number;
			chat_count: number;
			created_at: string;
			updated_at: string;
			report: Record<string, unknown>;
		}> = [];
		const entriesByBook = new Map<number, Array<Record<string, unknown>>>();
		let boundBookIds: number[] = [];

		fetchHandler = (url, init) => {
			const method = init?.method ?? 'GET';
			if (url === '/api/lorebooks' && method === 'GET') {
				return jsonResponse(books);
			}
			if (url === '/api/lorebooks' && method === 'POST') {
				const body = JSON.parse(String(init?.body ?? '{}')) as { name: string };
				const b = {
					id: nextBookId++,
					name: body.name,
					character_id: null,
					entry_count: 0,
					chat_count: 0,
					created_at: '',
					updated_at: '',
					report: {}
				};
				books.push(b);
				entriesByBook.set(b.id, []);
				return jsonResponse(b, 201);
			}
			const bookMatch = /^\/api\/lorebooks\/(\d+)$/.exec(url);
			if (bookMatch && method === 'DELETE') {
				const bid = Number(bookMatch[1]);
				const idx = books.findIndex((b) => b.id === bid);
				if (idx !== -1) books.splice(idx, 1);
				entriesByBook.delete(bid);
				boundBookIds = boundBookIds.filter((id) => id !== bid);
				return jsonResponse({ ok: true });
			}
			const entriesMatch = /^\/api\/lorebooks\/(\d+)\/entries$/.exec(url);
			if (entriesMatch) {
				const bid = Number(entriesMatch[1]);
				const list = entriesByBook.get(bid) ?? [];
				if (method === 'GET') return jsonResponse(list);
				if (method === 'POST') {
					const body = JSON.parse(String(init?.body ?? '{}')) as Record<string, unknown>;
					const row = {
						id: nextEntryId++,
						lorebook_id: bid,
						source_uid: Number(body.source_uid ?? 0),
						title: String(body.title ?? ''),
						content: String(body.content ?? ''),
						keys: (body.keys as string[]) ?? [],
						secondary_keys: (body.secondary_keys as string[]) ?? [],
						constant: Boolean(body.constant),
						enabled: body.enabled !== false,
						zone: 'search',
						position: Number(body.position ?? 0),
						order: Number(body.order ?? 100),
						has_ejs: false,
						mvu_role: '',
						st_config: body.st_config ?? null
					};
					list.push(row);
					entriesByBook.set(bid, list);
					return jsonResponse(row, 201);
				}
			}
			const patchEntryMatch = /^\/api\/lore-entries\/(\d+)$/.exec(url);
			if (patchEntryMatch) {
				const eid = Number(patchEntryMatch[1]);
				if (method === 'DELETE') {
					for (const [bid, list] of entriesByBook.entries()) {
						const idx = list.findIndex((e) => e.id === eid);
						if (idx !== -1) {
							list.splice(idx, 1);
							entriesByBook.set(bid, list);
							return jsonResponse({ ok: true });
						}
					}
				}
				if (method === 'PATCH') {
					const patch = JSON.parse(String(init?.body ?? '{}')) as Record<string, unknown>;
					for (const list of entriesByBook.values()) {
						const row = list.find((e) => e.id === eid);
						if (row) {
							Object.assign(row, patch);
							return jsonResponse(row);
						}
					}
				}
			}
			if (url === '/api/chats/1/lorebooks') {
				if (method === 'PUT') {
					const body = JSON.parse(String(init?.body ?? '{}')) as { ids: number[] };
					boundBookIds = [...(body.ids ?? [])];
				}
				return jsonResponse(
					boundBookIds.map((id, i) => ({
						id,
						name: books.find((b) => b.id === id)?.name ?? '',
						position: i,
						created_at: '',
						updated_at: ''
					}))
				);
			}
			return jsonResponse({});
		};

		const loreUpdates: number[] = [];
		host.setHooks({
			onLorebooksChange: (next) => loreUpdates.push(next.length)
		});

		const bindings = host.createIframeBindings({ iframeId: 'script-wb-test', scriptId: 'swb' });
		const createWorldbook = bindings.createWorldbook as (
			name: string,
			entries?: unknown[]
		) => Promise<boolean>;
		const createOrReplaceWorldbook = bindings.createOrReplaceWorldbook as (
			name: string,
			entries?: unknown[]
		) => Promise<boolean>;
		const getWorldbookNames = bindings.getWorldbookNames as () => string[];
		const getChatWorldbookName = bindings.getChatWorldbookName as () => string | null;
		const rebindChatWorldbook = bindings.rebindChatWorldbook as (
			name: string | null
		) => Promise<void>;
		const getWorldbook = bindings.getWorldbook as (
			name: string
		) => Promise<Array<Record<string, unknown>>>;
		const replaceWorldbook = bindings.replaceWorldbook as (
			name: string,
			entries: unknown[]
		) => Promise<unknown>;
		const updateWorldbookWith = bindings.updateWorldbookWith as (
			name: string,
			fn: (entries: Array<Record<string, unknown>>) => unknown[]
		) => Promise<Array<Record<string, unknown>>>;
		const createWorldbookEntries = bindings.createWorldbookEntries as (
			name: string,
			entries: unknown[]
		) => Promise<{ worldbook: unknown[]; new_entries: Array<{ uid: number; name: string }> }>;
		const deleteWorldbookEntries = bindings.deleteWorldbookEntries as (
			name: string,
			pred: (e: { name: string }) => boolean
		) => Promise<{ worldbook: Array<{ name: string }>; deleted_entries: Array<{ name: string }> }>;
		const deleteWorldbook = bindings.deleteWorldbook as (name: string) => Promise<boolean>;

		// createWorldbook
		assert.equal(
			await createWorldbook('BookA', [
				{
					name: 'E1',
					content: 'c1',
					strategy: {
						type: 'selective',
						keys: ['k1'],
						keys_secondary: { logic: 'and_all', keys: [] },
						scan_depth: 3
					},
					position: { type: 'at_depth', role: 'user', depth: 2, order: 50 }
				}
			]),
			true
		);
		assert.equal(await createWorldbook('BookA'), false);
		assert.deepEqual(getWorldbookNames(), ['BookA']);

		// rebindChatWorldbook + getChatWorldbookName
		assert.equal(getChatWorldbookName(), null);
		await rebindChatWorldbook('BookA');
		assert.equal(getChatWorldbookName(), 'BookA');

		// The character's own book stays bound and is never handed out as the chat's book.
		const charBookId = books[0].id;
		host.cache.characterDetail = {
			...(host.cache.characterDetail ?? {}),
			lorebook_id: charBookId
		} as typeof host.cache.characterDetail;
		const rebindCurrent = bindings.rebindChatWorldbook as (
			chat: string,
			name: string | null
		) => Promise<void>;
		const getOrCreate = bindings.getOrCreateChatWorldbook as (
			chat: 'current',
			name?: string
		) => Promise<string>;
		assert.equal(getChatWorldbookName(), null);
		assert.equal(await getOrCreate('current', 'Notes'), 'Notes');
		assert.deepEqual(boundBookIds, [charBookId, books[1].id]);
		assert.equal(getChatWorldbookName(), 'Notes');
		await createWorldbook('Notes2');
		await rebindCurrent('current', 'Notes2');
		assert.deepEqual(boundBookIds, [charBookId, books[2].id]);
		await assert.rejects(() => rebindCurrent('other chat', 'Notes'));
		await rebindCurrent('current', null);
		assert.deepEqual(boundBookIds, [charBookId]);
		await deleteWorldbook('Notes');
		await deleteWorldbook('Notes2');

		// Entry edits announce themselves once, and only when something changed.
		const updates: string[] = [];
		(bindings.eventOn as (ev: string, fn: (name: string) => void) => unknown)(
			'worldinfo_updated',
			(name) => updates.push(name)
		);
		await updateWorldbookWith('BookA', (entries) => entries);
		assert.deepEqual(updates, []);
		await updateWorldbookWith('BookA', (entries) =>
			entries.map((e) => ({ ...e, enabled: false }))
		);
		assert.deepEqual(updates, ['BookA']);

		// createOrReplaceWorldbook: true when created, false when replaced
		assert.equal(await createOrReplaceWorldbook('BookB', [{ name: 'B1', content: 'bc' }]), true);
		assert.equal(await createOrReplaceWorldbook('BookB', [{ name: 'B2', content: 'bc2' }]), false);
		assert.equal((await getWorldbook('BookB')).length, 1);

		// replaceWorldbook returns void
		const curA = await getWorldbook('BookA');
		const replaceRet = await replaceWorldbook('BookA', [{ ...curA[0], content: 'c1-updated' }]);
		assert.equal(replaceRet, undefined);

		// updateWorldbookWith returns updated WorldbookEntry[]
		const updatedA = await updateWorldbookWith('BookA', (entries) =>
			entries.map((e) => ({ ...e, name: 'E1-renamed' }))
		);
		assert.equal(updatedA.length, 1);
		assert.equal(updatedA[0].name, 'E1-renamed');
		assert.equal(updatedA[0].content, 'c1-updated');

		// createWorldbookEntries & deleteWorldbookEntries
		const added = await createWorldbookEntries('BookA', [
			{ name: 'E2', content: 'c2' },
			{ name: 'E3', content: 'c3' }
		]);
		assert.equal(added.new_entries.length, 2);
		assert.equal(added.worldbook.length, 3);

		const delRes = await deleteWorldbookEntries('BookA', (e) => e.name === 'E2');
		assert.deepEqual(
			delRes.deleted_entries.map((e) => e.name),
			['E2']
		);
		assert.deepEqual(
			delRes.worldbook.map((e) => e.name),
			['E1-renamed', 'E3']
		);

		// deleteWorldbook
		assert.equal(await deleteWorldbook('BookA'), true);
		assert.equal(await deleteWorldbook('BookA'), false);
		assert.equal(getChatWorldbookName(), null);
		assert.ok(loreUpdates.length >= 2);
		host.unregisterIframe('script-wb-test');
	});

	it('implements zero-cost message, version, character, and preset helpers', async () => {
		const host = installCompatHost();
		setupMockChat(host, [{ id: 101, floor: 0, role: 'assistant', content: 'hi' }]);

		fetchHandler = (url) => {
			if (url === '/api/presets/5/st-settings') {
				return jsonResponse({
					preset_settings_openai: 'MyPreset',
					prompts: [],
					prompt_order: []
				});
			}
			return jsonResponse({});
		};
		await host.topST.setPreset(5);

		const b = host.createIframeBindings({ iframeId: 'script-zero-cost', scriptId: 's0' });

		const getMessageId = b.getMessageId as (name: string) => number;
		const getIframeName = b.getIframeName as () => string;
		assert.equal(getIframeName(), 'script-zero-cost');
		assert.equal(getMessageId('at-frame-3-0-abc'), 3);
		assert.equal(getMessageId('TH-message--12--0'), 12);
		assert.throws(() => getMessageId(getIframeName()));

		const msgBindings = host.createIframeBindings({ iframeId: 'at-frame-4-1-xyz', floor: 4 });
		const msgIframeName = (msgBindings.getIframeName as () => string)();
		assert.equal(msgIframeName, 'at-frame-4-1-xyz');
		assert.equal((msgBindings.getMessageId as (name: string) => number)(msgIframeName), 4);
		host.unregisterIframe('at-frame-4-1-xyz');

		const getTavernHelperVersion = b.getTavernHelperVersion as () => string;
		const getTavernVersion = b.getTavernVersion as () => string;
		assert.equal(getTavernHelperVersion(), '4.13.1');
		assert.equal(getTavernVersion(), '1.19.1');

		const getCurrentCharacterId = b.getCurrentCharacterId as () => string | null;
		const getCharacterNames = b.getCharacterNames as () => string[];
		const getCharacterIds = b.getCharacterIds as () => string[];
		assert.equal(getCurrentCharacterId(), '/avatar.png');
		assert.deepEqual(getCharacterNames(), ['Alice']);
		assert.deepEqual(getCharacterIds(), ['/avatar.png']);

		const isPresetNormalPrompt = b.isPresetNormalPrompt as (p: unknown) => boolean;
		const isPresetSystemPrompt = b.isPresetSystemPrompt as (p: unknown) => boolean;
		const isPresetPlaceholderPrompt = b.isPresetPlaceholderPrompt as (p: unknown) => boolean;
		assert.equal(isPresetSystemPrompt({ id: 'main' }), true);
		assert.equal(isPresetSystemPrompt({ id: 'jailbreak' }), true);
		assert.equal(isPresetSystemPrompt({ id: 'chatHistory' }), false);
		assert.equal(isPresetPlaceholderPrompt({ id: 'worldInfoBefore' }), true);
		assert.equal(isPresetPlaceholderPrompt({ id: 'chatHistory' }), true);
		assert.equal(isPresetPlaceholderPrompt({ id: 'custom_1' }), false);
		assert.equal(isPresetNormalPrompt({ id: 'custom_1' }), true);
		assert.equal(isPresetNormalPrompt({ id: 'main' }), false);
		assert.equal(isPresetNormalPrompt({ id: 'scenario' }), false);
		assert.equal(isPresetNormalPrompt(null), false);

		const getLoadedPresetName = b.getLoadedPresetName as () => string;
		assert.equal(getLoadedPresetName(), 'MyPreset');

		assert.deepEqual(compatReport.snapshot().unimplemented, []);
		host.unregisterIframe('script-zero-cost');
	});

	it('delegates legacy lorebook APIs and remaining worldbook helpers cleanly', async () => {
		const host = installCompatHost();
		setupMockChat(host, [{ id: 101, floor: 0, role: 'assistant', content: 'hi' }]);

		let nextBookId = 1;
		let nextEntryId = 10;
		let books: Array<Record<string, unknown>> = [];
		const entriesByBook = new Map<number, Array<Record<string, unknown>>>();
		let boundBookIds: number[] = [];

		fetchHandler = (url, init) => {
			const method = init?.method ?? 'GET';
			if (url === '/api/lorebooks' && method === 'GET') {
				return jsonResponse(books);
			}
			if (url === '/api/lorebooks' && method === 'POST') {
				const body = JSON.parse(String(init?.body ?? '{}')) as { name: string };
				const created = {
					id: nextBookId++,
					created_at: '',
					updated_at: '',
					name: body.name,
					character_id: null,
					entry_count: 0,
					chat_count: 0,
					report: {}
				};
				books.push(created);
				entriesByBook.set(created.id as number, []);
				return jsonResponse(created);
			}
			const listMatch = /^\/api\/lorebooks\/(\d+)\/entries$/.exec(url);
			if (listMatch) {
				const bid = Number(listMatch[1]);
				if (method === 'GET') {
					return jsonResponse(entriesByBook.get(bid) ?? []);
				}
				if (method === 'POST') {
					const body = JSON.parse(String(init?.body ?? '{}')) as Record<string, unknown>;
					const row = {
						id: nextEntryId++,
						lorebook_id: bid,
						source_uid: 0,
						title: '',
						content: '',
						keys: [],
						secondary_keys: [],
						constant: false,
						enabled: true,
						zone: 'search',
						position: 0,
						order: 100,
						has_ejs: false,
						mvu_role: '',
						st_config: null,
						...body
					};
					const list = entriesByBook.get(bid) ?? [];
					list.push(row);
					entriesByBook.set(bid, list);
					return jsonResponse(row);
				}
			}
			const entryMatch = /^\/api\/lore-entries\/(\d+)$/.exec(url);
			if (entryMatch) {
				const eid = Number(entryMatch[1]);
				if (method === 'DELETE') {
					for (const [bid, list] of entriesByBook.entries()) {
						const idx = list.findIndex((e) => e.id === eid);
						if (idx !== -1) {
							list.splice(idx, 1);
							entriesByBook.set(bid, list);
							return jsonResponse({ ok: true });
						}
					}
				}
				if (method === 'PATCH') {
					const patch = JSON.parse(String(init?.body ?? '{}')) as Record<string, unknown>;
					for (const list of entriesByBook.values()) {
						const row = list.find((e) => e.id === eid);
						if (row) {
							Object.assign(row, patch);
							return jsonResponse(row);
						}
					}
				}
			}
			if (url === '/api/chats/1/lorebooks') {
				if (method === 'PUT') {
					const body = JSON.parse(String(init?.body ?? '{}')) as { ids: number[] };
					boundBookIds = [...(body.ids ?? [])];
				}
				return jsonResponse(
					boundBookIds.map((id, i) => ({
						id,
						name: String(books.find((b) => b.id === id)?.name ?? ''),
						position: i,
						created_at: '',
						updated_at: ''
					}))
				);
			}
			return jsonResponse({});
		};

		host.cache.lorebooks = [];
		host.cache.chatLorebooks = [];
		const b = host.createIframeBindings({ iframeId: 'script-legacy-lb', scriptId: 'slb' });

		assert.deepEqual((b.getGlobalWorldbookNames as () => string[])(), []);

		const getOrCreateChatLorebook = b.getOrCreateChatLorebook as (name?: string) => Promise<string>;
		const chatBookName = await getOrCreateChatLorebook('ChatLB');
		assert.equal(chatBookName, 'ChatLB');
		assert.equal(
			await (b.getOrCreateChatWorldbook as (c: 'current') => Promise<string>)('current'),
			'ChatLB'
		);
		assert.deepEqual((b.getLorebooks as () => string[])(), ['ChatLB']);
		assert.equal((b.getChatLorebook as () => string | null)(), 'ChatLB');
		assert.equal((b.getCurrentCharPrimaryLorebook as () => string | null)(), 'ChatLB');

		const getCharLorebooks = b.getCharLorebooks as (opt?: {
			type?: 'all' | 'primary' | 'additional';
		}) => { primary: string | null; additional: string[] };
		assert.deepEqual(getCharLorebooks({ type: 'primary' }), { primary: 'ChatLB', additional: [] });
		assert.deepEqual(getCharLorebooks({ type: 'additional' }), { primary: null, additional: [] });

		// Create entries (legacy shape)
		const created = await (
			b.createLorebookEntries as (
				lb: string,
				entries: Array<Record<string, unknown>>
			) => Promise<{ entries: Array<Record<string, unknown>>; new_uids: number[] }>
		)('ChatLB', [
			{
				comment: 'Hero',
				content: 'Brave',
				keys: ['hero'],
				position: 'at_depth_as_user',
				depth: 2,
				group: 'g1',
				case_sensitive: true
			},
			{ comment: 'Villain', content: 'Evil', keys: ['villain'] }
		]);
		assert.equal(created.new_uids.length, 2);
		assert.equal(created.entries.length, 2);
		const [heroUid, villainUid] = created.new_uids;

		// Read back and verify legacy fields
		const listed = await (
			b.getLorebookEntries as (lb: string) => Promise<Array<Record<string, unknown>>>
		)('ChatLB');
		assert.equal(listed[0].comment, 'Hero');
		assert.equal(listed[0].position, 'at_depth_as_user');
		assert.equal(listed[0].depth, 2);
		assert.equal(listed[0].group, 'g1');
		assert.equal(listed[0].case_sensitive, true);
		assert.equal(listed[0].display_index, 0);

		// setLorebookEntries patches matching uids and leaves others untouched
		const patched = await (
			b.setLorebookEntries as (
				lb: string,
				entries: Array<Record<string, unknown>>
			) => Promise<Array<Record<string, unknown>>>
		)('ChatLB', [
			{ uid: heroUid, content: 'Very brave' },
			{ uid: 99999, content: 'Ignored' }
		]);
		assert.equal(patched.length, 2);
		assert.equal(patched[0].content, 'Very brave');
		assert.equal(patched[0].group, 'g1');
		assert.equal(patched[1].comment, 'Villain');

		// updateLorebookEntriesWith preserves unrelated st_config fields
		const updated = await (
			b.updateLorebookEntriesWith as (
				lb: string,
				fn: (e: Array<Record<string, unknown>>) => Array<Record<string, unknown>>
			) => Promise<Array<Record<string, unknown>>>
		)('ChatLB', (entries) => entries.map((e) => ({ ...e, enabled: e.uid === heroUid })));
		assert.equal(updated[0].enabled, true);
		assert.equal(updated[1].enabled, false);

		// replaceLorebookEntries replaces all entries
		await (
			b.replaceLorebookEntries as (
				lb: string,
				entries: Array<Record<string, unknown>>
			) => Promise<void>
		)('ChatLB', [{ uid: heroUid, comment: 'Hero', content: 'Replaced', keys: ['hero'] }]);
		const afterReplace = await (
			b.getLorebookEntries as (lb: string) => Promise<Array<Record<string, unknown>>>
		)('ChatLB');
		assert.equal(afterReplace.length, 1);
		assert.equal(afterReplace[0].content, 'Replaced');

		// deleteLorebookEntries
		const delNone = await (
			b.deleteLorebookEntries as (
				lb: string,
				uids: number[]
			) => Promise<{ entries: Array<Record<string, unknown>>; delete_occurred: boolean }>
		)('ChatLB', [villainUid]);
		assert.equal(delNone.delete_occurred, false);
		const delHit = await (
			b.deleteLorebookEntries as (
				lb: string,
				uids: number[]
			) => Promise<{ entries: Array<Record<string, unknown>>; delete_occurred: boolean }>
		)('ChatLB', [heroUid]);
		assert.equal(delHit.delete_occurred, true);
		assert.equal(delHit.entries.length, 0);

		// setChatLorebook(null)
		await (b.setChatLorebook as (lb: string | null) => Promise<void>)(null);
		assert.equal((b.getChatLorebook as () => string | null)(), null);

		// Settings defaults & unimplemented write/rebind stubs
		const settings = (b.getLorebookSettings as () => Record<string, unknown>)();
		assert.deepEqual(settings.selected_global_lorebooks, []);
		assert.equal(compatReport.snapshot().unimplemented.length, 0);

		(b.setLorebookSettings as (s: Record<string, unknown>) => void)({ scan_depth: 5 });
		await (b.rebindCharWorldbooks as (c: string, w: Record<string, unknown>) => Promise<void>)(
			'current',
			{
				primary: 'ChatLB',
				additional: []
			}
		);
		await (b.setCurrentCharLorebooks as (w: Record<string, unknown>) => Promise<void>)({
			primary: 'ChatLB'
		});
		const unimpl = compatReport.snapshot().unimplemented.map((u) => u.api);
		assert.ok(unimpl.includes('setLorebookSettings'));
		assert.ok(
			unimpl.some((name) => name.startsWith('rebindCharWorldbooks (additional binds to current chat only')),
			`Expected ADR-0004 note for rebindCharWorldbooks additional, got: ${JSON.stringify(unimpl)}`
		);
		assert.ok(!unimpl.includes('setCurrentCharLorebooks'));

		host.unregisterIframe('script-legacy-lb');
	});

	it('returns read-only tavern regexes from full per-scope cache mapped to upstream TavernRegex shape', async () => {
		const host = installCompatHost();
		setupMockChat(host, [{ id: 101, floor: 0, role: 'assistant', content: 'hi' }]);

		const globalList = [
			{
				id: 4,
				scope: 'global',
				owner_id: 0,
				name: 'GlobalRule',
				find_regex: '/d/g',
				replace_string: 'D',
				trim_strings: [],
				placement: [2],
				display_only: true,
				prompt_only: true,
				min_depth: null,
				max_depth: null,
				disabled: false,
				run_on_edit: false,
				substitute_regex: 0,
				order: 0
			}
		];
		const presetList = [
			{
				id: 3,
				scope: 'preset',
				owner_id: 5,
				name: 'PresetPromptOnlyRule',
				find_regex: '/c/g',
				replace_string: 'C',
				trim_strings: [],
				placement: [3, 6],
				display_only: false,
				prompt_only: true,
				min_depth: null,
				max_depth: null,
				disabled: false,
				run_on_edit: false,
				substitute_regex: 0,
				order: 0
			}
		];
		const charList = [
			{
				id: 2,
				scope: 'character',
				owner_id: 10,
				name: 'CharRule2',
				find_regex: '/b/g',
				replace_string: 'B',
				trim_strings: ['x'],
				placement: [2, 5],
				display_only: true,
				prompt_only: false,
				min_depth: 0,
				max_depth: 5,
				disabled: false,
				run_on_edit: true,
				substitute_regex: 0,
				order: 2
			},
			{
				id: 1,
				scope: 'character',
				owner_id: 10,
				name: 'CharDisabledRule1',
				find_regex: '/a/g',
				replace_string: 'A',
				trim_strings: [],
				placement: [1],
				display_only: false,
				prompt_only: false,
				min_depth: null,
				max_depth: null,
				disabled: true,
				run_on_edit: false,
				substitute_regex: 0,
				order: 1
			}
		];

		fetchHandler = (url) => {
			if (url === '/api/chats/1?include_swipes=1') {
				// Simulate backend display.regex filtering out disabled & prompt-only rules.
				return jsonResponse({
					...makeSampleChat([{ id: 101, floor: 0, role: 'assistant', content: 'hi' }]),
					display: {
						char_name: 'Alice',
						user_name: 'Bob',
						regex: [globalList[0], charList[0]]
					}
				});
			}
			if (url === '/api/characters/10') {
				return jsonResponse({ id: 10, name: 'Alice', avatar: '/avatar.png' });
			}
			if (url === '/api/regex?scope=global&owner=0') {
				return jsonResponse(globalList);
			}
			if (url === '/api/regex?scope=character&owner=10') {
				return jsonResponse(charList);
			}
			if (url === '/api/regex?scope=preset&owner=5') {
				return jsonResponse(presetList);
			}
			if (url === '/api/presets/5/st-settings') {
				return jsonResponse({
					preset_settings_openai: 'MyPreset',
					prompts: [],
					prompt_order: []
				});
			}
			if (url.startsWith('/api/chats/1/lorebooks') || url === '/api/lorebooks') {
				return jsonResponse([]);
			}
			return jsonResponse({});
		};

		host.cache.activePresetId = null;
		await host.cache.load(1);
		await host.setActivePreset(5);

		const b = host.createIframeBindings({ iframeId: 'script-regex-test', scriptId: 'srx' });
		assert.equal((b.isCharacterTavernRegexesEnabled as () => boolean)(), true);

		const getTavernRegexes = b.getTavernRegexes as (opt?: {
			type: string;
			name?: string;
		}) => Array<Record<string, unknown>>;

		const charRules = getTavernRegexes({ type: 'character', name: 'current' });
		assert.deepEqual(
			charRules.map((r) => r.script_name),
			['CharDisabledRule1', 'CharRule2']
		);
		assert.equal(charRules[0].id, '1');
		assert.equal(charRules[0].enabled, false);
		assert.deepEqual(charRules[0].destination, { display: true, prompt: true });
		assert.deepEqual(charRules[0].source, {
			user_input: true,
			ai_output: false,
			slash_command: false,
			world_info: false,
			reasoning: false
		});
		assert.deepEqual(charRules[1].destination, { display: true, prompt: false });
		assert.deepEqual(charRules[1].source, {
			user_input: false,
			ai_output: true,
			slash_command: false,
			world_info: true,
			reasoning: false
		});
		assert.deepEqual(charRules[1].trim_strings, ['x']);
		assert.equal(charRules[1].min_depth, 0);
		assert.equal(charRules[1].max_depth, 5);
		assert.equal(charRules[1].run_on_edit, true);

		assert.deepEqual(getTavernRegexes({ type: 'character', name: 'OtherChar' }), []);

		const presetRules = getTavernRegexes({ type: 'preset', name: 'in_use' });
		assert.equal(presetRules.length, 1);
		assert.equal(presetRules[0].script_name, 'PresetPromptOnlyRule');
		assert.deepEqual(presetRules[0].destination, { display: false, prompt: true });
		assert.deepEqual(presetRules[0].source, {
			user_input: false,
			ai_output: false,
			slash_command: true,
			world_info: false,
			reasoning: true
		});

		const globalRules = getTavernRegexes({ type: 'global' });
		assert.equal(globalRules.length, 1);
		assert.deepEqual(globalRules[0].destination, { display: true, prompt: true });

		// No option -> all scopes in canonical order: global -> preset -> character, then order, then id.
		assert.deepEqual(
			getTavernRegexes().map((r) => r.script_name),
			['GlobalRule', 'PresetPromptOnlyRule', 'CharDisabledRule1', 'CharRule2']
		);

		host.unregisterIframe('script-regex-test');
	});

	it('aborts active compat generations and calls onStopGeneration hook', async () => {
		const host = installCompatHost();
		setupMockChat(host, [{ id: 101, floor: 0, role: 'assistant', content: 'hi' }]);

		let hostStopped = 0;
		host.setHooks({
			onStopGeneration: () => {
				hostStopped++;
				return true;
			}
		});

		fetchHandler = (_url, init) =>
			new Promise<Response>((_resolve, reject) => {
				const signal = init?.signal;
				if (signal?.aborted) {
					reject(new DOMException('Aborted', 'AbortError'));
					return;
				}
				signal?.addEventListener('abort', () => {
					reject(new DOMException('Aborted', 'AbortError'));
				});
			});

		const b = host.createIframeBindings({ iframeId: 'script-stop-test', scriptId: 'sst' });
		const generate = b.generate as (cfg: {
			generation_id?: string;
			user_input?: string;
		}) => Promise<string>;
		const stopGenerationById = b.stopGenerationById as (id: string) => boolean;
		const stopAllGeneration = b.stopAllGeneration as () => boolean;

		assert.equal(stopGenerationById('nonexistent'), false);

		const p1 = generate({ generation_id: 'g-1', user_input: 'hello' });
		await Promise.resolve();
		assert.equal(stopGenerationById('g-1'), true);
		await assert.rejects(() => p1, { name: 'AbortError' });
		assert.equal(stopGenerationById('g-1'), false);

		const p2 = generate({ generation_id: 'g-2', user_input: 'world' });
		await Promise.resolve();
		assert.equal(stopAllGeneration(), true);
		assert.equal(hostStopped, 1);
		await assert.rejects(() => p2, { name: 'AbortError' });

		host.setHooks({});
		assert.equal(stopAllGeneration(), false);
		host.unregisterIframe('script-stop-test');
	});
});

describe('W4 11a: CompatSyncCache bootstrap, metadata, swipes_info, and currentLeafId', () => {
	it('loads compat-bootstrap in parallel, falls back to empty defaults on error, and refreshes safely', async () => {
		const cache = new CompatSyncCache();
		assert.deepEqual(cache.bootstrap, {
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
		});

		// refreshBootstrap is a no-op before any chat is loaded
		let bootstrapCalls = 0;
		fetchHandler = (url) => {
			if (url.endsWith('/compat-bootstrap')) {
				bootstrapCalls++;
				return jsonResponse({});
			}
			return jsonResponse({});
		};
		await cache.refreshBootstrap();
		assert.equal(bootstrapCalls, 0);

		const sampleBootstrap = {
			personas: [{ id: 1, name: 'Bob', description: 'Hero', avatar_url: '/p.png' }],
			current_persona_id: 1,
			presets: [{ id: 7, name: 'Main', kind: 'writing', builtin: false, has_raw: true }],
			in_use_preset_id: 7,
			in_use_preset_raw: { temperature: 0.8 },
			writing_presets_raw: { Main: { temperature: 0.8 } },
			profiles: ['Default'],
			background_profile: 'BgProfile',
			characters: [{ id: 10, name: 'Alice', avatar: '/a.png' }],
			script_trees: { character: [], preset: [] },
			era: false
		};

		let failBootstrap = false;
		fetchHandler = (url) => {
			if (url === '/api/chats/55/compat-bootstrap') {
				bootstrapCalls++;
				return failBootstrap
					? jsonResponse({ error: 'boom' }, 500)
					: jsonResponse(sampleBootstrap);
			}
			if (url.startsWith('/api/chats/55?')) {
				return jsonResponse({
					id: 55,
					character_id: 10,
					character_name: 'Alice',
					persona_name: 'Bob',
					current_leaf_id: 300,
					messages: []
				});
			}
			if (url.startsWith('/api/characters/10')) return jsonResponse({ id: 10, name: 'Alice' });
			if (url.startsWith('/api/variables')) return jsonResponse({});
			if (url.includes('/lorebooks') || url.startsWith('/api/regex')) return jsonResponse([]);
			return jsonResponse({});
		};

		await cache.load(55);
		assert.equal(bootstrapCalls, 1);
		assert.deepEqual(cache.bootstrap, sampleBootstrap);
		assert.equal(cache.currentLeafId, 300);

		// refreshBootstrap updates cache with fresh payload
		sampleBootstrap.background_profile = 'BgUpdated';
		await cache.refreshBootstrap();
		assert.equal(bootstrapCalls, 2);
		assert.equal(cache.bootstrap.background_profile, 'BgUpdated');

		// transient failure in refreshBootstrap keeps existing cache
		failBootstrap = true;
		await cache.refreshBootstrap();
		assert.equal(bootstrapCalls, 3);
		assert.equal(cache.bootstrap.background_profile, 'BgUpdated');

		// failure during load() resets bootstrap to empty safe defaults
		await cache.load(55);
		assert.equal(bootstrapCalls, 4);
		assert.deepEqual(cache.bootstrap, {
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
		});
	});

	it('preserves real is_hidden, extra, created_at, swipes_info, and currentLeafId across multi- and single-swipe messages', async () => {
		const cache = new CompatSyncCache();
		fetchHandler = (url) => {
			if (url === '/api/chats/77/compat-bootstrap') return jsonResponse({});
			if (url.startsWith('/api/chats/77?')) {
				return jsonResponse({
					id: 77,
					character_id: 10,
					character_name: 'Alice',
					persona_name: 'Bob',
					current_leaf_id: null,
					messages: [
						{
							id: 201,
							floor: 0,
							role: 'assistant',
							content: 'swipe B',
							created_at: '2026-01-01T10:00:00Z',
							is_hidden: true,
							extra: { mvu: { status: 'pending', content_hash: 'h1' } },
							swipe: { index: 2, total: 2, siblings: [200, 201] },
							swipes: [
								{
									id: 200,
									content: 'swipe A',
									compat_vars: { tag: 'a' },
									state_data: { hp: 100 },
									is_hidden: true,
									extra: { note: 'first' },
									created_at: '2026-01-01T09:00:00Z'
								},
								{
									id: 201,
									content: 'swipe B',
									compat_vars: { tag: 'b' },
									state_data: { hp: 90 },
									is_hidden: true,
									extra: { mvu: { status: 'pending', content_hash: 'h1' } },
									created_at: '2026-01-01T10:00:00Z'
								}
							]
						},
						{
							id: 202,
							floor: 1,
							role: 'user',
							content: 'hello single',
							created_at: '2026-01-01T11:00:00Z',
							is_hidden: false,
							extra: { custom: 42 },
							swipe: { index: 1, total: 1, siblings: [202] }
						}
					]
				});
			}
			if (url.startsWith('/api/characters/10')) return jsonResponse({ id: 10, name: 'Alice' });
			if (url.startsWith('/api/variables')) return jsonResponse({});
			if (url.includes('/state/raw')) return jsonResponse({ data: {}, schema: null });
			if (url.includes('/compat-vars')) return jsonResponse({});
			if (url.includes('/lorebooks') || url.startsWith('/api/regex')) return jsonResponse([]);
			return jsonResponse({});
		};

		await cache.load(77);
		assert.equal(cache.currentLeafId, 202);
		assert.equal(cache.floors.length, 2);

		// Multi-swipe floor preserves real metadata and swipes_info
		const f0 = cache.floors[0];
		assert.equal(f0.is_hidden, true);
		assert.deepEqual(f0.extra, { mvu: { status: 'pending', content_hash: 'h1' } });
		assert.equal(f0.created_at, '2026-01-01T10:00:00Z');
		assert.deepEqual(f0.swipes_info, [
			{ send_date: '2026-01-01T09:00:00Z', extra: { note: 'first' } },
			{
				send_date: '2026-01-01T10:00:00Z',
				extra: { mvu: { status: 'pending', content_hash: 'h1' } }
			}
		]);

		// Single-swipe fallback floor also populates length-1 swipes_info
		const f1 = cache.floors[1];
		assert.equal(f1.is_hidden, false);
		assert.deepEqual(f1.extra, { custom: 42 });
		assert.equal(f1.created_at, '2026-01-01T11:00:00Z');
		assert.deepEqual(f1.swipes_info, [
			{ send_date: '2026-01-01T11:00:00Z', extra: { custom: 42 } }
		]);

		// setMessageMetaLocal updates floor + swipes_info + chatDetail siblings without aliasing
		const patchExtra = { mvu: { status: 'applied' } };
		cache.setMessageMetaLocal(0, { is_hidden: false, extra: patchExtra });
		patchExtra.mvu.status = 'mutated';

		assert.equal(cache.floors[0].is_hidden, false);
		assert.deepEqual(cache.floors[0].extra, { mvu: { status: 'applied' } });
		assert.deepEqual(cache.floors[0].swipes_info?.[1], {
			send_date: '2026-01-01T10:00:00Z',
			extra: { mvu: { status: 'applied' } }
		});
		assert.equal(cache.chatDetail?.messages[0].is_hidden, false);
		assert.equal(cache.chatDetail?.messages[0].swipes?.[0].is_hidden, false);
		assert.equal(cache.chatDetail?.messages[0].swipes?.[1].is_hidden, false);
		assert.deepEqual(cache.chatDetail?.messages[0].swipes?.[1].extra, {
			mvu: { status: 'applied' }
		});
		// Other swipe's extra stays untouched
		assert.deepEqual(cache.floors[0].swipes_info?.[0], {
			send_date: '2026-01-01T09:00:00Z',
			extra: { note: 'first' }
		});

		// Unknown floorId is a no-op
		cache.setMessageMetaLocal(999, { is_hidden: true });
		assert.equal(cache.floors[0].is_hidden, false);
		assert.equal(cache.floors[1].is_hidden, false);

		// setRegexesCache updates only target scope and clones the input list
		const inputRegex = [
			{
				id: 1,
				scope: 'preset' as const,
				owner_id: 7,
				name: 'TestRule',
				find_regex: '/a/g',
				replace_string: 'b',
				trim_strings: [],
				placement: [2],
				display_only: true,
				prompt_only: false,
				min_depth: null,
				max_depth: null,
				disabled: false,
				run_on_edit: false,
				substitute_regex: 0,
				order: 0
			}
		];
		cache.setRegexesCache('preset', inputRegex);
		inputRegex[0].name = 'Mutated';
		assert.equal(cache.regexes.preset.length, 1);
		assert.equal(cache.regexes.preset[0].name, 'TestRule');
		assert.deepEqual(cache.regexes.global, []);
		assert.deepEqual(cache.regexes.character, []);
	});
});

describe('W4 11b: full Wave 3 wiring, 137/137 APIs, globals, macros, and CRUD contracts', () => {
	it('implements all 137 KNOWN_TAVERN_HELPER_APIS in baseBindings with zero reporting stubs', () => {
		const host = installCompatHost();
		setupMockChat(host, [{ id: 1, floor: 0, role: 'assistant', content: 'hello' }]);

		assert.equal(KNOWN_TAVERN_HELPER_APIS.length, 137);
		const bindings = host.createIframeBindings({ iframeId: 'iframe-11b-all' });

		assert.deepEqual(host.lastStubApis, []);
		for (const name of KNOWN_TAVERN_HELPER_APIS) {
			assert.equal(
				typeof bindings[name],
				'function',
				`Expected KNOWN_TAVERN_HELPER_APIS entry "${name}" to be a bound function`
			);
		}
		assert.ok(bindings.EjsTemplate);
		assert.ok(bindings.xiaobaixStreamingGeneration);
		host.unregisterIframe('iframe-11b-all');
	});

	it('installs window globals and replays sticky global_Mvu_initialized to late eventOnce listeners', async () => {
		const host = installCompatHost();
		setupMockChat(host, [{ id: 1, floor: 0, role: 'assistant', content: 'hello' }]);

		assert.ok(windowObj.SillyTavern, 'window.SillyTavern should be installed');
		assert.ok(windowObj.Mvu, 'window.Mvu should be installed');
		assert.ok(windowObj.EjsTemplate, 'window.EjsTemplate should be installed');
		assert.ok(
			windowObj.xiaobaixStreamingGeneration,
			'window.xiaobaixStreamingGeneration should be installed'
		);

		const bindings = host.createIframeBindings({ iframeId: 'iframe-11b-sticky' });
		const eventOnce = bindings.eventOnce as (ev: string, fn: (...args: unknown[]) => void) => void;
		const received = await new Promise<unknown[]>((resolve) => {
			eventOnce('global_Mvu_initialized', (...args) => resolve(args));
		});
		assert.equal(received[0], windowObj.Mvu);
		host.unregisterIframe('iframe-11b-sticky');
	});

	it('throws on invalid getChatMessages range and returns is_hidden, extra, and swipes_info', () => {
		const host = installCompatHost();
		setupMockChat(host, [
			{ id: 10, floor: 0, role: 'assistant', content: 'first' },
			{ id: 11, floor: 1, role: 'user', content: 'second' }
		]);
		host.cache.floors[1].is_hidden = true;
		host.cache.floors[1].extra = { mvu: { status: 'pending', content_hash: 'abc' } };
		host.cache.floors[1].swipes_info = [{ send_date: '2026-01-01T00:00:00Z', extra: { tag: 'v1' } }];

		const bindings = host.createIframeBindings({ iframeId: 'iframe-11b-get' });
		const getChatMessages = bindings.getChatMessages as (
			range: unknown,
			opt?: { include_swipes?: boolean }
		) => Array<Record<string, unknown>>;

		assert.throws(() => getChatMessages('invalid'));
		assert.throws(() => getChatMessages('1-abc'));
		assert.throws(() => getChatMessages(NaN));
		assert.throws(() => getChatMessages(1.5));
		assert.throws(() => getChatMessages(null));

		const msgs = getChatMessages('1', { include_swipes: true });
		assert.equal(msgs.length, 1);
		assert.equal(msgs[0].is_hidden, true);
		assert.deepEqual(msgs[0].extra, { mvu: { status: 'pending', content_hash: 'abc' } });
		assert.deepEqual(msgs[0].swipes_info, [
			{ send_date: '2026-01-01T00:00:00Z', extra: { tag: 'v1' } }
		]);
		host.unregisterIframe('iframe-11b-get');
	});

	it('sends patchMessageMeta with source=script on setChatMessages and updates local meta cache', async () => {
		const host = installCompatHost();
		setupMockChat(host, [{ id: 50, floor: 0, role: 'assistant', content: 'old text' }]);

		const patchCalls: Array<{ url: string; body: Record<string, unknown> }> = [];
		fetchHandler = (url, init) => {
			if (url === '/api/messages/50' && init?.method === 'PATCH') {
				patchCalls.push({ url, body: JSON.parse(String(init.body ?? '{}')) });
				return jsonResponse({ id: 50, floor: 0, role: 'assistant', content: 'new text' });
			}
			return jsonResponse({});
		};

		const bindings = host.createIframeBindings({ iframeId: 'iframe-11b-set' });
		const setChatMessages = bindings.setChatMessages as (
			updates: Array<Record<string, unknown>>,
			opt?: { refresh?: string }
		) => Promise<void>;

		await setChatMessages(
			[
				{
					message_id: 0,
					message: 'new text',
					is_hidden: true,
					extra: { note: 'patched' }
				}
			],
			{ refresh: 'none' }
		);

		assert.deepEqual(patchCalls, [
			{
				url: '/api/messages/50',
				body: {
					content: 'new text',
					is_hidden: true,
					extra: { note: 'patched' },
					source: 'script'
				}
			}
		]);
		assert.equal(host.cache.floors[0].is_hidden, true);
		assert.deepEqual(host.cache.floors[0].extra, { note: 'patched' });
		assert.equal(host.cache.floors[0].message, 'new text');
		host.unregisterIframe('iframe-11b-set');
	});

	it('passes insert_at, leaf_id, is_hidden, extra and separates stat_data in createChatMessages', async () => {
		const host = installCompatHost();
		setupMockChat(host, [
			{ id: 10, floor: 0, role: 'assistant', content: 'g' },
			{ id: 11, floor: 1, role: 'user', content: 'u' }
		]);
		host.cache.currentLeafId = 11;

		const createPayloads: Array<Record<string, unknown>> = [];
		const statePayloads: Array<{ url: string; body: Record<string, unknown> }> = [];
		fetchHandler = (url, init) => {
			if (url === '/api/chats/1/messages' && init?.method === 'POST') {
				createPayloads.push(JSON.parse(String(init.body ?? '{}')));
				return jsonResponse({ id: 99, floor: 1, role: 'system', content: 'inserted' });
			}
			if (url === '/api/messages/99/state/raw' && init?.method === 'PUT') {
				statePayloads.push({ url, body: JSON.parse(String(init.body ?? '{}')) });
				return jsonResponse({ ok: true });
			}
			if (url.startsWith('/api/chats/1')) {
				return jsonResponse(
					makeSampleChat([
						{ id: 10, floor: 0, role: 'assistant', content: 'g' },
						{ id: 99, floor: 1, role: 'system', content: 'inserted' },
						{ id: 11, floor: 2, role: 'user', content: 'u' }
					])
				);
			}
			if (url.startsWith('/api/variables')) return jsonResponse({});
			if (url.includes('/state/raw')) return jsonResponse({ data: {}, schema: null });
			if (url.includes('/lorebooks')) return jsonResponse([]);
			if (url.startsWith('/api/characters/')) return jsonResponse({ id: 10, name: 'Alice' });
			return jsonResponse({});
		};

		const bindings = host.createIframeBindings({ iframeId: 'iframe-11b-create' });
		const createChatMessages = bindings.createChatMessages as (
			items: Array<Record<string, unknown>>,
			opt?: Record<string, unknown>
		) => Promise<void>;

		await createChatMessages(
			[
				{
					role: 'system',
					message: 'inserted',
					is_hidden: true,
					extra: { src: 'script' },
					data: { stat_data: { hp: 80 }, custom: 'yes' }
				}
			],
			{ insert_at: 1, refresh: 'none' }
		);

		assert.deepEqual(createPayloads, [
			{
				role: 'system',
				content: 'inserted',
				compat_vars: { custom: 'yes' },
				is_hidden: true,
				extra: { src: 'script' },
				insert_at: 1,
				leaf_id: 11
			}
		]);
		assert.deepEqual(statePayloads, [{ url: '/api/messages/99/state/raw', body: { data: { hp: 80 } } }]);
		host.unregisterIframe('iframe-11b-create');
	});

	it('expands stContext.macros.register and registerMacroLike in substitudeMacros and applies injectPrompts order/filter', () => {
		const host = installCompatHost();
		setupMockChat(host, [{ id: 1, floor: 0, role: 'assistant', content: 'hi' }]);
		const bindings = host.createIframeBindings({ iframeId: 'iframe-11b-macro' });
		const ctx = (
			bindings.SillyTavern as {
				getContext: () => {
					macros: {
						register: (name: string, handler: string | ((...a: string[]) => string)) => void;
						unregister: (name: string) => void;
					};
				};
			}
		).getContext();

		const registerMacroLike = bindings.registerMacroLike as (
			regex: RegExp,
			replace: string | ((...a: string[]) => string)
		) => void;
		const unregisterMacroLike = bindings.unregisterMacroLike as (regex: RegExp) => void;
		const substitudeMacros = bindings.substitudeMacros as (text: string) => string;

		const customRe = /<TAG:(\w+)>/g;
		ctx.macros.register('greet', (who = 'world') => `hi ${who} from {{char}}`);
		registerMacroLike(customRe, (_m, k) => `[${k.toUpperCase()}]`);

		assert.equal(substitudeMacros('{{greet::Bob}} <TAG:ok>'), 'hi Bob from Alice [OK]');
		assert.equal(substitudeMacros('a{{newline}}b{{newline::2}}c{{space}}d{{noop}}'), 'a\nb\n\nc d');

		ctx.macros.unregister('greet');
		unregisterMacroLike(customRe);
		assert.equal(substitudeMacros('{{greet::Bob}} <TAG:ok>'), '{{greet::Bob}} <TAG:ok>');

		// injectPrompts retains order and applies function filter
		const h = host.injectPrompts([
			{ id: 'keep', role: 'system', content: 'allowed', order: 42, filter: () => true },
			{ id: 'drop', role: 'system', content: 'blocked', order: 1, filter: () => false }
		]);
		const consumed = host.consumeInjectedPrompts();
		assert.deepEqual(consumed, [
			{ role: 'system', content: 'allowed', position: 'in_chat', depth: 0, order: 42 }
		]);
		h.uninject();
		host.unregisterIframe('iframe-11b-macro');
	});

	it('wires /ejs with save=true and block wrapping, /xbgen top-level overrides without custom_api, and xbStreaming iframe broadcast', async () => {
		const host = installCompatHost();
		setupMockChat(host, [{ id: 1, floor: 0, role: 'assistant', content: 'hi' }]);

		const renderBodies: Array<Record<string, unknown>> = [];
		const generateBodies: Array<Record<string, unknown>> = [];
		const origFetch = globalThis.fetch;
		globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
			const url = String(input);
			if (url.endsWith('/render') && init?.method === 'POST') {
				renderBodies.push(JSON.parse(String(init.body)) as Record<string, unknown>);
				return jsonResponse({ results: [], eval_result: 'ejs-ok' });
			}
			if (url.endsWith('/generate') && init?.method === 'POST') {
				const body = JSON.parse(String(init.body)) as Record<string, unknown>;
				generateBodies.push(body);
				if (body.stream) {
					return new Response('event: done\ndata: {"text":"xb-done"}\n\n', {
						status: 200,
						headers: { 'Content-Type': 'text/event-stream' }
					});
				}
				return jsonResponse({ text: 'xb-done' });
			}
			return jsonResponse({});
		}) as typeof fetch;

		const iframePosted: unknown[] = [];
		const fakeIframeWin = {
			closed: false,
			postMessage: (msg: unknown) => {
				iframePosted.push(msg);
			}
		} as unknown as Window;

		try {
			const bindings = host.createIframeBindings({
				iframeId: 'iframe-pt-xb-1',
				iframeWindow: fakeIframeWin
			});
			const triggerSlash = bindings.triggerSlash as (cmd: string) => Promise<string>;

			// /ejs block=true wraps raw JS in <% ... %> and sends save=true without dry_run=true
			const ejs1 = await triggerSlash(`/ejs block=true "setvar('hp', 5)"`);
			assert.equal(ejs1, 'ejs-ok');
			assert.deepEqual(renderBodies[0], {
				eval_code: `<% setvar('hp', 5) %>`,
				save: true
			});
			assert.equal('dry_run' in renderBodies[0], false);

			// /ejs block=true does not double-wrap when already containing <%
			await triggerSlash(`/ejs block=true "<%= 1 + 2 %>"`);
			assert.equal(renderBodies[1].eval_code, '<%= 1 + 2 %>');
			assert.equal(renderBodies[1].save, true);
			assert.equal('dry_run' in renderBodies[1], false);

			// /xbgen sends model/temperature/max_tokens/stop at top level with NO custom_api
			// and broadcasts xiaobaix_streaming_completed to registered card iframes
			const xbOut = await triggerSlash(
				'/xbgen id=xb-host-1 nonstream=true model=claude-test temperature=0.2 length=150 stop=END "go"'
			);
			assert.equal(xbOut, 'xb-done');
			assert.equal(generateBodies.length, 1);
			assert.equal(generateBodies[0].custom_api, undefined);
			assert.equal(generateBodies[0].model, 'claude-test');
			assert.equal(generateBodies[0].temperature, 0.2);
			assert.equal(generateBodies[0].max_tokens, 150);
			assert.deepEqual(generateBodies[0].stop, ['END']);
			assert.equal(iframePosted.length, 1);
			assert.deepEqual(iframePosted[0], {
				type: 'xiaobaix_streaming_completed',
				payload: { finalText: 'xb-done', originalPrompt: 'go', sessionId: 'xb-host-1' }
			});

			// After unregisterIframe, subsequent broadcasts do not reach the detached window
			host.unregisterIframe('iframe-pt-xb-1');
			await triggerSlash('/xbgen id=xb-host-2 nonstream=true "go2"');
			assert.equal(iframePosted.length, 1);
		} finally {
			globalThis.fetch = origFetch;
		}
	});
});

describe('Vue runtime compat helpers (SillyTavern Proxy, builtin/showdown, reloadIframe, script parent jQuery)', () => {
	it('proxies SillyTavern direct properties, exposes builtin/showdown/reloadIframe, and cleans up script_id DOM', async () => {
		const host = installCompatHost();
		setupMockChat(host, [
			{ id: 501, role: 'assistant', content: 'Hello **world**', floor: 0 },
			{ id: 502, role: 'user', content: 'Hi', floor: 1 }
		]);
		host.cache.chatId = 99;
		host.cache.chatDetail = {
			...(host.cache.chatDetail as Record<string, unknown>),
			id: 99,
			character_id: 7,
			character_name: 'Alice',
			persona_name: 'Bob',
			display: { user_name: 'Bob', char_name: 'Alice' }
		} as typeof host.cache.chatDetail;

		let reloaded = 0;
		const fakeWindow = {
			location: {
				reload: () => {
					reloaded++;
				}
			}
		} as unknown as Window;

		const b = host.createIframeBindings({
			iframeId: 'script-vue-1',
			scriptId: 'script-vue-1',
			scriptName: 'VueUI',
			iframeWindow: fakeWindow
		});

		// 1. SillyTavern direct-property Proxy + getContext()
		const st = b.SillyTavern as Record<string, unknown> & {
			getContext: () => Record<string, unknown>;
			getCurrentChatId: () => string | undefined;
			chat: Array<{ mes: string }>;
			name1: string;
			name2: string;
		};
		assert.equal(st.getCurrentChatId(), '99');
		assert.equal(st.chat.length, 2);
		assert.equal(st.chat[0].mes, 'Hello **world**');
		assert.equal(st.name1, 'Bob');
		assert.equal(st.name2, 'Alice');
		assert.equal('chat' in st, true);
		assert.equal('getCurrentChatId' in st, true);
		assert.equal((st.getContext().getCurrentChatId as () => string)(), '99');

		// 2. reloadIframe, replaceScriptInfo, builtin, showdown
		(b.reloadIframe as () => void)();
		assert.equal(reloaded, 1);
		assert.doesNotThrow(() => (b.replaceScriptInfo as (s: string) => void)('# Readme'));

		const builtin = b.builtin as {
			renderMarkdown: (md: string) => string;
			uuidv4: () => string;
			parseRegexFromString: (s: string) => RegExp | null;
			duringGenerating: () => boolean;
		};
		const html = builtin.renderMarkdown('# Title\n\n**bold** and `<script>x</script>`');
		assert.match(html, /<h1>Title<\/h1>/);
		assert.match(html, /<strong>bold<\/strong>/);
		assert.ok(!html.includes('<script>'));
		assert.match(builtin.uuidv4(), /^[0-9a-f-]{36}$/i);
		assert.equal(builtin.parseRegexFromString('/foo\\d+/gi')?.flags, 'gi');
		assert.equal(builtin.parseRegexFromString('/[invalid/'), null);
		assert.equal(builtin.duringGenerating(), false);

		const showdown = b.showdown as {
			Converter: new () => { makeHtml: (md: string) => string };
		};
		const conv = new showdown.Converter();
		assert.match(conv.makeHtml('- one\n- two'), /<ul><li>one<\/li><li>two<\/li><\/ul>/);

		// 3. cleanupScriptDom removes [script_id] nodes and restores .mes_text hidden!
		const origDoc = globalThis.document;
		let removedEl = false;
		let removedContainer = false;
		const removedClasses: string[] = [];
		const fakeMesText = {
			classList: {
				remove: (c: string) => removedClasses.push(c)
			}
		};
		const fakeMes = {
			querySelector: (sel: string) => (sel === '.mes_text' ? fakeMesText : null)
		};
		const fakeContainer = {
			childElementCount: 0,
			closest: (sel: string) => (sel === '.mes' ? fakeMes : null),
			remove: () => {
				removedContainer = true;
			}
		};
		const fakeMountedEl = {
			getAttribute: (name: string) => (name === 'script_id' ? 'script-vue-1' : null),
			closest: (sel: string) => (sel === '.mes_streaming' ? fakeContainer : null),
			remove: () => {
				removedEl = true;
			}
		};
		globalThis.document = {
			querySelectorAll: (sel: string) => (sel === '[script_id]' ? [fakeMountedEl] : [])
		} as unknown as Document;
		try {
			host.unregisterIframe('script-vue-1');
			assert.equal(removedEl, true);
			assert.equal(removedContainer, true);
			assert.deepEqual(removedClasses, ['hidden!']);
		} finally {
			globalThis.document = origDoc;
		}
	});

	it('predefine.js binds $ to parent document only in hidden script iframes and schedules cleanup on pagehide', async () => {
		const fs = await import('node:fs');
		const path = await import('node:path');
		const vm = await import('node:vm');
		const predefineCode = fs.readFileSync(
			path.resolve(process.cwd(), 'public/compat/predefine.js'),
			'utf8'
		);

		function runPredefine(opts: { scriptId?: string; floor?: number }) {
			const calls: Array<{ selector: unknown; context: unknown; argCount: number }> = [];
			const appendToTargets: unknown[] = [];
			const listeners = new Map<string, Array<() => void>>();
			const cleanedIds: string[] = [];
			const parentDoc = { __kind: 'parent-doc' };
			const iframeDoc = {
				__kind: 'iframe-doc',
				readyState: 'complete',
				documentElement: {},
				getElementById: () => null
			};

			function fakeJQuery(selector: unknown, context?: unknown) {
				calls.push({ selector, context, argCount: arguments.length });
				const obj = {
					__sel: selector,
					__ctx: context,
					appendTo: fakeJQuery.fn.appendTo
				};
				return obj;
			}
			fakeJQuery.fn = {
				appendTo(target: unknown) {
					appendToTargets.push(target);
					return this;
				}
			};
			fakeJQuery.customStatic = 42;

			const parentWin = {
				document: parentDoc,
				setTimeout: (fn: () => void) => {
					fn();
					return 1;
				},
				AgenTavernCompat: {
					createIframeBindings: () => ({ getScriptId: () => opts.scriptId ?? '' }),
					cleanupScriptDom: (id: string) => cleanedIds.push(id)
				}
			};

			const ctx: Record<string, unknown> = {
				__AT_IFRAME_ID__: opts.scriptId ?? 'frame-1',
				__AT_SCRIPT_ID__: opts.scriptId,
				__AT_FLOOR__: opts.floor,
				document: iframeDoc,
				parent: parentWin,
				jQuery: fakeJQuery,
				$: fakeJQuery,
				MutationObserver: class {
					observe() {}
				},
				addEventListener: (ev: string, fn: () => void) => {
					const list = listeners.get(ev) ?? [];
					list.push(fn);
					listeners.set(ev, list);
				},
				setTimeout: (fn: () => void) => {
					fn();
					return 1;
				},
				console
			};
			ctx.window = ctx;
			ctx.globalThis = ctx;
			vm.createContext(ctx);
			vm.runInContext(predefineCode, ctx);
			return { ctx, calls, appendToTargets, listeners, cleanedIds, parentDoc, iframeDoc };
		}

		// Hidden script iframe: $ queries parentDoc by default, honors explicit 2nd arg, resolves .appendTo('head') in parentDoc
		const scriptEnv = runPredefine({ scriptId: 'script-42' });
		const $s = scriptEnv.ctx.$ as ((sel: unknown, ctx?: unknown) => { appendTo: (t: unknown) => unknown }) & {
			customStatic: number;
		};
		assert.equal($s.customStatic, 42);
		$s('#chat > .mes');
		$s('head > style', scriptEnv.iframeDoc);
		const readyFn = () => {};
		$s(readyFn);
		$s('<div>').appendTo('head');

		assert.equal(scriptEnv.calls[0].selector, '#chat > .mes');
		assert.equal(scriptEnv.calls[0].context, scriptEnv.parentDoc);
		assert.equal(scriptEnv.calls[1].selector, 'head > style');
		assert.equal(scriptEnv.calls[1].context, scriptEnv.iframeDoc);
		assert.equal(scriptEnv.calls[2].selector, readyFn);
		assert.equal(scriptEnv.calls[2].argCount, 1);
		assert.deepEqual(
			(scriptEnv.appendToTargets[0] as { __sel: string; __ctx: unknown }).__ctx,
			scriptEnv.parentDoc
		);

		// pagehide triggers parentCompat.cleanupScriptDom(scriptId)
		for (const fn of scriptEnv.listeners.get('pagehide') ?? []) fn();
		assert.deepEqual(scriptEnv.cleanedIds, ['script-42']);

		// Floor message iframe: $ is NOT rebound to parentDoc
		const floorEnv = runPredefine({ floor: 2 });
		const $f = floorEnv.ctx.$ as (sel: unknown) => void;
		$f('#app');
		assert.equal(floorEnv.calls[0].selector, '#app');
		assert.equal(floorEnv.calls[0].context, undefined);
	});

	it('expands {{user}} and {{char}} inside stat_data on CompatSyncCache load', async () => {
		const { expandStateMacros } = await import('./cache.ts');
		const raw = {
			人物: {
				user: { 姓名: '{{user}}', 导师: '{{CHAR}}' },
				'{{user}}_tag': ['{{USER}} (玩家)']
			}
		};
		const expanded = expandStateMacros(raw, 'Ailelix', '赛琉弥斯');
		assert.deepEqual(expanded, {
			人物: {
				user: { 姓名: 'Ailelix', 导师: '赛琉弥斯' },
				Ailelix_tag: ['Ailelix (玩家)']
			}
		});
	});
});
