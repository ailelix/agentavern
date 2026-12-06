import type { CompatGlobal } from '../lib/display/compatLoader.ts';

export function installCompatHost(): CompatGlobal {
	const w = window as unknown as { AgenTavernCompat?: CompatGlobal };
	if (!w.AgenTavernCompat) {
		w.AgenTavernCompat = {
			unregisterIframe() {},
			reportIframeError() {}
		};
	}
	return w.AgenTavernCompat;
}
