import {
	applySafeMode,
	observeSafeModeScope,
	readSafeMode,
	SAFE_MODE_KEY,
	writeSafeMode
} from '../lib/safeMode.ts';

export const safeMode = $state({ on: readSafeMode() });

export function setSafeMode(on: boolean): void {
	safeMode.on = on;
	writeSafeMode(on);
	applySafeMode(on);
}

export function initSafeMode(): () => void {
	const initial = readSafeMode();
	safeMode.on = initial;
	applySafeMode(initial);
	if (typeof window === 'undefined' || typeof document === 'undefined') {
		return () => {};
	}
	const scope = observeSafeModeScope(document);
	const onStorage = (e: StorageEvent) => {
		if (e.key === null || e.key === SAFE_MODE_KEY) {
			const next = readSafeMode();
			safeMode.on = next;
			applySafeMode(next);
		}
	};
	window.addEventListener('storage', onStorage);
	return () => {
		window.removeEventListener('storage', onStorage);
		scope.destroy();
	};
}
