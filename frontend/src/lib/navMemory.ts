import type { RouteName } from '../router.ts';

export type StorageLike = Pick<Storage, 'getItem' | 'setItem' | 'removeItem'>;

export const CARDS_PATH_KEY = 'at.nav.cardsPath';

const CARDS_SECTION_ROUTES: ReadonlySet<RouteName> = new Set([
	'home',
	'character',
	'chat',
	'lorebook'
]);

export function defaultSessionStorage(): StorageLike | null {
	if (typeof window === 'undefined') return null;
	try {
		return window.sessionStorage;
	} catch {
		return null;
	}
}

export function isCardsSection(routeName: RouteName): boolean {
	return CARDS_SECTION_ROUTES.has(routeName);
}

export function isNavActive(id: string, routeName: RouteName): boolean {
	if (id === 'cards') {
		return isCardsSection(routeName);
	}
	return routeName === id;
}

export function rememberCardsPath(
	path: string,
	storage: StorageLike | null = defaultSessionStorage()
): void {
	if (!storage || !path || !path.startsWith('/') || path.startsWith('//')) return;
	try {
		storage.setItem(CARDS_PATH_KEY, path);
	} catch {
		// ignore storage errors (quota, private mode)
	}
}

export function cardsNavHref(
	currentRouteName: RouteName,
	storage: StorageLike | null = defaultSessionStorage()
): string {
	if (isCardsSection(currentRouteName) || !storage) return '/';
	try {
		const saved = storage.getItem(CARDS_PATH_KEY);
		if (!saved || !saved.startsWith('/') || saved.startsWith('//')) return '/';
		return saved;
	} catch {
		return '/';
	}
}

export function chatDraftKey(chatId: number): string {
	return `at.draft.${chatId}`;
}

export function getChatDraft(
	chatId: number,
	storage: StorageLike | null = defaultSessionStorage()
): string {
	if (!storage) return '';
	try {
		return storage.getItem(chatDraftKey(chatId)) ?? '';
	} catch {
		return '';
	}
}

export function setChatDraft(
	chatId: number,
	text: string,
	storage: StorageLike | null = defaultSessionStorage()
): void {
	if (!storage) return;
	try {
		if (!text) {
			storage.removeItem(chatDraftKey(chatId));
		} else {
			storage.setItem(chatDraftKey(chatId), text);
		}
	} catch {
		// ignore storage errors (quota, private mode)
	}
}

export function clearChatDraft(
	chatId: number,
	storage: StorageLike | null = defaultSessionStorage()
): void {
	if (!storage) return;
	try {
		storage.removeItem(chatDraftKey(chatId));
	} catch {
		// ignore storage errors (quota, private mode)
	}
}
