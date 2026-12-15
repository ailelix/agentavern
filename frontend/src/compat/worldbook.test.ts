import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import type { ChatLorebook, LorebookItem, LoreEntry } from '../lib/types.ts';
import {
	diffLoreEntryPatch,
	fromSTWorldbookEntry,
	resolveCharWorldbookNames,
	toSTWorldbookEntry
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
		...overrides
	};
}

describe('worldbook ST entry mapping', () => {
	it('populates both legacy and modern ST aliases on read and drops extra fields on write', () => {
		const orig = sampleEntry();
		const st = toSTWorldbookEntry(orig);

		assert.equal(st.uid, 42);
		assert.equal(st.comment, '{{user}}设定：测试');
		assert.equal(st.name, '{{user}}设定：测试');
		assert.deepEqual(st.key, ['主角', '用户']);
		assert.deepEqual(st.keys, ['主角', '用户']);
		assert.deepEqual(st.keysecondary, ['次要']);
		assert.deepEqual(st.secondary_keys, ['次要']);
		assert.equal(st.enabled, true);
		assert.equal(st.disable, false);
		assert.equal(st.constant, false);
		assert.equal(st.order, 100);
		assert.equal(typeof st.probability, 'number');

		const roundTrip = fromSTWorldbookEntry(
			{ ...st, depth: 99, probability: 10, preventRecursion: true },
			orig
		);
		assert.equal(diffLoreEntryPatch(orig, roundTrip), null);
	});

	it('prefers comment over name on write-back', () => {
		const orig = sampleEntry();
		const mapped = fromSTWorldbookEntry({ comment: '新注释', name: '旧名字' }, orig);
		assert.equal(mapped.title, '新注释');

		const fromNameOnly = fromSTWorldbookEntry({ name: '仅名字' }, orig);
		assert.equal(fromNameOnly.title, '仅名字');
	});

	it('lets disable === true win when enabled and disable conflict', () => {
		const orig = sampleEntry({ enabled: true });
		const disabled = fromSTWorldbookEntry({ enabled: true, disable: true }, orig);
		assert.equal(disabled.enabled, false);

		const enabled = fromSTWorldbookEntry({ enabled: true, disable: false }, orig);
		assert.equal(enabled.enabled, true);

		const turnedOffViaEnabled = fromSTWorldbookEntry({ enabled: false, disable: false }, orig);
		assert.equal(turnedOffViaEnabled.enabled, false);
	});

	it('picks whichever of key / keys changed relative to original', () => {
		const orig = sampleEntry({ keys: ['旧词'] });
		const st1 = toSTWorldbookEntry(orig);
		st1.key = ['改了key'];
		assert.deepEqual(fromSTWorldbookEntry(st1, orig).keys, ['改了key']);

		const st2 = toSTWorldbookEntry(orig);
		st2.keys = ['改了keys'];
		assert.deepEqual(fromSTWorldbookEntry(st2, orig).keys, ['改了keys']);
	});

	it('produces minimal patch only for changed fields', () => {
		const orig = sampleEntry();
		const st = toSTWorldbookEntry(orig);
		st.content = '更新后的内容';
		st.keys = ['新词'];
		st.key = ['新词'];

		const next = fromSTWorldbookEntry(st, orig);
		assert.deepEqual(diffLoreEntryPatch(orig, next), {
			content: '更新后的内容',
			keys: ['新词']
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
