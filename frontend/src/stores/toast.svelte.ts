export type ToastLevel = 'info' | 'ok' | 'warn' | 'error';

export interface ToastItem {
	id: number;
	level: ToastLevel;
	text: string;
}

export const toasts: ToastItem[] = $state([]);

let nextId = 1;

export function dismissToast(id: number) {
	const idx = toasts.findIndex((item) => item.id === id);
	if (idx !== -1) {
		toasts.splice(idx, 1);
	}
}

export function toast(level: ToastLevel, text: string) {
	const id = nextId++;
	toasts.push({ id, level, text });
	if (typeof setTimeout !== 'undefined') {
		setTimeout(() => {
			dismissToast(id);
		}, 3000);
	}
}
