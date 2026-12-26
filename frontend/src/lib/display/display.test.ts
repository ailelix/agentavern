import test from 'node:test';
import assert from 'node:assert/strict';
import type { CompatRenderRequest, CompatRenderResponse, RegexScript } from '../types.ts';
import { compatReport } from '../compatReport.ts';
import {
	createEjsTemplateGlobal,
	getSyntaxErrorInfo,
	jsonPatch,
	parseJSON,
	type EjsJsonPatchOp
} from '../../compat/ejsTemplate.ts';
import {
	hasInlineStyleTag,
	prepareDisplayForFrames,
	prepareDisplayText,
	renderHtmlMarkdown,
	runDisplayPipeline
} from './pipeline.ts';
import { substituteEraMacros } from './eraMacros.ts';
import {
	applyDisplayRegexes,
	applyFooterWidgetRegexes,
	applySingleRegex,
	applyTavernRegexFormat,
	stripEJSTags,
	stripThinkingTags
} from './regex.ts';
import { extractIframeBlocks } from './split.ts';

function makeRule(overrides: Partial<RegexScript>): RegexScript {
	return {
		id: 1,
		scope: 'character',
		owner_id: 1,
		name: 'rule',
		find_regex: '',
		replace_string: '',
		trim_strings: [],
		placement: [2],
		display_only: true,
		prompt_only: false,
		min_depth: null,
		max_depth: null,
		disabled: false,
		run_on_edit: false,
		substitute_regex: 0,
		order: 0,
		...overrides
	};
}

const macros = { charName: 'Aria', userName: 'Traveler' };

test('regex engine: global vs non-global, {{match}}, trimStrings, and /.../s flag', () => {
	const nonGlobal = makeRule({
		find_regex: '/foo/',
		replace_string: '[{{match}}]'
	});
	assert.equal(applySingleRegex(nonGlobal, 'foo and foo', macros), '[foo] and foo');

	const globalWithTrim = makeRule({
		find_regex: '/\\[([^\\]]+)\\]/g',
		replace_string: '<$1|{{match}}>',
		trim_strings: ['[', ']']
	});
	assert.equal(
		applySingleRegex(globalWithTrim, 'a [hello] and [world]', macros),
		'a <hello|hello> and <world|world>'
	);

	const dotAll = makeRule({
		find_regex: '/<note>(.*?)<\\/note>/s',
		replace_string: '($1)'
	});
	assert.equal(applySingleRegex(dotAll, '<note>line1\nline2</note>', macros), '(line1\nline2)');
});

test('regex replacement keeps $$ and $& literal like SillyTavern', () => {
	const cases: Array<[string, string]> = [
		['function $(s){} function $$(s){}', 'function $(s){} function $$(s){}'],
		["s.replace(/[.*+]/g, '\\\\$&')", "s.replace(/[.*+]/g, '\\\\$&')"],
		['$$1', '$x'],
		['[$0|$1|$<name>|{{match}}]', '[<x>|x|x|<x>]'],
		['cost: $', 'cost: $']
	];
	for (const [tpl, want] of cases) {
		const rule = makeRule({ find_regex: '/<(?<name>x)>/g', replace_string: tpl });
		assert.equal(applySingleRegex(rule, '<x>', macros), want);
	}
});

test('regex engine: depth filtering and placement', () => {
	const rules = [
		makeRule({ id: 1, find_regex: '/secret/g', replace_string: '***', min_depth: 0, max_depth: 1 }),
		makeRule({ id: 2, placement: [1], find_regex: '/hi/g', replace_string: 'hello' })
	];
	assert.equal(applyDisplayRegexes(rules, 'secret hi', 'assistant', 0, macros), '*** hi');
	assert.equal(applyDisplayRegexes(rules, 'secret hi', 'assistant', 2, macros), 'secret hi');
	assert.equal(applyDisplayRegexes(rules, 'secret hi', 'user', 0, macros), 'secret hello');
});

