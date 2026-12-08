import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { matchRoute } from './router.ts';

describe('matchRoute', () => {
	it('matches chat route with positive integer id', () => {
		assert.deepEqual(matchRoute('/chats/12'), { name: 'chat', params: { id: '12' } });
	});

	it('rejects non-numeric id as notFound', () => {
		assert.deepEqual(matchRoute('/chats/abc'), { name: 'notFound', params: {} });
		assert.deepEqual(matchRoute('/chats/0'), { name: 'notFound', params: {} });
		assert.deepEqual(matchRoute('/characters/-1'), { name: 'notFound', params: {} });
	});

	it('strips trailing slash', () => {
		assert.deepEqual(matchRoute('/settings/'), { name: 'settings', params: {} });
	});

	it('matches home route', () => {
		assert.deepEqual(matchRoute('/'), { name: 'home', params: {} });
	});

	it('ignores query string when matching', () => {
		assert.deepEqual(matchRoute('/lorebooks/3?x=1'), { name: 'lorebook', params: { id: '3' } });
	});

	it('matches remaining static and entity routes', () => {
		assert.deepEqual(matchRoute('/characters/7'), { name: 'character', params: { id: '7' } });
		assert.deepEqual(matchRoute('/models'), { name: 'models', params: {} });
		assert.deepEqual(matchRoute('/presets'), { name: 'presets', params: {} });
		assert.deepEqual(matchRoute('/login'), { name: 'login', params: {} });
	});

	it('returns notFound for unknown routes', () => {
		assert.deepEqual(matchRoute('/nope'), { name: 'notFound', params: {} });
	});
});
