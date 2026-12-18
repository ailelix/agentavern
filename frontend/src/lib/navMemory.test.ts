import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import {
	CARDS_PATH_KEY,
	cardsNavHref,
	chatDraftKey,
	clearChatDraft,
	getChatDraft,
	isCardsSection,
	isNavActive,
	rememberCardsPath,
	setChatDraft,
	type StorageLike
} from './navMemory.ts';

function createFakeStorage(initial: Record<string, string> = {}): StorageLike & {
	data: Map<string, string>;
} {
	const data = new Map(Object.entries(initial));
	return {
		data,
		getItem: (key: string) => data.get(key) ?? null,
		setItem: (key: string, value: string) => {
			data.set(key, value);
		},
		removeItem: (key: string) => {
			data.delete(key);
		}
	};
}

function createThrowingStorage(): StorageLike {
	return {
		getItem: () => {
			throw new Error('blocked');
		},
		setItem: () => {
			throw new Error('blocked');
		},
		removeItem: () => {
			throw new Error('blocked');
		}
	};
}

describe('navMemory', () => {
	it('identifies cards section routes and active nav items', () => {
		assert.equal(isCardsSection('home'), true);
		assert.equal(isCardsSection('character'), true);
		assert.equal(isCardsSection('chat'), true);
		assert.equal(isCardsSection('lorebook'), true);
		assert.equal(isCardsSection('models'), false);
		assert.equal(isCardsSection('presets'), false);
		assert.equal(isCardsSection('settings'), false);
		assert.equal(isCardsSection('login'), false);
		assert.equal(isCardsSection('notFound'), false);

		assert.equal(isNavActive('cards', 'chat'), true);
		assert.equal(isNavActive('cards', 'models'), false);
		assert.equal(isNavActive('models', 'models'), true);
		assert.equal(isNavActive('models', 'chat'), false);
	});

	it('remembers cards path and returns it only when outside the cards section', () => {
		const storage = createFakeStorage();
		assert.equal(cardsNavHref('settings', storage), '/');

		rememberCardsPath('/chats/42', storage);
		assert.equal(storage.data.get(CARDS_PATH_KEY), '/chats/42');

		assert.equal(cardsNavHref('models', storage), '/chats/42');
		assert.equal(cardsNavHref('presets', storage), '/chats/42');
		assert.equal(cardsNavHref('settings', storage), '/chats/42');

		assert.equal(cardsNavHref('home', storage), '/');
		assert.equal(cardsNavHref('character', storage), '/');
		assert.equal(cardsNavHref('chat', storage), '/');
		assert.equal(cardsNavHref('lorebook', storage), '/');
	});

	it('ignores unsafe paths and swallows storage errors', () => {
		const storage = createFakeStorage();
		rememberCardsPath('https://evil.example', storage);
		rememberCardsPath('//evil.example', storage);
		assert.equal(storage.data.get(CARDS_PATH_KEY), undefined);

		storage.setItem(CARDS_PATH_KEY, '//evil.example');
		assert.equal(cardsNavHref('settings', storage), '/');

		const broken = createThrowingStorage();
		assert.doesNotThrow(() => rememberCardsPath('/chats/1', broken));
		assert.equal(cardsNavHref('settings', broken), '/');
	});

	it('stores, restores, and clears per-chat drafts independently', () => {
		const storage = createFakeStorage();
		assert.equal(chatDraftKey(7), 'at.draft.7');
		assert.equal(getChatDraft(7, storage), '');

		setChatDraft(7, '你好', storage);
		setChatDraft(8, '再见', storage);
		assert.equal(storage.data.get('at.draft.7'), '你好');
		assert.equal(getChatDraft(7, storage), '你好');
		assert.equal(getChatDraft(8, storage), '再见');

		// Setting empty text removes the key
		setChatDraft(7, '', storage);
		assert.equal(storage.data.has('at.draft.7'), false);
		assert.equal(getChatDraft(7, storage), '');
		assert.equal(getChatDraft(8, storage), '再见');

		clearChatDraft(8, storage);
		assert.equal(storage.data.has('at.draft.8'), false);
		assert.equal(getChatDraft(8, storage), '');

		const broken = createThrowingStorage();
		assert.equal(getChatDraft(7, broken), '');
		assert.doesNotThrow(() => setChatDraft(7, 'x', broken));
		assert.doesNotThrow(() => clearChatDraft(7, broken));
	});
});
