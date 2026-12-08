import { matchRoute, type Route } from './router.ts';

function readInitialRoute(): Route {
	if (typeof window === 'undefined') {
		return { name: 'home', params: {} };
	}
	return matchRoute(window.location.pathname);
}

export const currentRoute: Route = $state(readInitialRoute());

function syncFromLocation() {
	const next = matchRoute(window.location.pathname);
	currentRoute.name = next.name;
	currentRoute.params = next.params;
}

export function navigate(path: string, opts?: { replace?: boolean }) {
	if (typeof window === 'undefined') return;
	const url = new URL(path, window.location.origin);
	const target = url.pathname + url.search + url.hash;
	const current = window.location.pathname + window.location.search + window.location.hash;
	if (opts?.replace) {
		window.history.replaceState(null, '', target);
	} else if (target !== current) {
		window.history.pushState(null, '', target);
	}
	syncFromLocation();
}

export function installLinkInterceptor(): () => void {
	if (typeof window === 'undefined') return () => {};

	const onClick = (event: MouseEvent) => {
		if (
			event.defaultPrevented ||
			event.button !== 0 ||
			event.metaKey ||
			event.ctrlKey ||
			event.shiftKey ||
			event.altKey
		) {
			return;
		}
		const target = event.target as Element | null;
		const anchor = target?.closest?.('a');
		if (!anchor || !anchor.hasAttribute('href')) return;
		if (anchor.target === '_blank' || anchor.hasAttribute('download')) return;
		const rel = anchor.getAttribute('rel') || '';
		if (rel.split(/\s+/).includes('external')) return;

		let url: URL;
		try {
			url = new URL(anchor.href, window.location.href);
		} catch {
			return;
		}
		if (url.origin !== window.location.origin) return;
		if (!url.pathname.startsWith('/') || url.pathname.startsWith('/api/')) return;

		event.preventDefault();
		navigate(url.pathname + url.search + url.hash);
	};

	const onPopState = () => {
		syncFromLocation();
	};

	document.addEventListener('click', onClick);
	window.addEventListener('popstate', onPopState);
	syncFromLocation();

	return () => {
		document.removeEventListener('click', onClick);
		window.removeEventListener('popstate', onPopState);
	};
}
