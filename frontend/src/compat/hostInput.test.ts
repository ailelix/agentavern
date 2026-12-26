import { before, describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { registerHooks } from 'node:module';
import type { SlashExecContext, SlashWorldbookOps } from './slash.ts';
import type { ChatLorebook, LorebookItem } from '../lib/types.ts';
import { chatWorldbookId, nextChatLorebookIds, resolveCharWorldbookNames } from './worldbook.ts';

registerHooks({
	resolve(specifier, context, nextResolve) {
		if (specifier.endsWith('/router.svelte.ts')) {
			return {
				url: 'data:text/javascript,export function navigate() {}; export const currentRoute = { name: "home", params: {} };',
				shortCircuit: true
			};
		}
		return nextResolve(specifier, context);
	}
});

let executeSlashCommand: typeof import('./slash.ts').executeSlashCommand;
before(async () => {
	({ executeSlashCommand } = await import('./slash.ts'));
});

function makeCtx(worldbook?: SlashWorldbookOps) {
	const log: string[] = [];
	const ctx = {
		getVar: () => undefined,
		setVar: () => {},
		getMessageVar: () => undefined,
		echo: (text: string) => log.push(`echo:${text}`),
		send: async (text: string) => void log.push(`send:${text}`),
		sendAs: async (name: string, text: string) => void log.push(`sendas:${name}:${text}`),
		trigger: async () => void log.push('trigger'),
		setInput: (text: string) => void log.push(`input:${text}`),
		newChat: async () => {},
		gen: async (p: string) => p,
		genraw: async (p: string) => p,
		substitudeMacros: (text: string) => text.replace(/\{\{newline\}\}/g, '\n'),
		reportUnknown: (cmd: string) => log.push(`unknown:${cmd}`),
		worldbook
	} as unknown as SlashExecContext;
	return { ctx, log };
}

describe('text slash commands', () => {
	const cases: Array<[string, string[]]> = [
		['/setinput Hello world', ['input:Hello world']],
		['/setinput', ['input:']],
		['/setinput "quoted text"', ['input:quoted text']],
		['/setinput line one{{newline}}line two', ['input:line one\nline two']],
		['/setinput a  b\n\nc', ['input:a  b\n\nc']],
		['/setinput x=1 and "y"', ['input:x=1 and "y"']],
		['/setinput a \\| b', ['input:a | b']],
		["/send I'm going | /trigger", ["send:I'm going", 'trigger']],
		['/send say "hi" now | /trigger', ['send:say "hi" now', 'trigger']],
		["/send 'tis late | /trigger", ["send:'tis late", 'trigger']],
		['/send "a | b" | /trigger', ['send:a | b', 'trigger']],
		['/sendas name="Old Tom" It\'s  me', ["sendas:Old Tom:It's  me"]],
		['/echo first | /setinput {{pipe}}!', ['echo:first', 'input:first!']],
		['/echo first | /setinput', ['echo:first', 'input:first']]
	];
	for (const [cmd, want] of cases) {
		it(JSON.stringify(cmd), async () => {
			const { ctx, log } = makeCtx();
			await executeSlashCommand(cmd, ctx);
			assert.deepEqual(log, want);
		});
	}
});

describe('world-book slash commands', () => {
	it('reads, finds, creates and edits entries', async () => {
		const entries: Record<string, unknown>[] = [
			{ uid: 7, comment: 'Harbor', key: ['harbor', 'dock'], content: 'Foggy.', disable: false }
		];
		const ops: SlashWorldbookOps = {
			charBooks: () => ({ primary: 'Town', additional: ['Extra'] }),
			chatBook: async (create) => (create ? 'Chat Book' : ''),
			entries: async (file) => {
				assert.equal(file, 'My Town');
				return entries;
			},
			createEntry: async (_file, fields) => {
				entries.push({ uid: 8, ...fields });
				return 8;
			},
			patchEntry: async (_file, uid, fields) => {
				Object.assign(
					entries.find((e) => e.uid === uid)!,
					fields
				);
			}
		};
		const { ctx } = makeCtx(ops);
		const run = (cmd: string) => executeSlashCommand(cmd, ctx);
		assert.equal(await run('/getcharbook'), 'Town');
		assert.equal(await run('/getcharbook type=all'), '["Town","Extra"]');
		assert.equal(await run('/getchatbook create=false'), '');
		assert.equal(await run('/getchatbook'), 'Chat Book');
		assert.equal(await run('/findentry file="My Town" field=key dock'), '7');
		assert.equal(await run('/findentry file="My Town" field=comment nowhere'), '');
		assert.equal(await run('/getentryfield file="My Town" 7'), 'Foggy.');
		assert.equal(await run('/getentryfield file="My Town" field=key 7'), '["harbor","dock"]');
		assert.equal(await run('/createentry file="My Town" key=mill The mill\'s old.'), '8');
		assert.deepEqual(entries[1], {
			uid: 8,
			key: ['mill'],
			comment: 'mill',
			content: "The mill's old."
		});
		await run('/setentryfield file="My Town" uid=7 It\'s sunny.');
		await run('/setentryfield file="My Town" uid=7 field=key pier, quay');
		await run('/setentryfield file="My Town" uid=7 field=disable true');
		await run('/setentryfield file="My Town" uid=7 field=order 50');
		assert.deepEqual(entries[0], {
			uid: 7,
			comment: 'Harbor',
			key: ['pier', 'quay'],
			content: "It's sunny.",
			disable: true,
			order: 50
		});

		await run('/setentryfield file="My Town" uid=7 field=content 说明 uid=2');
		assert.equal(entries[0].content, '说明 uid=2');
	});
});

describe('chat world book', () => {
	const bound = (...ids: number[]) => ids.map((id) => ({ id, name: `B${id}` }) as ChatLorebook);
	const copyOf = (id: number, sourceId: number) =>
		({ id, name: `B${sourceId} 副本`, source_lorebook_id: sourceId }) as ChatLorebook;

	it("never treats the character's own book as the chat book", () => {
		assert.equal(chatWorldbookId(bound(1), 1), null);
		assert.equal(chatWorldbookId(bound(1, 2), 1), 2);
		assert.equal(chatWorldbookId(bound(2, 1), 1), 2);
		assert.equal(chatWorldbookId([copyOf(5, 1)], 1), null); // explicit chat-local copy of the character book
		assert.equal(chatWorldbookId([copyOf(5, 1), ...bound(6)], 1), 6);
		assert.equal(chatWorldbookId(bound(3), null), 3);
	});
	it('treats an unbound-character chat book X as the chat book, replaces it on rebind, and not as primary', () => {
		const x = { id: 6, name: 'X', position: 0, created_at: '', updated_at: '' } as ChatLorebook;
		const allBooks = [
			{ id: 1, name: 'CharBook' },
			{ id: 6, name: 'X' },
			{ id: 7, name: 'Y' }
		] as LorebookItem[];

		assert.equal(chatWorldbookId([x], 1), 6);
		assert.deepEqual(nextChatLorebookIds([x], 1, 7), [7]);
		assert.deepEqual(nextChatLorebookIds([], 1, 6), [6]);
		assert.deepEqual(resolveCharWorldbookNames([x], allBooks, 1), {
			primary: null,
			additional: ['X']
		});
		assert.deepEqual(resolveCharWorldbookNames([copyOf(5, 1), x], allBooks, 1), {
			primary: 'B1 副本',
			additional: ['X']
		});
	});
	it('rebinding only swaps the chat book', () => {
		assert.deepEqual(nextChatLorebookIds(bound(1), 1, 9), [1, 9]);
		assert.deepEqual(nextChatLorebookIds(bound(1, 2, 3), 1, 9), [1, 9, 3]);
		assert.deepEqual(nextChatLorebookIds(bound(1, 2, 3), 1, null), [1, 3]);
		assert.deepEqual(nextChatLorebookIds(bound(1, 2), 1, 2), [1, 2]);
		assert.deepEqual(nextChatLorebookIds(bound(1, 2), 1, 1), [1]);
		assert.deepEqual(nextChatLorebookIds([], null, 9), [9]);
	});
});
