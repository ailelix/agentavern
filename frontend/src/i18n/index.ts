import { zhCN } from './zh-CN.ts';

const CURRENT_LOCALE = 'zh-CN';

export function t(key: string, params?: Record<string, string | number>): string {
	const template = zhCN[key];
	if (template === undefined) {
		if (import.meta.env?.DEV) {
			console.warn(`[i18n] missing key: ${key}`);
		}
		return key;
	}
	if (!params) return template;
	return template.replace(/\{(\w+)\}/g, (match, name: string) =>
		Object.prototype.hasOwnProperty.call(params, name) ? String(params[name]) : match
	);
}

export function formatNumber(n: number, opts?: Intl.NumberFormatOptions): string {
	return new Intl.NumberFormat(CURRENT_LOCALE, opts).format(n);
}

export function formatDateTime(iso: string): string {
	const d = new Date(iso);
	if (Number.isNaN(d.getTime())) return iso;
	return new Intl.DateTimeFormat(CURRENT_LOCALE, {
		year: 'numeric',
		month: '2-digit',
		day: '2-digit',
		hour: '2-digit',
		minute: '2-digit',
		hour12: false
	}).format(d);
}
