import type {
	ScopePatch,
	UserProfileChatMode,
	UserProfileScopeCard,
	UserProfileScopeChat
} from './types.ts';

export type { ScopePatch };

export function chatConfiguredEnabled(
	card: Pick<UserProfileScopeCard, 'enabled'>,
	chat: Pick<UserProfileScopeChat, 'mode'>
): boolean {
	return chat.mode === 'on' || (chat.mode === '' && card.enabled);
}

export function cardState(card: UserProfileScopeCard): 'all' | 'none' | 'some' {
	if (card.chats.length === 0) {
		return card.enabled ? 'all' : 'none';
	}
	let enabledCount = 0;
	for (const chat of card.chats) {
		if (chatConfiguredEnabled(card, chat)) {
			enabledCount++;
		}
	}
	if (enabledCount === card.chats.length) return 'all';
	if (enabledCount === 0) return 'none';
	return 'some';
}

export function toggleCard(card: UserProfileScopeCard): ScopePatch {
	const nextEnabled = cardState(card) !== 'all';
	return {
		cards: [{ id: card.id, enabled: nextEnabled }],
		chats: card.chats.map((chat) => ({ id: chat.id, mode: '' }))
	};
}

export function toggleChat(card: UserProfileScopeCard, chat: UserProfileScopeChat): ScopePatch {
	const current = chatConfiguredEnabled(card, chat);
	const next = !current;
	const mode: UserProfileChatMode = next === card.enabled ? '' : next ? 'on' : 'off';
	return {
		cards: [],
		chats: [{ id: chat.id, mode }]
	};
}

export function setAllScope(cards: UserProfileScopeCard[], enabled: boolean): ScopePatch {
	return {
		cards: cards.map((card) => ({ id: card.id, enabled })),
		chats: cards.flatMap((card) => card.chats.map((chat) => ({ id: chat.id, mode: '' })))
	};
}
