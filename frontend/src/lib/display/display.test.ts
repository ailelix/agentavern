import test from 'node:test';
import assert from 'node:assert/strict';
import type { RegexScript } from '../types.ts';
import {
	applyDisplayRegexes,
	applyFooterWidgetRegexes,
	applySingleRegex,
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
	assert.equal(
		stripThinkingTags('<|begin_of_thinking|>plan<|end_of_thinking|>\nHello'),
		'Hello'
	);
	assert.equal(
		stripThinkingTags('<think>a</think>\n<thinking>b</thinking>\n<thought>c</thought>\n<seed:think>d</seed:think>\nVisible'),
		'Visible'
	);
	// Dangling closing tag (prefill)
	assert.equal(
		stripThinkingTags('思考过程<｜end▁of▁thinking｜>\n\n正文'),
		'正文'
	);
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
	assert.equal(applyDisplayRegexes([dual], 'hello noise world', 'assistant', 0, macros), 'hello  world');
});