test('regex + split pipeline with clean rules modeling card patterns 01, 03, and 07', () => {
	// Clean synthetic rules mirroring card 01 (inline tag -> span), 03 (dialogue -> styled span),
	// and 07 (entire message wrapped in ```html document).
	const rules: RegexScript[] = [
		makeRule({
			id: 1,
			name: '01-tag',
			find_regex: '/<item name="([^"]+)">([\\s\\S]*?)<\\/item>/g',
			replace_string: '<span class="item-badge">$1: $2</span>'
		}),
		makeRule({
			id: 3,
			name: '03-quote',
			find_regex: '/<quote speaker="([^"]*)">([\\s\\S]*?)<\\/quote>/g',
			replace_string: '<span class="quote-line">"$1": $2</span>'
		}),
		makeRule({
			id: 7,
			name: '07-wrap',
			find_regex: '([\\s\\S]+)',
			replace_string:
				'```html\n<!DOCTYPE html><html><head><style>.wrap{color:#fff}</style></head><body><div class="wrap">$1</div><script>console.log(1)</script></body></html>\n```'
		})
	];

	const raw = '<item name="Compass">North</item>\n<quote speaker="Aria">Let us go.</quote>';

	// First verify 01 and 03 alone replace tags with <span>
	const inlineOnly = applyDisplayRegexes(rules.slice(0, 2), raw, 'assistant', 0, macros);
	assert.match(inlineOnly, /<span class="item-badge">Compass: North<\/span>/);
	assert.match(inlineOnly, /<span class="quote-line">"Aria": Let us go\.<\/span>/);

	// Now with 07 included, whole message becomes a fenced html block and split extracts it as an iframe
	const withWrapper = applyDisplayRegexes(rules, raw, 'assistant', 0, macros);
	const split = extractIframeBlocks(withWrapper);
	assert.equal(split.frames.length, 1);
	assert.equal(split.frames[0].kind, 'html');
	assert.match(split.frames[0].code, /<!DOCTYPE html>/);
	assert.match(split.frames[0].code, /<span class="item-badge">Compass: North<\/span>/);
	assert.match(split.text, /<div data-at-frame="0"><\/div>/);
});

test('stripEJSTags removes <% %> outside code blocks while preserving fenced and inline code', () => {
	const input = [
		"Hello <% setvar('x', 1) %>world <%= user %>!",
		'Inline `<%= keep_inline %>` stays.',
		'```ejs',
		'<%= keep_fenced %>',
		'```',
		'After <%\nmultiline()\n%>end.'
	].join('\n');

	const stripped = stripEJSTags(input);
	assert.equal(
		stripped,
		[
			'Hello world !',
			'Inline `<%= keep_inline %>` stays.',
			'```ejs',
			'<%= keep_fenced %>',
			'```',
			'After end.'
		].join('\n')
	);

	const rule = makeRule({ find_regex: '/world/g', replace_string: 'EARTH' });
	assert.equal(
		applyDisplayRegexes([rule], stripped, 'assistant', 0, macros).split('\n')[0],
		'Hello EARTH !'
	);
});

test('extractIframeBlocks: an inner fenced HTML document becomes a nested frame', () => {
	const panel =
		'<!DOCTYPE html><html><body><button id="b">选项</button><script>1</script></body></html>';
	const msg = [
		'```html',
		'<html><body><div id="src">',
		'```html',
		panel,
		'```</div>',
		'</body></html>',
		'```'
	].join('\n');
	const { frames } = extractIframeBlocks(msg);
	assert.equal(frames.length, 1);
	const m = /<iframe data-at-nested="([^"]+)"/.exec(frames[0].code);
	assert.ok(m, frames[0].code);
	const decoded = new TextDecoder().decode(Uint8Array.from(atob(m[1]), (c) => c.charCodeAt(0)));
	assert.equal(decoded, panel);
	assert.ok(frames[0].code.includes('</iframe></div>'));
	assert.ok(!frames[0].code.includes('```'));
});

test('footer widget: both-side rules render it, display- and prompt-only rules do not', () => {
	const widget = '<StatusPlaceHolderImpl/>';
	const both = makeRule({
		find_regex: '/<StatusPlaceHolderImpl\\/>/g',
		replace_string: '<div class="bar">HP 10</div>',
		display_only: false,
		prompt_only: false
	});
	assert.equal(applyFooterWidgetRegexes([both], widget, 0, macros), '<div class="bar">HP 10</div>');

	const displayOnly = makeRule({ ...both, display_only: true });
	const promptOnly = makeRule({ ...both, prompt_only: true });
	assert.equal(applyFooterWidgetRegexes([displayOnly, promptOnly], widget, 0, macros), widget);
});

