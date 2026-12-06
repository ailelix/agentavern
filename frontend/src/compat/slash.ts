export interface SlashExecContext {
	getVar: (scope: 'chat' | 'global', name: string) => unknown;
	setVar: (scope: 'chat' | 'global', name: string, value: unknown) => void;
	getMessageVar: (path: string) => unknown;
	setMessageVar: (path: string, value: unknown) => void;
	echo: (text: string) => void;
	send: (text: string) => Promise<void>;
	trigger: () => Promise<void>;
	gen: (prompt: string) => Promise<string>;
	genraw: (prompt: string) => Promise<string>;
	substitudeMacros: (text: string) => string;
	reportUnknown: (cmd: string) => void;
}

export async function executeSlashCommand(
	_cmd: string,
	_ctx: SlashExecContext
): Promise<string> {
	return '';
}
