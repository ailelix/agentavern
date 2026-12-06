import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { executeSlashCommand, parseStage, splitPipeline, type SlashExecContext } from './slash.ts';

function makeHarness() {
	const chatVars: Record<string, unknown> = {};
	const globalVars: Record<string, unknown> = {};
	const msgVars: Record<string, unknown> = {};
	const echoed: string[] = [];
	const sent: string[] = [];
	const unknowns: string[] = [];
	let triggers = 0;

	const ctx: SlashExecContext = {
		getVar: (scope, name) => (scope === 'global' ? globalVars : chatVars)[name],
		setVar: (scope, name, value) => {
			(scope === 'global' ? globalVars : chatVars)[name] = value;
		},
		getMessageVar: (path) => {
			const parts = path.split('.');
			let cur: unknown = msgVars;
			for (const p of parts) {
				if (!cur || typeof cur !== 'object') return undefined;
				cur = (cur as Record<string, unknown>)[p];
			}
			return cur;
		},
		setMessageVar: (path, value) => {
			const parts = path.split('.');
			let cur: Record<string, unknown> = msgVars;
			for (let i = 0; i < parts.length - 1; i++) {
				const p = parts[i];
				if (!cur[p] || typeof cur[p] !== 'object') cur[p] = {};
				cur = cur[p] as Record<string, unknown>;
			}
			cur[parts[parts.length - 1]] = value;
		},
		echo: (text) => echoed.push(text),
		send: async (text) => {
			sent.push(text);
		},
		trigger: async () => {
			triggers++;
		},
		gen: async (prompt) => `gen:${prompt}`,
		genraw: async (prompt) => `raw:${prompt}`,
		substitudeMacros: (text) =>
			text.replace(/\{\{char\}\}/gi, 'Alice').replace(/\{\{user\}\}/gi, 'Bob'),
		reportUnknown: (cmd) => unknowns.push(cmd)
	};

	return {
		ctx,
		chatVars,
		globalVars,
		msgVars,
		echoed,
		sent,
		unknowns,
		getTriggers: () => triggers
	};
}

describe('splitPipeline and parseStage', () => {
	it('splits stages ignoring quoted pipes and escaped pipes', () => {
		const stages = splitPipeline('/setvar msg "a | b" | /echo {{pipe}} | /echo x\\|y');
		assert.deepEqual(stages, ['/setvar msg "a | b"', '/echo {{pipe}}', '/echo x\\|y']);

		const parsed = parseStage('/setvar key=hp scope=global "100"');
		assert.ok(parsed);
		assert.equal(parsed.command, 'setvar');
		assert.equal(parsed.tokens[0].key, 'key');
		assert.equal(parsed.tokens[0].val, 'hp');
		assert.equal(parsed.tokens[1].key, 'scope');
		assert.equal(parsed.tokens[1].val, 'global');
		assert.equal(parsed.tokens[2].value, '100');
		assert.equal(parsed.tokens[2].quoted, true);
	});
});

describe('executeSlashCommand', () => {
	it('runs setvar, getvar, addvar and pipes values through echo', async () => {
		const h = makeHarness();
		const res = await executeSlashCommand(
			'/setvar hp 10 | /addvar hp 5 | /getvar hp | /echo',
			h.ctx
		);
		assert.equal(h.chatVars.hp, 15);
		assert.equal(res, '15');
		assert.deepEqual(h.echoed, ['15']);
	});

	it('supports key=val, scope=global, and macro expansion', async () => {
		const h = makeHarness();
		await executeSlashCommand('/setvar key=greeting scope=global "Hi {{user}}"', h.ctx);
		assert.equal(h.globalVars.greeting, 'Hi Bob');

		await executeSlashCommand('/setvar hero {{char}}', h.ctx);
		const out = await executeSlashCommand('/echo "{{getvar::hero}} says {{pipe}}"', h.ctx);
		assert.equal(out, 'Alice says ');
		assert.deepEqual(h.echoed, ['Alice says ']);
	});

	it('executes send, trigger, gen, genraw, and xb* commands', async () => {
		const h = makeHarness();
		const xbOut = await executeSlashCommand(
			'/xbsetvar player.gold 100 | /xbgetvar player.gold | /xbgen "spend {{pipe}}"',
			h.ctx
		);
		assert.deepEqual(h.msgVars, { player: { gold: 100 } });
		assert.equal(xbOut, 'gen:spend 100');

		const rawOut = await executeSlashCommand('/xbgenraw "{{char}}" | /send {{pipe}} | /trigger', h.ctx);
		assert.equal(rawOut, 'raw:Alice');
		assert.deepEqual(h.sent, ['raw:Alice']);
		assert.equal(h.getTriggers(), 1);
	});

	it('reports unknown commands and preserves pipe', async () => {
		const h = makeHarness();
		const res = await executeSlashCommand('/echo hello | /nosuchcmd foo | /echo', h.ctx);
		assert.deepEqual(h.unknowns, ['nosuchcmd']);
		assert.equal(res, 'hello');
		assert.deepEqual(h.echoed, ['hello', 'hello']);
	});
});
