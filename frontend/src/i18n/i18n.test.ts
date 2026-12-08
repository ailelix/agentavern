import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { t } from './index.ts';
import { zhCN } from './zh-CN.ts';

describe('i18n', () => {
	it('replaces {name} placeholders', () => {
		assert.equal(t('home.chatCount', { count: 3 }), '3 场聊天');
	});

	it('returns key when translation is missing', () => {
		assert.equal(t('nonexistent.key.xyz'), 'nonexistent.key.xyz');
	});

	it('has no empty values in zh-CN dictionary', () => {
		for (const [key, val] of Object.entries(zhCN)) {
			assert.ok(typeof val === 'string' && val.trim().length > 0, `Empty value for ${key}`);
		}
	});
});
