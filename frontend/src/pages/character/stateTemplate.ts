import type { StateSchema, StateSchemaNode } from '../../lib/types.ts';

export interface StateTemplateRow {
	path: string;
	type: string;
	initial: string;
	range: string;
	rule: string;
}

function isRecord(v: unknown): v is Record<string, unknown> {
	return typeof v === 'object' && v !== null && !Array.isArray(v);
}

function formatInitial(val: unknown): string {
	if (val === undefined) return '—';
	if (typeof val === 'string') return val === '' ? '""' : val;
	if (typeof val === 'number' || typeof val === 'boolean' || val === null) return String(val);
	try {
		return JSON.stringify(val);
	} catch {
		return String(val);
	}
}

function formatRange(node: StateSchemaNode): string {
	if (node.enum && node.enum.length > 0) {
		return node.enum.map((v) => String(v)).join(' / ');
	}
	const hasMin = typeof node.min === 'number';
	const hasMax = typeof node.max === 'number';
	if (hasMin && hasMax) return `${node.min} ~ ${node.max}`;
	if (hasMin) return `≥ ${node.min}`;
	if (hasMax) return `≤ ${node.max}`;
	return '—';
}

function orderedKeys(node: StateSchemaNode): string[] {
	const props = node.properties ?? {};
	const keys: string[] = [];
	const seen = new Set<string>();
	for (const k of node.order ?? []) {
		if (k !== '$meta' && Object.prototype.hasOwnProperty.call(props, k) && !seen.has(k)) {
			seen.add(k);
			keys.push(k);
		}
	}
	for (const k of Object.keys(props)) {
		if (k !== '$meta' && !seen.has(k)) {
			seen.add(k);
			keys.push(k);
		}
	}
	return keys;
}

export function flattenStateTemplate(schema: StateSchema, initial: unknown): StateTemplateRow[] {
	const rows: StateTemplateRow[] = [];
	if (!schema.root) return rows;

	function walk(node: StateSchemaNode, initVal: unknown, path: string) {
		let effectiveVal = initVal;
		let tupleDesc = '';
		if (node.described && Array.isArray(initVal)) {
			effectiveVal = initVal[0];
			if (typeof initVal[1] === 'string') {
				tupleDesc = initVal[1];
			}
		}

		const propKeys = orderedKeys(node);
		if (node.type === 'object' && propKeys.length > 0 && !node.described) {
			const obj = isRecord(effectiveVal) ? effectiveVal : {};
			for (const k of propKeys) {
				const child = node.properties?.[k];
				if (!child) continue;
				const nextPath = path ? `${path}.${k}` : k;
				walk(child, obj[k], nextPath);
			}
			return;
		}

		if (!path) return;

		const rule = node.rule || node.description || tupleDesc || '—';
		const range =
			formatRange(node) !== '—'
				? formatRange(node)
				: node.items
					? formatRange(node.items)
					: '—';

		rows.push({
			path,
			type: node.type || 'any',
			initial: formatInitial(effectiveVal),
			range,
			rule
		});
	}

	walk(schema.root, initial, '');
	return rows;
}
