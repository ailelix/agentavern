import { api } from '../lib/api.ts';
import { compatReport } from '../lib/compatReport.ts';
import type { ThResourceDeps } from './types.ts';
import type { CharWorldbookNames, LorebookSettings, WorldbookEntryInput } from './worldbook.ts';

export interface ExtensionInstallationInfo {
	id: string;
	name: string;
	type: 'global';
	version: string;
}

export interface CustomModelApi {
	apiurl: string;
	key?: string;
}

const TAVERN_HELPER_EXTENSION_ID = 'JS-Slash-Runner';

const BUILTIN_EXTENSIONS: ReadonlyArray<{
	info: ExtensionInstallationInfo;
	aliases: ReadonlyArray<string>;
}> = [
	{
		info: {
			id: 'JS-Slash-Runner',
			name: 'TavernHelper',
			type: 'global',
			version: '4.13.1'
		},
		aliases: ['js-slash-runner', 'tavernhelper', 'tavern-helper', 'tavern_helper']
	},
	{
		info: {
			id: 'MagVarUpdate',
			name: 'MagVarUpdate',
			type: 'global',
			version: '1.0.0'
		},
		aliases: ['magvarupdate', 'mvu', 'mag-var-update', 'mag_var_update']
	},
	{
		info: {
			id: 'ST-Prompt-Template',
			name: 'ST-Prompt-Template',
			type: 'global',
			version: '1.0.0'
		},
		aliases: ['st-prompt-template', 'stprompttemplate', 'st_prompt_template', 'prompt-template']
	}
];

function resolveBuiltinExtension(id: string): ExtensionInstallationInfo | null {
	if (typeof id !== 'string') return null;
	const normalized = id.trim().toLowerCase();
	if (!normalized) return null;
	const slashIdx = normalized.lastIndexOf('/');
	const base = slashIdx !== -1 ? normalized.slice(slashIdx + 1) : normalized;
	for (const entry of BUILTIN_EXTENSIONS) {
		if (entry.aliases.includes(normalized) || entry.aliases.includes(base)) {
			return { ...entry.info };
		}
	}
	return null;
}

export interface ThSystemBindings {
	// Extensions (9)
	isAdmin: () => boolean;
	getTavernHelperExtensionId: () => string;
	getExtensionType: (id: string) => 'global' | null;
	isInstalledExtension: (id: string) => boolean;
	getExtensionInstallationInfo: (id: string) => Promise<ExtensionInstallationInfo | null>;
	installExtension: (...args: unknown[]) => Promise<never>;
	uninstallExtension: (...args: unknown[]) => Promise<never>;
	reinstallExtension: (...args: unknown[]) => Promise<never>;
	updateExtension: (...args: unknown[]) => Promise<never>;
	// Files (3)
	getTavernFile: (filename: string) => Promise<Response>;
	uploadTavernFile: (filename: string, base64: string) => Promise<string>;
	deleteTavernFile: (filename: string) => Promise<void>;
	// Globals & Models (3)
	initializeGlobal: (name: string, value: unknown) => void;
	getProxyPresetNames: () => string[];
	getModelList: (customApi: CustomModelApi) => Promise<string[]>;
	// Lorebook helpers (6)
	createLorebook: (name: string, entries?: WorldbookEntryInput[]) => Promise<boolean>;
	deleteLorebook: (name: string) => Promise<boolean>;
	rebindCharWorldbooks: (
		charName: string,
		worldbooks: Partial<CharWorldbookNames>
	) => Promise<void>;
	setCurrentCharLorebooks: (worldbooks: Partial<CharWorldbookNames>) => Promise<void>;
	rebindGlobalWorldbooks: (names: string[]) => Promise<void>;
	setLorebookSettings: (settings: Partial<LorebookSettings>) => void;
}

