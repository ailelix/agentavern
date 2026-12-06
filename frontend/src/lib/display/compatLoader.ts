export interface CompatGlobal {
	unregisterIframe?: (iframeId: string) => void;
	reportIframeError?: (info: {
		iframeId: string;
		floor?: number;
		message: string;
		stack?: string;
	}) => void;
	[key: string]: unknown;
}

let loadPromise: Promise<CompatGlobal> | null = null;

/**
 * Dynamically imports the compat host runtime on demand so it never enters
 * the main app's initial JS bundle.
 */
export function ensureCompatLoaded(): Promise<CompatGlobal> {
	if (typeof window === 'undefined') {
		return Promise.resolve({});
	}
	const w = window as unknown as { AgenTavernCompat?: CompatGlobal };
	if (w.AgenTavernCompat) {
		return Promise.resolve(w.AgenTavernCompat);
	}
	if (!loadPromise) {
		loadPromise = import('../../compat/index.ts').then((mod) => {
			return mod.installCompatHost();
		});
	}
	return loadPromise;
}
