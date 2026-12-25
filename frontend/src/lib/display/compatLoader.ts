import type { MvuData } from '../../compat/mvu.ts';

export interface ScriptButtonView {
	name: string;
	visible?: boolean;
}

export interface CompatInjectPrompt {
	role: 'system' | 'user' | 'assistant';
	content: string;
	position?: string;
	depth?: number;
	order?: number;
}

export interface CompatGlobal {
	initChat?: (chatId: number, hooks?: Record<string, unknown>) => Promise<void>;
	setHooks?: (hooks: Record<string, unknown>) => void;
	refreshCache?: (chatId?: number) => Promise<void>;
	emitHostEvent?: (event: string, ...args: unknown[]) => Promise<void>;
	emitStickyHostEvent?: (event: string, ...args: unknown[]) => Promise<void>;
	maybeAutoParseMvu?: (floor?: number) => Promise<boolean>;
	registerMessageElement?: (floor: number, el: HTMLElement) => void;
	unregisterMessageElement?: (floor: number) => void;
	captureMvuData?: (floors: number[]) => Record<number, MvuData>;
	emitMvuVariableUpdates?: (oldData: Record<number, MvuData>) => Promise<void>;
	isEraCard?: () => boolean;
	getEraStatAt?: (floor: number) => Record<string, unknown>;
	emitEraWriteDone?: (opts?: { resync?: boolean; apiWrite?: boolean }) => Promise<void>;
	getAllScriptButtons?: () => Array<{ scriptId: string; buttons: ScriptButtonView[] }>;
	triggerScriptButton?: (ownerId: string, buttonName: string) => Promise<void>;
	unregisterIframe?: (iframeId: string) => void;
	setActivePreset?: (presetId: number | null) => Promise<void>;
	preloadScriptVars?: (scriptIds: string[]) => Promise<void>;
	flushWrites?: () => Promise<void>;
	consumeInjectedPrompts?: () => CompatInjectPrompt[];
	finishGenerationInjects?: () => void;
	reportIframeError?: (info: {
		iframeId: string;
		floor?: number;
		message: string;
		stack?: string;
	}) => void;
	[key: string]: unknown;
}

let loadPromise: Promise<CompatGlobal> | null = null;
let loadedCompat: CompatGlobal | null = null;
let pendingHooks: Record<string, unknown> | undefined;

export function setCompatHooks(hooks: Record<string, unknown>): void {
	pendingHooks = hooks;
	loadedCompat?.setHooks?.(hooks);
}

export function getLoadedCompat(): CompatGlobal | null {
	return loadedCompat;
}

export async function emitIfCompatLoaded(event: string, ...args: unknown[]): Promise<void> {
	await loadedCompat?.emitHostEvent?.(event, ...args);
}

export async function emitStickyHostEventIfLoaded(
	event: string,
	...args: unknown[]
): Promise<void> {
	await loadedCompat?.emitStickyHostEvent?.(event, ...args);
}

export async function maybeAutoParseMvuMessageIfLoaded(floor?: number): Promise<boolean> {
	if (!loadedCompat?.maybeAutoParseMvu) return false;
	return loadedCompat.maybeAutoParseMvu(floor);
}

export function registerMessageElementIfLoaded(floor: number, el: HTMLElement | null): void {
	if (!loadedCompat) return;
	if (el) {
		loadedCompat.registerMessageElement?.(floor, el);
	} else {
		loadedCompat.unregisterMessageElement?.(floor);
	}
}

export function captureMvuDataIfLoaded(floors: number[]): Record<number, MvuData> | null {
	return loadedCompat?.captureMvuData?.(floors) ?? null;
}

export async function emitMvuVariableUpdatesIfLoaded(
	oldData: Record<number, MvuData> | null
): Promise<void> {
	if (oldData === null) return;
	await loadedCompat?.emitMvuVariableUpdates?.(oldData);
}

export async function refreshCompatIfLoaded(chatId?: number): Promise<void> {
	await loadedCompat?.refreshCache?.(chatId);
}

export async function emitEraWriteDoneIfLoaded(opts?: {
	resync?: boolean;
	apiWrite?: boolean;
}): Promise<void> {
	await loadedCompat?.emitEraWriteDone?.(opts);
}

export function consumeInjectedPromptsIfLoaded(): CompatInjectPrompt[] {
	return loadedCompat?.consumeInjectedPrompts?.() ?? [];
}

/** SillyTavern pages expose jQuery globally; card frames reach it as `window.parent.$`. */
function loadHostJQuery(): Promise<void> {
	if ('jQuery' in window) return Promise.resolve();
	return new Promise((resolve) => {
		const el = document.createElement('script');
		el.src = '/compat/vendor/jquery.min.js';
		el.onload = () => resolve();
		el.onerror = () => resolve();
		document.head.append(el);
	});
}

/**
 * Dynamically imports the compat host runtime on demand so it never enters
 * the main app's initial JS bundle.
 */
export async function ensureCompatLoaded(chatId?: number): Promise<CompatGlobal> {
	if (typeof window === 'undefined') {
		return {};
	}
	if (!loadPromise) {
		loadPromise = Promise.all([import('../../compat/index.ts'), loadHostJQuery()]).then(([mod]) => {
			const inst = mod.installCompatHost();
			loadedCompat = inst;
			if (pendingHooks) {
				inst.setHooks?.(pendingHooks);
			}
			return inst;
		});
	}
	const compat = await loadPromise;
	loadedCompat = compat;
	if (pendingHooks) {
		compat.setHooks?.(pendingHooks);
	}
	if (chatId && compat.initChat) {
		await compat.initChat(chatId, pendingHooks);
	}
	return compat;
}
