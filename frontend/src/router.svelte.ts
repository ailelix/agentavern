import { backDismiss } from './lib/backDismiss.ts';
import { matchRoute, type Route } from './router.ts';

function readInitialRoute(): Route {
	if (typeof window === 'undefined') {
		return { name: 'home', params: {} };
	}
	return matchRoute(window.location.pathname);
}

export const currentRoute: Route = $state(readInitialRoute());

let syncedPath = typeof window === 'undefined' ? '' : window.location.pathname;

function syncFromLocation() {
	syncedPath = window.location.pathname;
	const next = matchRoute(window.location.pathname);
	currentRoute.name = next.name;
	currentRoute.params = next.params;
}

export function navigate(path: string, opts?: { replace?: boolean }) {
	if (typeof window === 'undefined') return;
	const url = new URL(path, window.location.origin);
	const target = url.pathname + url.search + url.hash;
	const current = window.location.pathname + window.location.search + window.location.hash;
	// An open overlay's history entry gives way to the new page, so back returns to the page itself.
	if (opts?.replace || (target !== current && backDismiss?.isOverlayEntry())) {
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
		backDismiss?.handlePop();
		// Overlay entries share the page's URL; re-syncing would needlessly re-run route effects.
		if (window.location.pathname !== syncedPath) syncFromLocation();
	};

	document.addEventListener('click', onClick);
	window.addEventListener('popstate', onPopState);
	syncFromLocation();
	// Reloaded with an overlay open: the overlay is gone, so drop its leftover entry.
	if (backDismiss?.isOverlayEntry()) window.history.back();

	return () => {
		document.removeEventListener('click', onClick);
		window.removeEventListener('popstate', onPopState);
	};
}