test('stripThinkingTags hides inline thinking tags while preserving code, comments, and custom tags', () => {
	assert.equal(
		stripThinkingTags('<｜begin▁of▁thinking｜>先想一下\n好了<｜end▁of▁thinking｜>\n\n正文开始。'),
		'正文开始。'
	);
	assert.equal(stripThinkingTags('<|begin_of_thinking|>plan<|end_of_thinking|>\nHello'), 'Hello');
	assert.equal(
		stripThinkingTags(
			'<think>a</think>\n<thinking>b</thinking>\n<thought>c</thought>\n<seed:think>d</seed:think>\nVisible'
		),
		'Visible'
	);
	// Dangling closing tag (prefill)
	assert.equal(stripThinkingTags('思考过程<｜end▁of▁thinking｜>\n\n正文'), '正文');
	// Unclosed opening tag
	assert.equal(stripThinkingTags('<｜begin▁of▁thinking｜>截断的思考'), '');
	assert.equal(stripThinkingTags('正文\n<think>尾部思考'), '正文\n');
	// Preserve custom tags, HTML comments, inline and fenced code
	const preserved =
		'<think_nya>小猫思考</think_nya>\n<!-- </think> -->\n`<｜begin▁of▁thinking｜>inline`\n```\n<think>fence</think>\n```\n正文';
	assert.equal(stripThinkingTags(preserved), preserved);
});

test('applyDisplayRegexes executes dual display_only + prompt_only rules', () => {
	const dual = makeRule({
		find_regex: '/noise/g',
		replace_string: '',
		display_only: true,
		prompt_only: true
	});
	assert.equal(
		applyDisplayRegexes([dual], 'hello noise world', 'assistant', 0, macros),
		'hello  world'
	);
});

test('pipeline: runDisplayPipeline stays sync, splices ptRender.before/after, and still strips assistant <% %>', () => {
	assert.notEqual(runDisplayPipeline.constructor.name, 'AsyncFunction');

	const cases: Array<{
		name: string;
		role: 'user' | 'assistant' | 'system';
		raw: string;
		ptRender?: { before?: string; after?: string; messageFormatting?: boolean; isIframe?: boolean };
		regexes?: RegexScript[];
		expected: string;
	}> = [
		{
			name: 'assistant strips EJS body while preserving ptRender.before and after',
			role: 'assistant',
			raw: "Hello <% setvar('hack', 1) %><%= user %>!",
			ptRender: {
				before: '<div class="pt-before">HDR</div>',
				after: '<div class="pt-after">FTR</div>'
			},
			expected: '<div class="pt-before">HDR</div>\nHello !\n<div class="pt-after">FTR</div>'
		},
		{
			name: 'display regex runs after ptRender splicing',
			role: 'assistant',
			raw: 'Body <% evil() %>token',
			ptRender: { before: 'token-pre', after: 'token-post' },
			regexes: [makeRule({ find_regex: '/token/g', replace_string: 'REPLACED' })],
			expected: 'REPLACED-pre\nBody REPLACED\nREPLACED-post'
		},
		{
			name: 'empty body with ptRender fragments only',
			role: 'assistant',
			raw: '<% only_ejs() %>',
			ptRender: { before: 'B', after: 'A' },
			expected: 'B\nA'
		},
		{
			name: 'user role skips stripEJSTags but splices ptRender',
			role: 'user',
			raw: 'literal <% tag %>',
			ptRender: { before: 'PRE' },
			expected: 'PRE\nliteral <% tag %>'
		}
	];

	for (const c of cases) {
		const out = prepareDisplayText(c.raw, {
			role: c.role,
			depth: 0,
			macros,
			regexes: c.regexes ?? [],
			ptRender: c.ptRender
		});
		assert.equal(out, c.expected, c.name);
	}
});