export function createThSystemBindings(deps: ThResourceDeps): ThSystemBindings {
	const rejectExtensionMutation = (apiName: string): Promise<never> => {
		compatReport.recordUnimplemented(deps.getCardName(), apiName);
		return Promise.reject(
			new Error(
				`AgenTavern does not support ${apiName}: installing or modifying third-party SillyTavern extensions is disabled.`
			)
		);
	};

	// Extensions (9)
	const isAdmin = (): boolean => true;

	const getTavernHelperExtensionId = (): string => TAVERN_HELPER_EXTENSION_ID;

	const getExtensionType = (id: string): 'global' | null =>
		resolveBuiltinExtension(id)?.type ?? null;

	const isInstalledExtension = (id: string): boolean => resolveBuiltinExtension(id) !== null;

	const getExtensionInstallationInfo = async (
		id: string
	): Promise<ExtensionInstallationInfo | null> => resolveBuiltinExtension(id);

	const installExtension = (..._args: unknown[]): Promise<never> =>
		rejectExtensionMutation('installExtension');

	const uninstallExtension = (..._args: unknown[]): Promise<never> =>
		rejectExtensionMutation('uninstallExtension');

	const reinstallExtension = (..._args: unknown[]): Promise<never> =>
		rejectExtensionMutation('reinstallExtension');

	const updateExtension = (..._args: unknown[]): Promise<never> =>
		rejectExtensionMutation('updateExtension');

	// Files (3)
	const getTavernFile = (filename: string): Promise<Response> => api.getTavernFile(filename);

	const uploadTavernFile = async (filename: string, base64: string): Promise<string> => {
		const res = await api.uploadTavernFile(filename, base64);
		return res.url;
	};

	const deleteTavernFile = (filename: string): Promise<void> => api.deleteTavernFile(filename);

	// Globals & Models (3)
	const initializeGlobal = (name: string, value: unknown): void => {
		if (typeof name !== 'string' || !name) return;
		(globalThis as Record<string, unknown>)[name] = value;

		const win = (
			globalThis as unknown as {
				window?: Record<string, unknown> & {
					parent?: unknown;
					location?: { origin?: string };
				};
			}
		).window;

		if (win && typeof win === 'object') {
			win[name] = value;
			try {
				const parent = win.parent as
					(Record<string, unknown> & { location?: { origin?: string } }) | undefined;
				if (parent && parent !== win) {
					const winOrigin = win.location?.origin;
					const parentOrigin = parent.location?.origin;
					if (!winOrigin || !parentOrigin || winOrigin === parentOrigin) {
						parent[name] = value;
					}
				}
			} catch {
				// Ignore cross-origin window.parent access errors.
			}
		}

		try {
			const emitted = deps.emitStickyEvent(`global_${name}_initialized`, value);
			if (emitted && typeof emitted.catch === 'function') {
				void emitted.catch((err) => {
					console.warn('[AgenTavernCompat] initializeGlobal emitStickyEvent failed:', name, err);
				});
			}
		} catch (err) {
			console.warn('[AgenTavernCompat] initializeGlobal emitStickyEvent threw:', name, err);
		}
	};

	const getProxyPresetNames = (): string[] => {
		const profiles = deps.getBootstrap().profiles;
		return Array.isArray(profiles) ? [...profiles] : [];
	};

	const getModelList = (customApi: CustomModelApi): Promise<string[]> =>
		api.fetchCustomModels(customApi.apiurl, customApi.key);

	// Lorebook helpers (6, strictly following ADR-0004 and P1.2)
	const createLorebook = (name: string, entries?: WorldbookEntryInput[]): Promise<boolean> =>
		deps.getWorldbookOps().createWorldbook(name, entries);

	const deleteLorebook = (name: string): Promise<boolean> =>
		deps.getWorldbookOps().deleteWorldbook(name);

	const applyCurrentCharLorebooks = async (
		apiName: string,
		worldbooks: Partial<CharWorldbookNames>
	): Promise<void> => {
		const input = worldbooks ?? {};
		const hasPrimary = Object.prototype.hasOwnProperty.call(input, 'primary');
		const hasAdditional = Object.prototype.hasOwnProperty.call(input, 'additional');
		if (!hasPrimary && !hasAdditional) return;

		const charId = deps.getCharacterId();
		const chatId = deps.getChatId();
		if (!charId && !chatId) {
			throw new Error(`${apiName}: no active character or chat`);
		}

		const books = await api.listLorebooks();
		const bookByName = new Map(books.map((b) => [b.name, b]));
		const requireBook = (name: string) => {
			const found = bookByName.get(name);
			if (!found) {
				throw new Error(`Worldbook "${name}" not found`);
			}
			return found;
		};

		let nextPrimaryId: number | null | undefined = undefined;
		if (hasPrimary) {
			if (input.primary === null || input.primary === '') {
				nextPrimaryId = null;
			} else if (typeof input.primary === 'string') {
				nextPrimaryId = requireBook(input.primary).id;
			}
		}

		let resolvedAdditionalIds: number[] | undefined = undefined;
		if (hasAdditional) {
			const rawAdditional = Array.isArray(input.additional) ? input.additional : [];
			resolvedAdditionalIds = rawAdditional
				.filter((name): name is string => typeof name === 'string' && name.length > 0)
				.map((name) => requireBook(name).id);
		}

		const currentNames = deps.getWorldbookOps().getCharWorldbookNames();
		const currentBound = chatId ? await api.getChatLorebooks(chatId) : [];

		// Report ADR-0004 divergence: additional lorebooks only bind to the current chat.
		if (hasAdditional) {
			compatReport.recordUnimplemented(
				deps.getCardName(),
				`${apiName} (additional binds to current chat only per ADR-0004)`
			);
		}

		// Primary updates Character.LorebookID (affects new chats) and swaps old primary on current chat.
		if (hasPrimary && nextPrimaryId !== undefined && charId) {
			await api.patchCharacter(charId, { lorebook_id: nextPrimaryId });
		}

		if (chatId) {
			const oldPrimaryBook = currentNames.primary
				? bookByName.get(currentNames.primary)
				: undefined;
			const oldPrimaryId = oldPrimaryBook?.id ?? null;

			const effectivePrimaryId = hasPrimary ? (nextPrimaryId ?? null) : oldPrimaryId;
			const additionalIds =
				resolvedAdditionalIds ?? currentBound.map((b) => b.id).filter((id) => id !== oldPrimaryId);

			const nextIds: number[] = [];
			const seen = new Set<number>();
			const pushUnique = (id: number | null) => {
				if (id === null || seen.has(id)) return;
				seen.add(id);
				nextIds.push(id);
			};
			pushUnique(effectivePrimaryId);
			for (const id of additionalIds) {
				pushUnique(id);
			}

			await api.setChatLorebooks(chatId, nextIds);
		}
	};

	const rebindCharWorldbooks = async (
		charName: string,
		worldbooks: Partial<CharWorldbookNames>
	): Promise<void> => {
		const currentCardName = deps.getCardName();
		if (charName !== 'current' && charName !== currentCardName) {
			throw new Error(
				`rebindCharWorldbooks: only the current character ("${currentCardName}") is supported, got "${charName}"`
			);
		}
		await applyCurrentCharLorebooks('rebindCharWorldbooks', worldbooks);
	};

	const setCurrentCharLorebooks = async (
		worldbooks: Partial<CharWorldbookNames>
	): Promise<void> => {
		await applyCurrentCharLorebooks('setCurrentCharLorebooks', worldbooks);
	};

	const rebindGlobalWorldbooks = async (names: string[]): Promise<void> => {
		if (Array.isArray(names) && names.length === 0) {
			return;
		}
		compatReport.recordUnimplemented(deps.getCardName(), 'rebindGlobalWorldbooks');
		throw new Error(
			'AgenTavern does not support global worldbooks (ADR-0004): worldbooks are bound per chat.'
		);
	};

	const setLorebookSettings = (_settings: Partial<LorebookSettings>): void => {
		compatReport.recordUnimplemented(deps.getCardName(), 'setLorebookSettings');
	};

	return {
		isAdmin,
		getTavernHelperExtensionId,
		getExtensionType,
		isInstalledExtension,
		getExtensionInstallationInfo,
		installExtension,
		uninstallExtension,
		reinstallExtension,
		updateExtension,
		getTavernFile,
		uploadTavernFile,
		deleteTavernFile,
		initializeGlobal,
		getProxyPresetNames,
		getModelList,
		createLorebook,
		deleteLorebook,
		rebindCharWorldbooks,
		setCurrentCharLorebooks,
		rebindGlobalWorldbooks,
		setLorebookSettings
	};
}
