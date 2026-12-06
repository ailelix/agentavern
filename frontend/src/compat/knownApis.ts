/**
 * Names of TavernHelper (JS-Slash-Runner) global functions that cards may call
 * as bare identifiers. Only the names are listed here (for interoperability);
 * the implementations live in index.ts.
 *
 * Any name in this list that the host does not implement is still defined in
 * card iframes as a stub that reports to the compat panel. Without the stub a
 * bare call such as `getAllVariables()` throws a ReferenceError, which cards
 * often swallow in try/catch — the card then silently renders empty and the
 * compat panel shows nothing.
 */
export const KNOWN_TAVERN_HELPER_APIS: readonly string[] = [
	// audio
	'playAudio',
	'pauseAudio',
	'getAudioList',
	'replaceAudioList',
	'appendAudioList',
	'getAudioSettings',
	'setAudioSettings',
	'getCurrentAudio',
	// character
	'getCharacterNames',
	'getCharacterIds',
	'getCurrentCharacterName',
	'getCurrentCharacterId',
	'createCharacter',
	'createOrReplaceCharacter',
	'deleteCharacter',
	'getCharacter',
	'replaceCharacter',
	'updateCharacterWith',
	// chat messages
	'getChatMessages',
	'setChatMessages',
	'createChatMessages',
	'deleteChatMessages',
	'rotateChatMessages',
	// displayed messages
	'retrieveDisplayedMessage',
	'formatAsDisplayedMessage',
	'refreshOneMessage',
	// extensions
	'isAdmin',
	'getTavernHelperExtensionId',
	'getExtensionType',
	'getExtensionInstallationInfo',
	'isInstalledExtension',
	'installExtension',
	'uninstallExtension',
	'reinstallExtension',
	'updateExtension',
	// files
	'getTavernFile',
	'uploadTavernFile',
	'deleteTavernFile',
	// generation
	'generate',
	'generateRaw',
	'getProxyPresetNames',
	'getModelList',
	'stopGenerationById',
	'stopAllGeneration',
	// globals
	'initializeGlobal',
	'waitGlobalInitialized',
	// raw import
	'importRawCharacter',
	'importRawChat',
	'importRawPreset',
	'importRawWorldbook',
	'importRawTavernRegex',
	// prompt injection
	'injectPrompts',
	'uninjectPrompts',
	// lorebooks
	'getLorebookSettings',
	'setLorebookSettings',
	'getLorebooks',
	'deleteLorebook',
	'createLorebook',
	'getCharLorebooks',
	'getCurrentCharPrimaryLorebook',
	'setCurrentCharLorebooks',
	'getChatLorebook',
	'setChatLorebook',
	'getOrCreateChatLorebook',
	'getLorebookEntries',
	'replaceLorebookEntries',
	'updateLorebookEntriesWith',
	'setLorebookEntries',
	'createLorebookEntries',
	'deleteLorebookEntries',
	// macro-like
	'registerMacroLike',
	'unregisterMacroLike',
	// personas
	'getPersonaNames',
	'getPersonaIds',
	'getCurrentPersonaName',
	'getCurrentPersonaId',
	'getPersonaAvatarPath',
	'getPersona',
	'createPersona',
	'createOrReplacePersona',
	'deletePersona',
	'replacePersona',
	'updatePersonaWith',
	// presets
	'isPresetNormalPrompt',
	'isPresetSystemPrompt',
	'isPresetPlaceholderPrompt',
	'getPresetNames',
	'getLoadedPresetName',
	'loadPreset',
	'getPreset',
	'createPreset',
	'createOrReplacePreset',
	'deletePreset',
	'renamePreset',
	'replacePreset',
	'updatePresetWith',
	'setPreset',
	// raw character
	'getCharData',
	'getCharAvatarPath',
	'getChatHistoryBrief',
	'getChatHistoryDetail',
	// scripts
	'getAllEnabledScriptButtons',
	'getScriptTrees',
	'replaceScriptTrees',
	'updateScriptTreesWith',
	// slash
	'triggerSlash',
	// tavern regex
	'formatAsTavernRegexedString',
	'isCharacterTavernRegexesEnabled',
	'getTavernRegexes',
	'replaceTavernRegexes',
	'updateTavernRegexesWith',
	// util
	'substitudeMacros',
	'getLastMessageId',
	'errorCatched',
	'getMessageId',
	// variables
	'getVariables',
	'getAllVariables',
	'replaceVariables',
	'updateVariablesWith',
	'insertOrAssignVariables',
	'insertVariables',
	'deleteVariable',
	'registerVariableSchema',
	// version
	'getTavernHelperVersion',
	'getTavernVersion',
	// worldbooks
	'getWorldbookNames',
	'getGlobalWorldbookNames',
	'rebindGlobalWorldbooks',
	'getCharWorldbookNames',
	'rebindCharWorldbooks',
	'getChatWorldbookName',
	'rebindChatWorldbook',
	'getOrCreateChatWorldbook',
	'getWorldbook',
	'createWorldbook',
	'createOrReplaceWorldbook',
	'deleteWorldbook',
	'replaceWorldbook',
	'updateWorldbookWith',
	'createWorldbookEntries',
	'deleteWorldbookEntries'
];
