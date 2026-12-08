import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { flattenStateTemplate } from './stateTemplate.ts';

describe('flattenStateTemplate', () => {
	it('flattens nested objects by path and unwraps described tuples', () => {
		const rows = flattenStateTemplate(
			{
				root: {
					type: 'object',
					order: ['世界', '镜华'],
					properties: {
						世界: {
							type: 'object',
							properties: {
								时间: { type: 'string', rule: '每次推进' }
							}
						},
						镜华: {
							type: 'object',
							properties: {
								好感度: { type: 'number', described: true, min: 0, max: 100, rule: '互动增减' },
								心情: { type: 'string', enum: ['平静', '开心'] }
							}
						}
					}
				}
			},
			{
				世界: { 时间: '14:00' },
				镜华: { 好感度: [42, '女仆长好感'], 心情: '平静' }
			}
		);

		assert.deepEqual(rows, [
			{ path: '世界.时间', type: 'string', initial: '14:00', range: '—', rule: '每次推进' },
			{ path: '镜华.好感度', type: 'number', initial: '42', range: '0 ~ 100', rule: '互动增减' },
			{ path: '镜华.心情', type: 'string', initial: '平静', range: '平静 / 开心', rule: '—' }
		]);
	});
});
