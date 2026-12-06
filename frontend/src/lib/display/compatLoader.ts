export interface CompatGlobal {
	initChat?: (chatId: number, hooks?: Record<string, unknown>) => Promise<void>;
	refreshCache?: (chatId?: number) => Promise<void>;
	emitHostEvent?: (event: string, ...args: unknown[]) => Promise<void>;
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
export async function ensureCompatLoaded(chatId?: number): Promise<CompatGlobal> {
	if (typeof window === 'undefined') {
		return {};
	}
	const w = window as unknown as { AgenTavernCompat?: CompatGlobal };
	if (!loadPromise) {
		loadPromise = import('../../compat/index.ts').then((mod) => {
			return mod.installCompatHost();
		});
	}
	const compat = await loadPromise;
	if (chatId && compat.initChat) {
		await compat.initChat(chatId);
	}
	return compat;
}