test('applyTavernRegexFormat filters by placement, depth, is_markdown, is_prompt, is_edit, and order', () => {
	const rules: RegexScript[] = [
		makeRule({
			id: 1,
			name: 'user_display',
			placement: [1],
			find_regex: '/foo/g',
			replace_string: 'USER_MD',
			display_only: true,
			prompt_only: false,
			order: 10
		}),
		makeRule({
			id: 2,
			name: 'ai_display_depth_0_1',
			placement: [2],
			find_regex: '/foo/g',
			replace_string: 'AI_MD',
			display_only: true,
			prompt_only: false,
			min_depth: 0,
			max_depth: 1,
			order: 10
		}),
		makeRule({
			id: 3,
			name: 'ai_prompt_only',
			placement: [2],
			find_regex: '/foo/g',
			replace_string: 'AI_PROMPT',
			display_only: false,
			prompt_only: true,
			order: 10
		}),
		makeRule({
			id: 4,
			name: 'slash_both_edit',
			placement: [3],
			find_regex: '/\\[(.*?)\\]/g',
			replace_string: 'CMD:$1',
			trim_strings: ['[', ']'],
			display_only: false,
			prompt_only: false,
			run_on_edit: true,
			order: 1
		}),
		makeRule({
			id: 5,
			name: 'world_info_prompt',
			placement: [5],
			find_regex: '/lore/g',
			replace_string: 'WI_{{char}}',
			display_only: false,
			prompt_only: true,
			order: 1
		}),
		makeRule({
			id: 6,
			name: 'reasoning_md',
			placement: [6],
			find_regex: '/think/g',
			replace_string: 'REASON',
			display_only: true,
			prompt_only: false,
			order: 1
		}),
		makeRule({
			id: 7,
			name: 'ai_edit_only',
			placement: [2],
			find_regex: '/bar/g',
			replace_string: 'EDITED',
			display_only: false,
			prompt_only: false,
			run_on_edit: true,
			order: 20
		})
	];

	const cases: Array<{
		name: string;
		text: string;
		opts: Parameters<typeof applyTavernRegexFormat>[2];
		expected: string;
	}> = [
		{
			name: 'user_input markdown',
			text: 'foo',
			opts: { placement: 'user_input', is_markdown: true },
			expected: 'USER_MD'
		},
		{
			name: 'ai_output markdown within depth',
			text: 'foo bar',
			opts: { placement: 'ai_output', is_markdown: true, depth: 1 },
			expected: 'AI_MD EDITED'
		},
		{
			name: 'ai_output markdown outside depth skips depth-limited rule',
			text: 'foo',
			opts: { placement: 'ai_output', is_markdown: true, depth: 3 },
			expected: 'foo'
		},
		{
			name: 'ai_output prompt-only',
			text: 'foo',
			opts: { placement: 'ai_output', is_prompt: true },
			expected: 'AI_PROMPT'
		},
		{
			name: 'slash_command with trim_strings and is_edit',
			text: '[ping]',
			opts: { placement: 'slash_command', is_edit: true },
			expected: 'CMD:ping'
		},
		{
			name: 'world_info prompt with macro replacement',
			text: 'lore',
			opts: { placement: 'world_info', is_prompt: true },
			expected: 'WI_Aria'
		},
		{
			name: 'reasoning markdown via numeric placement',
			text: 'think',
			opts: { placement: 6, is_markdown: true },
			expected: 'REASON'
		},
		{
			name: 'is_edit skips rules where run_on_edit is false',
			text: 'foo bar',
			opts: { placement: 'ai_output', is_markdown: true, is_edit: true, depth: 0 },
			expected: 'foo EDITED'
		},
		{
			name: 'neither markdown nor prompt skips display_only and prompt_only',
			text: 'foo bar',
			opts: { placement: 'ai_output', is_markdown: false, is_prompt: false, depth: 0 },
			expected: 'foo EDITED'
		}
	];

	for (const c of cases) {
		assert.equal(applyTavernRegexFormat(c.text, rules, c.opts, macros), c.expected, c.name);
	}
});

