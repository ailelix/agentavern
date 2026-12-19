import { before, beforeEach, describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { registerHooks } from 'node:module';
import { compatReport } from '../lib/compatReport.ts';
import type { CompatBootstrapData, LorebookItem, ChatLorebook } from '../lib/types.ts';
import { createAudioManager, type AudioElementLike } from './audio.ts';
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

type FetchHandler = (url: string, init?: RequestInit) => Promise<Response> | Response;
type RecordedRequest = { url: string; method: string; body: unknown };

let fetchHandler: FetchHandler = () => jsonResponse({});
let recordedRequests: RecordedRequest[] = [];
let createThSystemBindings: typeof import('./thSystem.ts').createThSystemBindings;

function jsonResponse(body: unknown, status = 200): Response {
	return new Response(JSON.stringify(body), {
		status,
		headers: { 'Content-Type': 'application/json' }
	});
}

function createMockAudioElement(opts?: { rejectPlay?: boolean }) {
	const listeners = new Map<string, Array<() => void>>();
	let playCalls = 0;
	let pauseCalls = 0;

	const element: AudioElementLike = {
		src: '',
		volume: 1,
		loop: false,
		paused: true,
		currentTime: 0,
		play() {
			playCalls += 1;
			if (opts?.rejectPlay) {
				return Promise.reject(new Error('Autoplay blocked'));
			}
			element.paused = false;
			return Promise.resolve();
		},
		pause() {
			pauseCalls += 1;
			element.paused = true;
		},
		addEventListener(type: string, listener: () => void) {
			const list = listeners.get(type) ?? [];
			list.push(listener);
			listeners.set(type, list);
		},
		removeEventListener(type: string, listener: () => void) {
			const list = listeners.get(type) ?? [];
			listeners.set(
				type,
				list.filter((fn) => fn !== listener)
			);
		}
	};

	return {
		element,
		get playCalls() {
			return playCalls;
		},
		get pauseCalls() {
			return pauseCalls;
		},
		emit(type: string) {
			for (const fn of listeners.get(type) ?? []) {
				fn();
			}
		}
	};
}

function makeBootstrap(overrides?: Partial<CompatBootstrapData>): CompatBootstrapData {
	return {
		personas: [],
		current_persona_id: null,
		presets: [],
		in_use_preset_id: null,
		in_use_preset_raw: null,
		writing_presets_raw: {},
		profiles: ['Default', 'Secondary'],
		background_profile: 'BgProfile',
		characters: [],
		script_trees: { character: [], preset: [] },
		...overrides
	};
}

function makeDeps(overrides?: Partial<ThResourceDeps>) {
	const stickyEvents: Array<{ event: string; args: unknown[] }> = [];
	const worldbookCalls: Array<{ op: string; args: unknown[] }> = [];

	const deps: ThResourceDeps = {
		getCardName: () => 'Alice',
		getChatId: () => 42,
		getCharacterId: () => 7,
		getActivePresetId: () => 1,
		getBootstrap: () => makeBootstrap(),
		refreshBootstrap: async () => {},
		getFloors: () => [],
		getRegexes: () => ({ global: [], character: [], preset: [] }),
		setRegexesCache: () => {},
		getWorldbookOps: () => ({
			createWorldbook: async (name, entries) => {
				worldbookCalls.push({ op: 'createWorldbook', args: [name, entries] });
				return true;
			},
			deleteWorldbook: async (name) => {
				worldbookCalls.push({ op: 'deleteWorldbook', args: [name] });
				return true;
			},
			getCharWorldbookNames: () => ({ primary: 'BookA', additional: ['BookB'] }),
			rebindChatWorldbook: async (name) => {
				worldbookCalls.push({ op: 'rebindChatWorldbook', args: [name] });
			}
		}),
		getScriptButtonsAll: () => [],
		formatDisplayText: (raw) => raw,
		applyTavernRegex: (text) => text,
		emitEvent: async () => {},
		emitStickyEvent: async (event, ...args) => {
			stickyEvents.push({ event, args });
		},
		registerMacroLikeEntry: () => {},
		unregisterMacroLikeEntry: () => {},
		...overrides
	};

	return { deps, stickyEvents, worldbookCalls };
}

before(async () => {
	(globalThis as Record<string, unknown>).fetch = (
		input: RequestInfo | URL,
		init?: RequestInit
	) => {
		const url = String(input);
		const method = init?.method ?? 'GET';
		let body: unknown = undefined;
		if (typeof init?.body === 'string') {
			try {
				body = JSON.parse(init.body);
			} catch {
				body = init.body;
			}
		}
		recordedRequests.push({ url, method, body });
		return fetchHandler(url, init);
	};

	const mod = await import('./thSystem.ts');
	createThSystemBindings = mod.createThSystemBindings;
});

beforeEach(() => {
	compatReport.reset();
	recordedRequests = [];
	fetchHandler = () => jsonResponse({});
});

describe('createAudioManager (8 sync Audio APIs)', () => {
	it('manages playlist deep copies, append, and replace per channel independently', () => {
		const manager = createAudioManager();

		const input = [{ title: 'Battle', url: 'https://example.com/battle.mp3' }];
		manager.replaceAudioList('bgm', input);
		input[0].title = 'Mutated Input';

		const bgmList = manager.getAudioList('bgm');
		assert.deepEqual(bgmList, [{ title: 'Battle', url: 'https://example.com/battle.mp3' }]);
		bgmList[0].title = 'Mutated Output';
		bgmList.push({ title: 'Extra', url: 'https://example.com/extra.mp3' });

		assert.deepEqual(manager.getAudioList('bgm'), [
			{ title: 'Battle', url: 'https://example.com/battle.mp3' }
		]);
		assert.deepEqual(manager.getAudioList('ambient'), []);

		manager.appendAudioList('bgm', [{ url: 'https://example.com/tracks/town.ogg?v=1' }]);
		assert.deepEqual(manager.getAudioList('bgm'), [
			{ title: 'Battle', url: 'https://example.com/battle.mp3' },
			{ title: 'town.ogg', url: 'https://example.com/tracks/town.ogg?v=1' }
		]);

		manager.replaceAudioList('ambient', [{ title: 'Rain', url: '/rain.mp3' }]);
		assert.equal(manager.getAudioList('ambient').length, 1);
		assert.equal(manager.getAudioList('bgm').length, 2);
	});

	it('plays, pauses, resumes, and returns copied current audio', () => {
		const mocks: ReturnType<typeof createMockAudioElement>[] = [];
		const manager = createAudioManager(() => {
			const mock = createMockAudioElement();
			mocks.push(mock);
			return mock.element;
		});

		assert.equal(manager.getCurrentAudio('bgm'), null);
		manager.replaceAudioList('bgm', [
			{ title: 'Track 1', url: '/t1.mp3' },
			{ title: 'Track 2', url: '/t2.mp3' }
		]);

		// play without arg picks first track from list
		manager.playAudio('bgm');
		assert.equal(mocks.length, 1);
		assert.equal(mocks[0].element.src, '/t1.mp3');
		assert.equal(mocks[0].playCalls, 1);
		assert.equal(mocks[0].element.paused, false);

		const current = manager.getCurrentAudio('bgm');
		assert.deepEqual(current, { title: 'Track 1', url: '/t1.mp3' });
		current!.title = 'Mutated';
		assert.deepEqual(manager.getCurrentAudio('bgm'), { title: 'Track 1', url: '/t1.mp3' });

		manager.pauseAudio('bgm');
		assert.equal(mocks[0].pauseCalls, 1);
		assert.equal(mocks[0].element.paused, true);

		// resume same track without resetting src
		manager.playAudio('bgm');
		assert.equal(mocks[0].playCalls, 2);
		assert.equal(mocks[0].element.paused, false);

		// explicit audio switches track on same channel without touching ambient
		manager.playAudio('bgm', { title: 'Override', url: '/t3.mp3' });
		assert.equal(mocks[0].element.src, '/t3.mp3');
		assert.deepEqual(manager.getCurrentAudio('bgm'), { title: 'Override', url: '/t3.mp3' });
		assert.equal(manager.getCurrentAudio('ambient'), null);
	});

	it('syncs volume, loop mode, and pause-on-disable settings to audio element', () => {
		const mock = createMockAudioElement();
		const manager = createAudioManager(() => mock.element);

		const initial = manager.getAudioSettings('bgm');
		assert.deepEqual(initial, { enabled: true, volume: 100, mode: 'repeat' });
		initial.volume = 10;
		assert.equal(manager.getAudioSettings('bgm').volume, 100);

		manager.playAudio('bgm', { title: 'Loop', url: '/loop.mp3' });
		manager.setAudioSettings('bgm', { volume: 40, mode: 'single' });
		assert.equal(mock.element.volume, 0.4);
		assert.equal(mock.element.loop, true);
		assert.deepEqual(manager.getAudioSettings('bgm'), {
			enabled: true,
			volume: 40,
			mode: 'single'
		});

		// clamps out-of-range volume
		manager.setAudioSettings('bgm', { volume: 250 });
		assert.equal(manager.getAudioSettings('bgm').volume, 100);
		assert.equal(mock.element.volume, 1);

		manager.setAudioSettings('bgm', { volume: -20 });
		assert.equal(manager.getAudioSettings('bgm').volume, 0);
		assert.equal(mock.element.volume, 0);

		// disabling pauses element and prevents subsequent playback
		manager.setAudioSettings('bgm', { enabled: false });
		assert.equal(mock.element.paused, true);
		const playBefore = mock.playCalls;
		manager.playAudio('bgm', { title: 'Blocked', url: '/blocked.mp3' });
		assert.equal(mock.playCalls, playBefore);
		assert.equal(mock.element.paused, true);
	});

	it('advances track on ended according to playback mode', () => {
		const mock = createMockAudioElement();
		const manager = createAudioManager(() => mock.element);
		manager.replaceAudioList('bgm', [
			{ title: 'A', url: '/a.mp3' },
			{ title: 'B', url: '/b.mp3' }
		]);

		manager.setAudioSettings('bgm', { mode: 'repeat' });
		manager.playAudio('bgm');
		assert.equal(manager.getCurrentAudio('bgm')?.url, '/a.mp3');
		mock.emit('ended');
		assert.equal(manager.getCurrentAudio('bgm')?.url, '/b.mp3');
		mock.emit('ended');
		assert.equal(manager.getCurrentAudio('bgm')?.url, '/a.mp3');

		manager.setAudioSettings('bgm', { mode: 'stop' });
		mock.emit('ended');
		assert.equal(mock.element.paused, true);
		assert.equal(manager.getCurrentAudio('bgm')?.url, '/a.mp3');
	});

	it('swallows rejected play promises cleanly', async () => {
		const mock = createMockAudioElement({ rejectPlay: true });
		const manager = createAudioManager(() => mock.element);
		manager.playAudio('ambient', { title: 'Wind', url: '/wind.mp3' });
		await Promise.resolve();
		assert.equal(mock.playCalls, 1);
	});
});

describe('createThSystemBindings - Extensions (9 APIs)', () => {
	it('returns sync constants for isAdmin and getTavernHelperExtensionId', () => {
		const { deps } = makeDeps();
		const sys = createThSystemBindings(deps);
		assert.equal(sys.isAdmin(), true);
		assert.equal(sys.getTavernHelperExtensionId(), 'JS-Slash-Runner');
	});

	const extensionCases: Array<{
		id: string;
		installed: boolean;
		type: 'global' | null;
		canonicalId: string | null;
	}> = [
		{ id: 'JS-Slash-Runner', installed: true, type: 'global', canonicalId: 'JS-Slash-Runner' },
		{ id: 'js-slash-runner', installed: true, type: 'global', canonicalId: 'JS-Slash-Runner' },
		{ id: 'TavernHelper', installed: true, type: 'global', canonicalId: 'JS-Slash-Runner' },
		{
			id: 'third-party/JS-Slash-Runner',
			installed: true,
			type: 'global',
			canonicalId: 'JS-Slash-Runner'
		},
		{ id: 'MagVarUpdate', installed: true, type: 'global', canonicalId: 'MagVarUpdate' },
		{ id: 'MVU', installed: true, type: 'global', canonicalId: 'MagVarUpdate' },
		{ id: 'mvu', installed: true, type: 'global', canonicalId: 'MagVarUpdate' },
		{
			id: 'ST-Prompt-Template',
			installed: true,
			type: 'global',
			canonicalId: 'ST-Prompt-Template'
		},
		{
			id: 'st-prompt-template',
			installed: true,
			type: 'global',
			canonicalId: 'ST-Prompt-Template'
		},
		{ id: 'unknown-extension', installed: false, type: null, canonicalId: null },
		{ id: '', installed: false, type: null, canonicalId: null }
	];

	for (const tc of extensionCases) {
		it(`resolves extension "${tc.id}" -> installed=${tc.installed}`, async () => {
			const { deps } = makeDeps();
			const sys = createThSystemBindings(deps);
			assert.equal(sys.isInstalledExtension(tc.id), tc.installed);
			assert.equal(sys.getExtensionType(tc.id), tc.type);
			const info = await sys.getExtensionInstallationInfo(tc.id);
			if (tc.canonicalId) {
				assert.ok(info);
				assert.equal(info.id, tc.canonicalId);
				assert.equal(info.type, 'global');
				assert.equal(typeof info.name, 'string');
				assert.equal(typeof info.version, 'string');
			} else {
				assert.equal(info, null);
			}
		});
	}

	const mutationApis = [
		'installExtension',
		'uninstallExtension',
		'reinstallExtension',
		'updateExtension'
	] as const;

	for (const apiName of mutationApis) {
		it(`rejects ${apiName} and records unimplemented in compatReport`, async () => {
			const { deps } = makeDeps();
			const sys = createThSystemBindings(deps);
			await assert.rejects(() => sys[apiName]('https://example.com/ext.git', 'global'), {
				message: /AgenTavern does not support/
			});
			const unimpl = compatReport.snapshot().unimplemented.map((u) => u.api);
			assert.ok(unimpl.includes(apiName));
		});
	}
});

describe('createThSystemBindings - Files (3 APIs)', () => {
	it('delegates getTavernFile, uploadTavernFile, and deleteTavernFile to /api/compat/files', async () => {
		const { deps } = makeDeps();
		const sys = createThSystemBindings(deps);

		fetchHandler = (url, init) => {
			if (url.startsWith('/api/compat/files') && (init?.method ?? 'GET') === 'GET') {
				return new Response('hello-bytes', { status: 200 });
			}
			if (url === '/api/compat/files' && init?.method === 'PUT') {
				return jsonResponse({ url: '/api/compat/files?filename=test%2Ficon.png' });
			}
			if (url.startsWith('/api/compat/files') && init?.method === 'DELETE') {
				return new Response(null, { status: 204 });
			}
			return jsonResponse({}, 404);
		};

		const uploadedUrl = await sys.uploadTavernFile('test/icon.png', 'aGVsbG8=');
		assert.equal(uploadedUrl, '/api/compat/files?filename=test%2Ficon.png');
		assert.deepEqual(recordedRequests[0], {
			url: '/api/compat/files',
			method: 'PUT',
			body: { filename: 'test/icon.png', base64: 'aGVsbG8=' }
		});

		const res = await sys.getTavernFile('test/icon.png');
		assert.equal(res instanceof Response, true);
		assert.equal(await res.text(), 'hello-bytes');
		assert.equal(recordedRequests[1].url, '/api/compat/files?filename=test%2Ficon.png');
		assert.equal(recordedRequests[1].method, 'GET');

		const delResult = await sys.deleteTavernFile('test/icon.png');
		assert.equal(delResult, undefined);
		assert.equal(recordedRequests[2].url, '/api/compat/files?filename=test%2Ficon.png');
		assert.equal(recordedRequests[2].method, 'DELETE');
	});
});

describe('createThSystemBindings - Globals & Models (3 APIs)', () => {
	it('initializeGlobal sets globalThis, window, same-origin parent, and emits sticky event', () => {
		const { deps, stickyEvents } = makeDeps();
		const sys = createThSystemBindings(deps);

		const parentMock: Record<string, unknown> & { location: { origin: string } } = {
			location: { origin: 'https://app.local' }
		};
		const winMock: Record<string, unknown> & {
			parent: unknown;
			location: { origin: string };
		} = {
			parent: parentMock,
			location: { origin: 'https://app.local' }
		};
		const prevWin = (globalThis as Record<string, unknown>).window;
		(globalThis as Record<string, unknown>).window = winMock;

		const payload = { version: 2 };
		try {
			const ret = sys.initializeGlobal('TestPlugin', payload);
			assert.equal(ret, undefined);
			assert.equal((globalThis as Record<string, unknown>).TestPlugin, payload);
			assert.equal(winMock.TestPlugin, payload);
			assert.equal(parentMock.TestPlugin, payload);
			assert.deepEqual(stickyEvents, [{ event: 'global_TestPlugin_initialized', args: [payload] }]);

			// Cross-origin parent must not be mutated
			const crossOriginParent: Record<string, unknown> & { location: { origin: string } } = {
				location: { origin: 'https://other.example' }
			};
			winMock.parent = crossOriginParent;
			sys.initializeGlobal('CrossOriginCheck', 'secret');
			assert.equal(crossOriginParent.CrossOriginCheck, undefined);
		} finally {
			delete (globalThis as Record<string, unknown>).TestPlugin;
			delete (globalThis as Record<string, unknown>).CrossOriginCheck;
			if (prevWin === undefined) {
				delete (globalThis as Record<string, unknown>).window;
			} else {
				(globalThis as Record<string, unknown>).window = prevWin;
			}
		}
	});

	it('getProxyPresetNames returns a copy of bootstrap profiles', () => {
		const backing = ['Alpha', 'Beta'];
		const { deps } = makeDeps({
			getBootstrap: () => makeBootstrap({ profiles: backing })
		});
		const sys = createThSystemBindings(deps);

		const names = sys.getProxyPresetNames();
		assert.deepEqual(names, ['Alpha', 'Beta']);
		names.push('Mutated');
		assert.deepEqual(backing, ['Alpha', 'Beta']);
	});

	it('getModelList proxies custom apiurl and key via POST /api/compat/models', async () => {
		const { deps } = makeDeps();
		const sys = createThSystemBindings(deps);

		fetchHandler = () => jsonResponse({ models: ['gpt-4o', 'claude-sonnet'] });

		const models = await sys.getModelList({
			apiurl: 'https://llm.example/v1',
			key: 'sk-test'
		});
		assert.deepEqual(models, ['gpt-4o', 'claude-sonnet']);
		assert.deepEqual(recordedRequests[0], {
			url: '/api/compat/models',
			method: 'POST',
			body: { apiurl: 'https://llm.example/v1', key: 'sk-test' }
		});
	});
});

describe('createThSystemBindings - Lorebook helpers (6 APIs, ADR-0004)', () => {
	it('forwards createLorebook and deleteLorebook to worldbookOps', async () => {
		const { deps, worldbookCalls } = makeDeps();
		const sys = createThSystemBindings(deps);

		const created = await sys.createLorebook('NewBook', [{ name: 'Entry', content: 'Hi' }]);
		const deleted = await sys.deleteLorebook('OldBook');

		assert.equal(created, true);
		assert.equal(deleted, true);
		assert.deepEqual(worldbookCalls, [
			{ op: 'createWorldbook', args: ['NewBook', [{ name: 'Entry', content: 'Hi' }]] },
			{ op: 'deleteWorldbook', args: ['OldBook'] }
		]);
	});

	it('rebindCharWorldbooks rejects non-current character names before making requests', async () => {
		const { deps } = makeDeps();
		const sys = createThSystemBindings(deps);

		await assert.rejects(() => sys.rebindCharWorldbooks('Bob', { primary: 'BookC' }), {
			message: /only the current character/
		});
		assert.equal(recordedRequests.length, 0);
	});

	it('rebindCharWorldbooks swaps primary on character and chat, preserving additional', async () => {
		const lorebooks: Partial<LorebookItem>[] = [
			{ id: 1, name: 'BookA' },
			{ id: 2, name: 'BookB' },
			{ id: 3, name: 'BookC' }
		];
		const chatBound: Partial<ChatLorebook>[] = [
			{ id: 1, name: 'BookA' },
			{ id: 2, name: 'BookB' }
		];
		fetchHandler = (url, init) => {
			if (url === '/api/lorebooks') return jsonResponse(lorebooks);
			if (url === '/api/chats/42/lorebooks' && (init?.method ?? 'GET') === 'GET') {
				return jsonResponse(chatBound);
			}
			if (url === '/api/characters/7' && init?.method === 'PATCH') {
				return jsonResponse({ id: 7, lorebook_id: 3 });
			}
			if (url === '/api/chats/42/lorebooks' && init?.method === 'PUT') {
				return jsonResponse([
					{ id: 3, name: 'BookC' },
					{ id: 2, name: 'BookB' }
				]);
			}
			return jsonResponse({}, 404);
		};

		const { deps } = makeDeps();
		const sys = createThSystemBindings(deps);
		await sys.rebindCharWorldbooks('Alice', { primary: 'BookC' });

		assert.deepEqual(
			recordedRequests.find((r) => r.method === 'PATCH'),
			{ url: '/api/characters/7', method: 'PATCH', body: { lorebook_id: 3 } }
		);
		assert.deepEqual(
			recordedRequests.find((r) => r.method === 'PUT'),
			{ url: '/api/chats/42/lorebooks', method: 'PUT', body: { ids: [3, 2] } }
		);
		assert.equal(compatReport.snapshot().unimplemented.length, 0);
	});

	it('setCurrentCharLorebooks binds additional only to current chat and reports ADR-0004 note', async () => {
		const lorebooks: Partial<LorebookItem>[] = [
			{ id: 1, name: 'BookA' },
			{ id: 2, name: 'BookB' },
			{ id: 3, name: 'BookC' }
		];
		const chatBound: Partial<ChatLorebook>[] = [{ id: 1, name: 'BookA' }];
		fetchHandler = (url, init) => {
			if (url === '/api/lorebooks') return jsonResponse(lorebooks);
			if (url === '/api/chats/42/lorebooks' && (init?.method ?? 'GET') === 'GET') {
				return jsonResponse(chatBound);
			}
			if (url === '/api/chats/42/lorebooks' && init?.method === 'PUT') {
				return jsonResponse([
					{ id: 1, name: 'BookA' },
					{ id: 3, name: 'BookC' }
				]);
			}
			return jsonResponse({}, 404);
		};

		const { deps } = makeDeps();
		const sys = createThSystemBindings(deps);
		await sys.setCurrentCharLorebooks({ additional: ['BookC'] });

		assert.equal(
			recordedRequests.find((r) => r.method === 'PATCH'),
			undefined
		);
		assert.deepEqual(
			recordedRequests.find((r) => r.method === 'PUT'),
			{ url: '/api/chats/42/lorebooks', method: 'PUT', body: { ids: [1, 3] } }
		);
		const unimpl = compatReport.snapshot().unimplemented.map((u) => u.api);
		assert.ok(
			unimpl.some((api) => api.includes('setCurrentCharLorebooks') && api.includes('ADR-0004'))
		);
	});

	it('rebindCharWorldbooks fails before mutating if a referenced worldbook is missing', async () => {
		fetchHandler = (url) => {
			if (url === '/api/lorebooks') return jsonResponse([{ id: 1, name: 'BookA' }]);
			return jsonResponse({}, 404);
		};

		const { deps } = makeDeps();
		const sys = createThSystemBindings(deps);
		await assert.rejects(
			() => sys.rebindCharWorldbooks('current', { primary: 'BookA', additional: ['Missing'] }),
			{ message: /Worldbook "Missing" not found/ }
		);
		assert.equal(
			recordedRequests.find((r) => r.method === 'PATCH' || r.method === 'PUT'),
			undefined
		);
	});

	it('rebindGlobalWorldbooks resolves for empty array and rejects for non-empty (C16)', async () => {
		const { deps } = makeDeps();
		const sys = createThSystemBindings(deps);

		await assert.doesNotReject(() => sys.rebindGlobalWorldbooks([]));
		assert.equal(compatReport.snapshot().unimplemented.length, 0);

		await assert.rejects(() => sys.rebindGlobalWorldbooks(['GlobalBook']), {
			message: /ADR-0004/
		});
		const unimpl = compatReport.snapshot().unimplemented.map((u) => u.api);
		assert.ok(unimpl.includes('rebindGlobalWorldbooks'));
	});

	it('setLorebookSettings is a synchronous no-op that reports unimplemented (P1.2)', () => {
		const { deps } = makeDeps();
		const sys = createThSystemBindings(deps);

		const ret = sys.setLorebookSettings({ scan_depth: 9 });
		assert.equal(ret, undefined);
		const unimpl = compatReport.snapshot().unimplemented.map((u) => u.api);
		assert.ok(unimpl.includes('setLorebookSettings'));
	});
});
