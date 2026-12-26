import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { readSafeMode, SAFE_MODE_KEY, writeSafeMode } from './safeMode.ts';

function fakeStorage(initial: Record<string, string> = {}): Storage {
	const map = new Map(Object.entries(initial));
	return {
		get length() {
			return map.size;
		},
		clear() {
			map.clear();
		},
		getItem(key: string) {
			return map.has(key) ? (map.get(key) as string) : null;
		},
		key(i: number) {
			return Array.from(map.keys())[i] ?? null;
		},
		removeItem(key: string) {
			map.delete(key);
		},
		setItem(key: string, value: string) {
			map.set(key, value);
		}
	};
}

describe('safeMode storage helpers', () => {
	it('returns true only when key equals "1"', () => {
		assert.equal(readSafeMode(fakeStorage({ [SAFE_MODE_KEY]: '1' })), true);
		assert.equal(readSafeMode(fakeStorage({})), false);
		assert.equal(readSafeMode(fakeStorage({ [SAFE_MODE_KEY]: '0' })), false);
		assert.equal(readSafeMode(fakeStorage({ [SAFE_MODE_KEY]: 'true' })), false);
	});

	it('writes "1" when enabled and removes key when disabled', () => {
		const st = fakeStorage();
		writeSafeMode(true, st);
		assert.equal(st.getItem(SAFE_MODE_KEY), '1');
		writeSafeMode(false, st);
		assert.equal(st.getItem(SAFE_MODE_KEY), null);
	});

	it('does not throw when storage getItem or setItem throws', () => {
		const broken = {
			getItem() {
				throw new Error('denied');
			},
			setItem() {
				throw new Error('quota');
			},
			removeItem() {
				throw new Error('denied');
			}
		} as unknown as Storage;

		assert.equal(readSafeMode(broken), false);
		assert.doesNotThrow(() => writeSafeMode(true, broken));
		assert.doesNotThrow(() => writeSafeMode(false, broken));
	});
});