test('EjsTemplate: evalTemplate passes options, returns result, and throws backend error verbatim', async () => {
	const calls: Array<{ chatId: number; req: CompatRenderRequest }> = [];
	let flushed = 0;

	const tpl = createEjsTemplateGlobal({
		getChatId: () => 42,
		getCardName: () => 'TestCard',
		getCharName: () => 'Aria',
		getUserName: () => 'Traveler',
		getVariables: (scope, messageId) => {
			if (scope === 'global') return { g: 1, shared: 'global' };
			if (scope === 'character') return { c: 2, shared: 'char' };
			if (scope === 'chat') return { ch: 3, shared: 'chat' };
			return { m: messageId ?? 0 };
		},
		getInitialVariables: () => ({ init: true, nested: { a: 1 } }),
		flushWrites: async () => {
			flushed += 1;
		},
		renderChatEjs: async (chatId, req): Promise<CompatRenderResponse> => {
			calls.push({ chatId, req });
			if (req.eval_code === 'FAIL') {
				return { results: [], error: 'ReferenceError: boom is not defined' };
			}
			if (req.refresh_world_info) {
				return { results: [] };
			}
			return { results: [], eval_result: `ok:${req.eval_code}` };
		}
	});

	// Default omits dry_run (so backend defaults to !save = true) and sets save=false
	const out1 = await tpl.evalTemplate('<%= 1 + 1 %>', { extra: 9 });
	assert.equal(out1, 'ok:<%= 1 + 1 %>');
	assert.equal(calls[0].chatId, 42);
	assert.deepEqual(calls[0].req, {
		eval_code: '<%= 1 + 1 %>',
		extra_context: { extra: 9 },
		save: false
	});
	assert.equal('dry_run' in calls[0].req, false);

	// Explicit save=true with dryRun omitted must NOT force dry_run=true
	const outSave = await tpl.evalTemplate('<% setvar("y", 2) %>', undefined, { save: true });
	assert.equal(outSave, 'ok:<% setvar("y", 2) %>');
	assert.deepEqual(calls[1].req, {
		eval_code: '<% setvar("y", 2) %>',
		save: true
	});
	assert.equal('dry_run' in calls[1].req, false);

	// Explicit save=true, dryRun=false via compileTemplate
	const fn = tpl.compileTemplate('<% setvar("x", 1) %>', { dryRun: false, save: true });
	const out2 = await fn();
	assert.equal(out2, 'ok:<% setvar("x", 1) %>');
	assert.deepEqual(calls[2].req, {
		eval_code: '<% setvar("x", 1) %>',
		dry_run: false,
		save: true
	});

	// Explicit save=true, dryRun=true still forwards dry_run=true
	await tpl.evalTemplate('<% setvar("z", 3) %>', undefined, { save: true, dryRun: true });
	assert.deepEqual(calls[3].req, {
		eval_code: '<% setvar("z", 3) %>',
		dry_run: true,
		save: true
	});

	// Error must be thrown verbatim
	await assert.rejects(() => tpl.evalTemplate('FAIL'), {
		message: 'ReferenceError: boom is not defined'
	});

	// refreshWorldInfo / saveVariables
	await tpl.refreshWorldInfo();
	assert.deepEqual(calls[5].req, { refresh_world_info: true });
	await tpl.saveVariables();
	assert.equal(flushed, 1);

	// allVariables merges in order global < character < chat < message
	assert.deepEqual(tpl.allVariables(7), {
		g: 1,
		c: 2,
		ch: 3,
		m: 7,
		shared: 'chat'
	});

	// prepareContext preserves passed keys and returns JSON-serializable snapshot
	const ctx = await tpl.prepareContext({ custom: 'v', shared: 'override' }, 5);
	assert.equal(ctx.shared, 'override');
	assert.equal(ctx.custom, 'v');
	assert.equal(ctx.char, 'Aria');
	assert.equal(ctx.user, 'Traveler');
	assert.equal(ctx.m, 5);

	// defines reports compat gap and returns {}
	compatReport.reset();
	assert.deepEqual(tpl.defines, {});
	assert.ok(
		compatReport.snapshot().unimplemented.some((u) => u.api.includes('EjsTemplate.defines'))
	);

	// initialVariables returns isolated snapshot
	const initSnap = tpl.initialVariables;
	assert.deepEqual(initSnap, { init: true, nested: { a: 1 } });
	(initSnap.nested as { a: number }).a = 99;
	assert.equal((tpl.initialVariables.nested as { a: number }).a, 1);
});

test('EjsTemplate: getFeatures returns shallow copy and resetFeatures restores defaults', () => {
	const tpl = createEjsTemplateGlobal({
		getChatId: () => 1,
		flushWrites: async () => {},
		renderChatEjs: async () => ({ results: [] })
	});

	const defaults = tpl.getFeatures();
	assert.equal(defaults.enabled, true);

	// Mutating returned object must not affect internal state
	defaults.enabled = false;
	defaults.injected = 'nope';
	assert.equal(tpl.getFeatures().enabled, true);
	assert.equal('injected' in tpl.getFeatures(), false);

	// setFeatures updates internal state and returns shallow copy
	const updated = tpl.setFeatures({ render_enabled: false, custom_flag: 123 });
	assert.equal(updated.render_enabled, false);
	assert.equal(updated.custom_flag, 123);
	updated.custom_flag = 999;
	assert.equal(tpl.getFeatures().custom_flag, 123);

	// resetFeatures restores defaults and removes custom keys
	const reset = tpl.resetFeatures();
	assert.equal(reset.render_enabled, true);
	assert.equal('custom_flag' in reset, false);
});

