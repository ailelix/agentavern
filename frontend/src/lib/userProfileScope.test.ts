import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { cardState, setAllScope, toggleCard, toggleChat } from './userProfileScope.ts';
import type { UserProfileScopeCard } from './types.ts';

function makeCard(
	enabled: boolean,
	chats: Array<{ id: number; mode: '' | 'on' | 'off'; effective?: boolean }>
): UserProfileScopeCard {
	return {
		id: 1,
		name: 'Alice',
		enabled,
		chats: chats.map((c) => ({
			id: c.id,
			title: `Chat ${c.id}`,
			mode: c.mode,
			effective: c.effective ?? (c.mode === 'on' || (c.mode === '' && enabled))
		}))
	};
}

describe('userProfileScope', () => {
	it('computes cardState for all, none, some, and empty chats', () => {
		assert.equal(
			cardState(
				makeCard(true, [
					{ id: 10, mode: '' },
					{ id: 11, mode: '' }
				])
			),
			'all'
		);
		assert.equal(
			cardState(
				makeCard(false, [
					{ id: 10, mode: '' },
					{ id: 11, mode: '' }
				])
			),
			'none'
		);
		assert.equal(
			cardState(
				makeCard(true, [
					{ id: 10, mode: '' },
					{ id: 11, mode: 'off' }
				])
			),
			'some'
		);
		assert.equal(
			cardState(
				makeCard(false, [
					{ id: 10, mode: 'on' },
					{ id: 11, mode: '' }
				])
			),
			'some'
		);
		assert.equal(cardState(makeCard(true, [])), 'all');
		assert.equal(cardState(makeCard(false, [])), 'none');

		// Even when server reports effective=false (master off), cardState treats master as on.
		assert.equal(
			cardState(
				makeCard(true, [
					{ id: 10, mode: '', effective: false },
					{ id: 11, mode: 'off', effective: false }
				])
			),
			'some'
		);
	});

	it('toggleCard turns off an all-enabled card and resets all chat modes to empty', () => {
		const card = makeCard(true, [
			{ id: 10, mode: '' },
			{ id: 11, mode: 'on' }
		]);
		assert.deepEqual(toggleCard(card), {
			cards: [{ id: 1, enabled: false }],
			chats: [
				{ id: 10, mode: '' },
				{ id: 11, mode: '' }
			]
		});
	});

	it('toggleCard turns on a partially enabled or disabled card and resets chat modes', () => {
		const partial = makeCard(true, [
			{ id: 10, mode: '' },
			{ id: 11, mode: 'off' }
		]);
		assert.deepEqual(toggleCard(partial), {
			cards: [{ id: 1, enabled: true }],
			chats: [
				{ id: 10, mode: '' },
				{ id: 11, mode: '' }
			]
		});
	});

	it('toggleChat sets off on enabled card, then back to empty on second toggle', () => {
		const card = makeCard(true, [{ id: 10, mode: '' }]);
		assert.deepEqual(toggleChat(card, card.chats[0]), {
			cards: [],
			chats: [{ id: 10, mode: 'off' }]
		});

		const cardWithOff = makeCard(true, [{ id: 10, mode: 'off' }]);
		assert.deepEqual(toggleChat(cardWithOff, cardWithOff.chats[0]), {
			cards: [],
			chats: [{ id: 10, mode: '' }]
		});
	});

	it('toggleChat sets on on disabled card, then back to empty on second toggle', () => {
		const card = makeCard(false, [{ id: 10, mode: '' }]);
		assert.deepEqual(toggleChat(card, card.chats[0]), {
			cards: [],
			chats: [{ id: 10, mode: 'on' }]
		});

		const cardWithOn = makeCard(false, [{ id: 10, mode: 'on' }]);
		assert.deepEqual(toggleChat(cardWithOn, cardWithOn.chats[0]), {
			cards: [],
			chats: [{ id: 10, mode: '' }]
		});
	});

	it('setAllScope sets every card and clears all per-chat overrides', () => {
		const card1 = makeCard(false, [
			{ id: 10, mode: 'on' },
			{ id: 11, mode: '' }
		]);
		const card2: UserProfileScopeCard = {
			...makeCard(true, [{ id: 20, mode: 'off' }]),
			id: 2,
			name: 'Bob'
		};
		const card3: UserProfileScopeCard = {
			...makeCard(false, []),
			id: 3,
			name: 'Carol'
		};

		assert.deepEqual(setAllScope([card1, card2, card3], true), {
			cards: [
				{ id: 1, enabled: true },
				{ id: 2, enabled: true },
				{ id: 3, enabled: true }
			],
			chats: [
				{ id: 10, mode: '' },
				{ id: 11, mode: '' },
				{ id: 20, mode: '' }
			]
		});

		assert.deepEqual(setAllScope([card1, card2, card3], false), {
			cards: [
				{ id: 1, enabled: false },
				{ id: 2, enabled: false },
				{ id: 3, enabled: false }
			],
			chats: [
				{ id: 10, mode: '' },
				{ id: 11, mode: '' },
				{ id: 20, mode: '' }
			]
		});

		assert.deepEqual(setAllScope([], true), { cards: [], chats: [] });
	});
});
