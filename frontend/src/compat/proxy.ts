import { compatReport } from '../lib/compatReport.ts';

export function wrapWithCompatProxy<T extends Record<string, unknown>>(
	target: T,
	getCardName: () => string
): T {
	return new Proxy(target, {
		get(obj, prop, receiver) {
			if (Reflect.has(obj, prop)) {
				return Reflect.get(obj, prop, receiver);
			}
			if (typeof prop === 'symbol' || prop === 'then' || prop === 'toJSON') {
				return undefined;
			}
			const apiName = String(prop);
			return (..._args: unknown[]) => {
				compatReport.recordUnimplemented(getCardName(), apiName);
				return undefined;
			};
		}
	});
}