test('EjsTemplate: getSyntaxErrorInfo detects mismatched tags without false positives in strings', () => {
	assert.equal(getSyntaxErrorInfo('Hello <%= user %> and <% const s = "%>"; %>!'), null);
	assert.equal(getSyntaxErrorInfo('<%# comment with <% inside %>ok'), null);
	assert.match(getSyntaxErrorInfo('line1\n<% if (true) {\nline3') ?? '', /Unclosed EJS tag/);
	assert.match(getSyntaxErrorInfo('oops %> here') ?? '', /Unexpected closing EJS tag/);
	assert.match(getSyntaxErrorInfo('<% a <% b %>') ?? '', /Nested or unclosed opening EJS tag/);
});

test('parseJSON parses standard JSON and common JSON5 syntax', () => {
	const cases: Array<{ name: string; raw: string; expected: unknown }> = [
		{ name: 'standard JSON', raw: '{"a":1,"b":[true,null]}', expected: { a: 1, b: [true, null] } },
		{ name: 'trailing commas', raw: '{"a": 1, "b": [1, 2,],}', expected: { a: 1, b: [1, 2] } },
		{
			name: 'single-quoted strings with escapes',
			raw: "{'url': 'https://example.com/a', 'quote': 'it\\'s \"ok\"'}",
			expected: { url: 'https://example.com/a', quote: 'it\'s "ok"' }
		},
		{
			name: 'comments and unquoted keys',
			raw: `{
				// line comment
				foo: 'bar', /* block
				comment */
				list: [1, 2, /* trailing */],
			}`,
			expected: { foo: 'bar', list: [1, 2] }
		},
		{
			name: 'double-quoted string containing comment markers',
			raw: '{"s": "http://a/*b*/c", "x": 2,}',
			expected: { s: 'http://a/*b*/c', x: 2 }
		}
	];

	for (const c of cases) {
		assert.deepEqual(parseJSON(c.raw), c.expected, c.name);
	}
	assert.throws(() => parseJSON('{ unclosed: "abc'), SyntaxError);
});

test('jsonPatch applies RFC 6902 ops immutably', () => {
	const original = {
		hp: 100,
		items: ['sword', 'potion'],
		meta: { 'a/b': 1, 'c~d': 2 }
	};
	const before = structuredClone(original);

	const ops: EjsJsonPatchOp[] = [
		{ op: 'test', path: '/hp', value: 100 },
		{ op: 'replace', path: '/hp', value: 80 },
		{ op: 'add', path: '/items/-', value: 'shield' },
		{ op: 'add', path: '/items/0', value: 'bow' },
		{ op: 'copy', path: '/backup', from: '/meta' },
		{ op: 'move', path: '/meta/moved', from: '/meta/a~1b' },
		{ op: 'replace', path: '/meta/c~0d', value: 9 },
		{ op: 'remove', path: '/items/1' }
	];

	const patched = jsonPatch(original, ops) as Record<string, unknown>;

	// Input must remain completely untouched
	assert.deepEqual(original, before);
	assert.deepEqual(patched, {
		hp: 80,
		items: ['bow', 'potion', 'shield'],
		meta: { 'c~d': 9, moved: 1 },
		backup: { 'a/b': 1, 'c~d': 2 }
	});

	// Mutating copied object in result must not mutate original
	(patched.backup as Record<string, unknown>)['a/b'] = 999;
	assert.equal(original.meta['a/b'], 1);

	// Error cases
	assert.throws(() => jsonPatch(original, [{ op: 'test', path: '/hp', value: 50 }]));
	assert.throws(() => jsonPatch(original, [{ op: 'move', from: '/meta', path: '/meta/sub' }]));
	assert.throws(() => jsonPatch(original, [{ op: 'add', path: '/__proto__/polluted', value: 1 }]));
});

