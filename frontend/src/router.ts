export type RouteName =
	| 'home'
	| 'lorebook'
	| 'character'
	| 'chat'
	| 'models'
	| 'presets'
	| 'settings'
	| 'login'
	| 'notFound';

export type Route = {
	name: RouteName;
	params: Record<string, string>;
};

const POSITIVE_INT = /^[1-9]\d*$/;

export function matchRoute(path: string): Route {
	const withoutQuery = path.split(/[?#]/, 1)[0] || '/';
	const normalized = withoutQuery.replace(/\/+$/, '') || '/';

	if (normalized === '/') return { name: 'home', params: {} };
	if (normalized === '/models') return { name: 'models', params: {} };
	if (normalized === '/presets') return { name: 'presets', params: {} };
	if (normalized === '/settings') return { name: 'settings', params: {} };
	if (normalized === '/login') return { name: 'login', params: {} };

	const parts = normalized.slice(1).split('/');
	if (parts.length === 2 && POSITIVE_INT.test(parts[1])) {
		if (parts[0] === 'lorebooks') return { name: 'lorebook', params: { id: parts[1] } };
		if (parts[0] === 'characters') return { name: 'character', params: { id: parts[1] } };
		if (parts[0] === 'chats') return { name: 'chat', params: { id: parts[1] } };
	}

	return { name: 'notFound', params: {} };
}
