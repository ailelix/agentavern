import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { activityLabel } from './activity.ts';

describe('activityLabel', () => {
	it('maps known tool names and falls back to default', () => {
		assert.equal(activityLabel('lore_search'), '正在翻阅世界书…');
		assert.equal(activityLabel('wiki_search'), '正在查百科…');
		assert.equal(activityLabel('web_search'), '正在搜索网页…');
		assert.equal(activityLabel('web_fetch'), '正在读取网页…');
		assert.equal(activityLabel('commit_draft'), '正在定稿…');
		assert.equal(activityLabel(null), '咬文嚼字…');
		assert.equal(activityLabel('some_mcp_tool'), '咬文嚼字…');
		assert.equal(activityLabel(''), '咬文嚼字…');
	});
});
