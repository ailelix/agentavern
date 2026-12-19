import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import type { ChatLorebook, LorebookItem, LoreEntry } from '../lib/types.ts';
import {
	diffLoreEntryPatch,
	fromSTWorldbookEntry,
	fromWorldbookEntry,
	resolveCharWorldbookNames,
	toSTWorldbookEntry,
	toWorldbookEntry
} from './worldbook.ts';

function sampleEntry(overrides: Partial<LoreEntry> = {}): LoreEntry {
	return {
		id: 42,
		lorebook_id: 7,
		source_uid: 8,
		title: '{{user}}设定：测试',
		content: '原始内容',
		keys: ['主角', '用户'],
		secondary_keys: ['次要'],
		constant: false,
		enabled: true,
		zone: 'search',
		position: 2,
		order: 100,
		has_ejs: false,
		mvu_role: '',
		st_config: null,
		...overrides
	};
}

describe('worldbook modern nested WorldbookEntry mapping', () => {
	it('maps position 0..7, role 0..2, selective_logic 0..3, recursion, effect, and extra losslessly', () => {
		const positions: Array<[number, string]> = [
			[0, 'before_character_definition'],
			[1, 'after_character_definition'],
			[2, 'before_author_note'],
			[3, 'after_author_note'],
			[4, 'at_depth'],
			[5, 'before_example_messages'],
			[6, 'after_example_messages'],
			[7, 'outlet']
		];
		for (const [posNum, posName] of positions) {
			const orig = sampleEntry({ position: posNum });
			const wb = toWorldbookEntry(orig);
			assert.equal(wb.position.type, posName);
			const back = fromWorldbookEntry(wb, orig);
			assert.equal(back.position, posNum);
			assert.equal(diffLoreEntryPatch(orig, back), null);
		}

		const roles: Array<[number, string]> = [
			[0, 'system'],
			[1, 'user'],
			[2, 'assistant']
		];
		for (const [roleNum, roleName] of roles) {
			const orig = sampleEntry({ st_config: { role: roleNum } });
			const wb = toWorldbookEntry(orig);
			assert.equal(wb.position.role, roleName);
			const back = fromWorldbookEntry(wb, orig);
			assert.equal(back.st_config?.role, roleNum);
			assert.equal(diffLoreEntryPatch(orig, back), null);
		}

		const logics: Array<[number, string]> = [
			[0, 'and_any'],
			[1, 'not_all'],
			[2, 'not_any'],
			[3, 'and_all']
		];
		for (const [logicNum, logicName] of logics) {
			const orig = sampleEntry({ st_config: { selective_logic: logicNum } });
			const wb = toWorldbookEntry(orig);
			assert.equal(wb.strategy.keys_secondary.logic, logicName);
			const back = fromWorldbookEntry(wb, orig);
			assert.equal(back.st_config?.selective_logic, logicNum);
			assert.equal(diffLoreEntryPatch(orig, back), null);
		}

		const richOrig = sampleEntry({
			position: 7,
			order: 55,
			st_config: {
				depth: 2,
				role: 2,
				selective: true,
				selective_logic: 3,
				probability: 75,
				use_probability: true,
				group: 'hero-group',
				group_override: true,
				group_weight: 20,
				scan_depth: 6,
				case_sensitive: true,
				match_whole_words: false,
				use_regex: true,
				exclude_recursion: true,
				prevent_recursion: true,
				delay_until_recursion: 2,
				sticky: 3,
				cooldown: 4,
				delay: 1,
				triggers: ['normal', 'swipe'],
				outlet_name: 'main_outlet',
				ignore_budget: true,
				vectorized: true,
				extra: { custom_flag: 'abc', nested: { n: 1 } }
			}
		});

		const wb = toWorldbookEntry(richOrig);
		assert.equal(wb.uid, 42);
		assert.equal(wb.name, '{{user}}设定：测试');
		assert.equal(wb.enabled, true);
		assert.equal(wb.strategy.type, 'vectorized');
		assert.deepEqual(wb.strategy.keys, ['主角', '用户']);
		assert.deepEqual(wb.strategy.keys_secondary, { logic: 'and_all', keys: ['次要'] });
		assert.equal(wb.strategy.scan_depth, 6);
		assert.deepEqual(wb.position, {
			type: 'outlet',
			role: 'assistant',
			depth: 2,
			order: 55,
			outlet: 'main_outlet'
		});
		assert.equal(wb.probability, 75);
		assert.deepEqual(wb.recursion, {
			prevent_incoming: true,
			prevent_outgoing: true,
			delay_until: 2
		});
		assert.deepEqual(wb.effect, { sticky: 3, cooldown: 4, delay: 1 });
		assert.deepEqual(wb.extra, {
			custom_flag: 'abc',
			nested: { n: 1 },
			group: 'hero-group',
			group_override: true,
			group_weight: 20,
			case_sensitive: true,
			match_whole_words: false,
			use_regex: true,
			use_probability: true,
			selective: true,
			triggers: ['normal', 'swipe'],
			ignore_budget: true
		});

		const roundTrip = fromWorldbookEntry(wb, richOrig);
		assert.equal(diffLoreEntryPatch(richOrig, roundTrip), null);
	});

	it('never fabricates st_config fields on round-trip when original st_config is null', () => {
		const orig = sampleEntry({ st_config: null });
		const wb = toWorldbookEntry(orig);
		assert.equal(wb.extra, undefined);
		assert.equal(wb.strategy.scan_depth, 'same_as_global');
		assert.equal(wb.position.depth, 4);
		assert.equal(wb.probability, 100);

		const unchanged = fromWorldbookEntry(wb, orig);
		assert.equal(unchanged.st_config, null);
		assert.equal(diffLoreEntryPatch(orig, unchanged), null);

		const contentOnly = fromWorldbookEntry({ ...wb, content: '新内容' }, orig);
		assert.deepEqual(diffLoreEntryPatch(orig, contentOnly), { content: '新内容' });
	});

	it('emits minimal patch when editing modern nested fields or clearing st_config keys', () => {
		const orig = sampleEntry({
			st_config: { depth: 2, role: 1, group: 'g1', sticky: 3, extra: { foo: 1 } }
		});
		const wb = toWorldbookEntry(orig);
		wb.position.depth = 5;
		wb.effect.sticky = null;
		wb.recursion.prevent_outgoing = true;
		delete wb.extra?.group;

		const next = fromWorldbookEntry(wb, orig);
		assert.deepEqual(diffLoreEntryPatch(orig, next), {
			st_config: {
				depth: 5,
				role: 1,
				prevent_recursion: true,
				extra: { foo: 1 }
			}
		});
	});

	it('preserves delay_until_recursion: 0 without spurious diff', () => {
		const orig = sampleEntry({ st_config: { delay_until_recursion: 0 } });
		const wb = toWorldbookEntry(orig);
		assert.equal(wb.recursion.delay_until, null);
		const back = fromWorldbookEntry(wb, orig);
		assert.equal(diffLoreEntryPatch(orig, back), null);
	});

	it('supports legacy flat ST write-back compatibility', () => {
		const orig = sampleEntry();
		const mapped = fromSTWorldbookEntry({ comment: '新注释', name: '旧名字' }, orig);
		assert.equal(mapped.title, '新注释');

		const fromNameOnly = fromSTWorldbookEntry({ name: '仅名字' }, orig);
		assert.equal(fromNameOnly.title, '仅名字');

		const disabled = fromSTWorldbookEntry({ enabled: true, disable: true }, orig);
		assert.equal(disabled.enabled, false);

		const turnedOffViaEnabled = fromSTWorldbookEntry({ enabled: false, disable: false }, orig);
		assert.equal(turnedOffViaEnabled.enabled, false);

		const origKeys = sampleEntry({ keys: ['旧词'] });
		const legacyObj = {
			...toSTWorldbookEntry(origKeys),
			key: ['改了key'],
			keys: ['旧词'],
			depth: 8,
			probability: 50,
			preventRecursion: true,
			position: 4
		};
		const mappedLegacy = fromSTWorldbookEntry(legacyObj, origKeys);
		assert.deepEqual(mappedLegacy.keys, ['改了key']);
		assert.equal(mappedLegacy.position, 4);
		assert.deepEqual(mappedLegacy.st_config, {
			depth: 8,
			probability: 50,
			prevent_recursion: true
		});
	});
});

