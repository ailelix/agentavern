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
}

export interface CompatGlobal {
	initChat?: (chatId: number, hooks?: Record<string, unknown>) => Promise<void>;
	setHooks?: (hooks: Record<string, unknown>) => void;
	refreshCache?: (chatId?: number) => Promise<void>;
	emitHostEvent?: (event: string, ...args: unknown[]) => Promise<void>;
	captureMvuData?: (floors: number[]) => Record<number, MvuData>;
	emitMvuVariableUpdates?: (oldData: Record<number, MvuData>) => Promise<void>;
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

export function consumeInjectedPromptsIfLoaded(): CompatInjectPrompt[] {
	return loadedCompat?.consumeInjectedPrompts?.() ?? [];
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
		loadPromise = import('../../compat/index.ts').then((mod) => {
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