test('pipeline: respects ptRender.messageFormatting and ptRender.isIframe', () => {
	const rule = makeRule({ find_regex: '/token/g', replace_string: 'REPLACED' });

	// messageFormatting: false keeps card-author HTML untouched while formatting body and stripping EJS
	const unformatted = prepareDisplayText('Body <% hack() %>token', {
		role: 'assistant',
		depth: 0,
		macros,
		regexes: [rule],
		ptRender: {
			before: '<div class="hdr">token</div>',
			after: '<div class="ftr">token</div>',
			messageFormatting: false,
			isIframe: false
		}
	});
	assert.equal(
		unformatted,
		'<div class="hdr">token</div>\nBody REPLACED\n<div class="ftr">token</div>'
	);

	// messageFormatting: true runs display regexes on before/after and body
	const formatted = prepareDisplayText('Body token', {
		role: 'assistant',
		depth: 0,
		macros,
		regexes: [rule],
		ptRender: {
			before: '<div class="hdr">token</div>',
			after: '<div class="ftr">token</div>',
			messageFormatting: true,
			isIframe: false
		}
	});
	assert.equal(
		formatted,
		'<div class="hdr">REPLACED</div>\nBody REPLACED\n<div class="ftr">REPLACED</div>'
	);

	// isIframe: true with raw HTML fragment + messageFormatting: false lifts fragment as iframe without running body regex
	const rawFragPrepared = prepareDisplayForFrames('Body token', {
		role: 'assistant',
		depth: 0,
		macros,
		regexes: [rule],
		ptRender: {
			before: '<div class="card">token</div>',
			messageFormatting: false,
			isIframe: true
		}
	});
	const rawFragSplit = extractIframeBlocks(rawFragPrepared);
	assert.equal(rawFragSplit.frames.length, 1);
	assert.equal(rawFragSplit.frames[0].kind, 'html');
	assert.match(rawFragSplit.frames[0].code, /<div class="card">token<\/div>/);
	assert.ok(rawFragSplit.text.includes('Body REPLACED'));

	// isIframe: true with raw <!DOCTYPE html> + messageFormatting: true formats then extracts frame without nesting html
	const docPrepared = prepareDisplayForFrames('Body', {
		role: 'assistant',
		depth: 0,
		macros,
		regexes: [rule],
		ptRender: {
			after: '<!DOCTYPE html><html><body>token</body></html>',
			messageFormatting: true,
			isIframe: true
		}
	});
	const docSplit = extractIframeBlocks(docPrepared);
	assert.equal(docSplit.frames.length, 1);
	assert.equal(docSplit.frames[0].code, '<!DOCTYPE html><html><body>REPLACED</body></html>');

	// Already fenced block is not double-wrapped when isIframe: true
	const fencedPrepared = prepareDisplayForFrames('Body', {
		role: 'assistant',
		depth: 0,
		macros,
		regexes: [],
		ptRender: {
			before: '```html\n<div id="pre">ok</div>\n```',
			messageFormatting: false,
			isIframe: true
		}
	});
	const fencedSplit = extractIframeBlocks(fencedPrepared);
	assert.equal(fencedSplit.frames.length, 1);
	assert.equal(fencedSplit.frames[0].code, '<div id="pre">ok</div>');
});

test('substituteEraMacros replaces plain text and skips script/style/textarea', () => {
	const stat = { player: { hp: 90, name: 'Alex' }, 'a.b': { c: 1 } };
	const html =
		'<div>HP={{ERA:player.hp}} lit={{ERA:a.b.c}} miss={{ERA:x.y}}</div>' +
		'<script>const raw = "{{ERA:player.hp}}";</script>' +
		'<style>.x::after{content:"{{ERA:player.hp}}";}</style>' +
		'<textarea>{{ERA:player.hp}}</textarea>';
	const out = substituteEraMacros(html, stat);
	assert.ok(out.includes('<div>HP=90 lit=1 miss=</div>'), out);
	assert.ok(out.includes('<script>const raw = "{{ERA:player.hp}}";</script>'), out);
	assert.ok(out.includes('<style>.x::after{content:"{{ERA:player.hp}}";}</style>'), out);
	assert.ok(out.includes('<textarea>{{ERA:player.hp}}</textarea>'), out);
	assert.equal(substituteEraMacros('{{ERA:$ALLDATA}}', stat), JSON.stringify(stat));
	assert.equal(substituteEraMacros('{{ERA-issues}}', stat), '');
});

test('prepareDisplayText substitutes ERA macros when isEraCard is true', () => {
	const out = prepareDisplayText('体力: {{ERA:player.hp}}', {
		role: 'assistant',
		depth: 0,
		macros: { charName: 'A', userName: 'U' },
		regexes: [],
		isEraCard: true,
		eraStat: { player: { hp: 85 } }
	});
	assert.equal(out, '体力: 85');
});