describe('resolveCharWorldbookNames', () => {
	const books: LorebookItem[] = [
		{
			id: 1,
			created_at: '',
			updated_at: '',
			name: '附加书A',
			character_id: null,
			entry_count: 1,
			chat_count: 1,
			report: {}
		},
		{
			id: 2,
			created_at: '',
			updated_at: '',
			name: '母系世界',
			character_id: 1,
			entry_count: 10,
			chat_count: 1,
			report: {}
		},
		{
			id: 3,
			created_at: '',
			updated_at: '',
			name: '附加书B',
			character_id: null,
			entry_count: 2,
			chat_count: 1,
			report: {}
		}
	];
	const bound: ChatLorebook[] = [
		{ id: 1, name: '旧名A', position: 0, created_at: '', updated_at: '' },
		{ id: 2, name: '母系世界', position: 1, created_at: '', updated_at: '' },
		{ id: 3, name: '附加书B', position: 2, created_at: '', updated_at: '' }
	];

	it('uses character lorebook as primary when bound, and others as additional', () => {
		assert.deepEqual(resolveCharWorldbookNames(bound, books, 2), {
			primary: '母系世界',
			additional: ['附加书A', '附加书B']
		});
	});

	it('falls back to first bound book when character has no bound lorebook', () => {
		assert.deepEqual(resolveCharWorldbookNames(bound, books, 99), {
			primary: '附加书A',
			additional: ['母系世界', '附加书B']
		});
	});

	it('returns null primary when no lorebooks are bound', () => {
		assert.deepEqual(resolveCharWorldbookNames([], books, 2), {
			primary: null,
			additional: []
		});
	});
});
