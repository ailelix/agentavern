/// <reference types="vite/client" />
/// <reference types="svelte" />

declare module 'svelte/elements' {
	interface HTMLAttributes<T extends EventTarget> {
		mesid?: number | string;
		is_user?: string;
		is_system?: string;
	}
}

export {};