test('renderHtmlMarkdown preserves textarea and pre interiors verbatim for card DOM scripts', () => {
	const cotRule = makeRule({
		id: 263,
		name: 'sh-cot-dialog',
		find_regex: '/<sh-cot-dialog>([\\s\\S]*?)<\\/sh-cot-dialog>/gi',
		replace_string:
			'\n<div class="shdlg-cot-render" data-shdlg-cot-render><textarea data-shdlg-cot-source hidden readonly>$1</textarea></div>\n'
	});
	const singleRule = makeRule({
		id: 262,
		name: 'sh-dialog',
		find_regex:
			'/<sh-dialog\\s+speaker="([^"]+)"\\s+avatar="([^"]*)">([\\s\\S]*?)<\\/sh-dialog>/gi',
		replace_string:
			'\n<div class="shdlg-render" data-shdlg-render data-shdlg-speaker="$1" data-shdlg-avatar="$2"><textarea data-shdlg-source hidden readonly>$3</textarea></div>\n'
	});

	const raw = [
		'旁白第一段 *斜体*。',
		'',
		'<sh-cot-dialog>',
		'苏灵漪：……这是刚才顺手买的甜品，*热乎*的。',
		'',
		'> 苏灵漪：你要是现在不吃，`等会儿`凉了。',
		'</sh-cot-dialog>',
		'',
		'<sh-dialog speaker="苏灵漪" avatar="sly">别发呆了\n快点过来</sh-dialog>',
		'',
		'旁白第二段。'
	].join('\n');

	const prepared = prepareDisplayForFrames(raw, {
		role: 'assistant',
		depth: 0,
		macros,
		regexes: [cotRule, singleRule]
	});
	const html = renderHtmlMarkdown(prepared);

	// Narrative paragraphs still get normal markdown rendering
	assert.ok(html.includes('<p>旁白第一段 <em>斜体</em>。</p>'), html);
	assert.ok(html.includes('<p>旁白第二段。</p>'), html);

	// <textarea> inside <div class="shdlg-cot-render"> keeps raw newlines, blank lines, *, `, and > untouched
	const expectedCot =
		'<div class="shdlg-cot-render" data-shdlg-cot-render><textarea data-shdlg-cot-source hidden readonly>\n' +
		'苏灵漪：……这是刚才顺手买的甜品，*热乎*的。\n\n' +
		'> 苏灵漪：你要是现在不吃，`等会儿`凉了。\n' +
		'</textarea></div>';
	assert.ok(html.includes(expectedCot), html);

	const expectedSingle =
		'<div class="shdlg-render" data-shdlg-render data-shdlg-speaker="苏灵漪" data-shdlg-avatar="sly">' +
		'<textarea data-shdlg-source hidden readonly>别发呆了\n快点过来</textarea></div>';
	assert.ok(html.includes(expectedSingle), html);

	// Multiline wrapper around <textarea> or <pre> does not inject stray <br>
	const wrapped = renderHtmlMarkdown(
		'<div class="box">\n<textarea hidden>\na\nb\n</textarea>\n</div>'
	);
	assert.equal(wrapped, '<div class="box"><textarea hidden>\na\nb\n</textarea></div>');

	// Standalone <pre> is preserved verbatim without <p> wrapping
	const standalonePre = renderHtmlMarkdown('<pre>line1\n\n*line2*</pre>');
	assert.equal(standalonePre, '<pre>line1\n\n*line2*</pre>');

	// Real <pre>/<textarea> containing backticks stay verbatim
	const preWithTicks = renderHtmlMarkdown('<pre>run `foo` and `bar`</pre>');
	assert.equal(preWithTicks, '<pre>run `foo` and `bar`</pre>');
	const textareaWithTicks = renderHtmlMarkdown('<textarea>a `b` c</textarea>');
	assert.equal(textareaWithTicks, '<textarea>a `b` c</textarea>');

	// Inline code mentioning <pre> or <textarea> tags must be escaped, not treated as raw blocks
	const inlinePre = renderHtmlMarkdown('write `<pre>` and close with `</pre>` ok');
	assert.equal(inlinePre, '<p>write <code>&lt;pre&gt;</code> and close with <code>&lt;/pre&gt;</code> ok</p>');
	const inlineTextarea = renderHtmlMarkdown('use `<textarea>` and `</textarea>` here');
	assert.equal(
		inlineTextarea,
		'<p>use <code>&lt;textarea&gt;</code> and <code>&lt;/textarea&gt;</code> here</p>'
	);
});

test('hasInlineStyleTag detects style tags only when present', () => {
	assert.equal(hasInlineStyleTag('<style>.x{color:red}</style><div class="x">hi</div>'), true);
	assert.equal(hasInlineStyleTag('<STYLE type="text/css">p{margin:0}</STYLE>'), true);
	assert.equal(
		hasInlineStyleTag(
			'<div class="shdlg-cot-render" data-shdlg-cot-render><textarea data-shdlg-cot-source hidden readonly>hi</textarea></div>'
		),
		false
	);
	assert.equal(hasInlineStyleTag('<div style="color:red">inline attr only</div>'), false);
});
