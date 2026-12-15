import { backOut, cubicIn, cubicOut } from 'svelte/easing';
import type { TransitionConfig } from 'svelte/transition';

const REDUCED_DURATION = 80;

function prefersReducedMotion() {
	return window.matchMedia('(prefers-reduced-motion: reduce)').matches;
}

function isMobileViewport() {
	return window.matchMedia('(max-width: 767px)').matches;
}

function respectReducedMotion(config: TransitionConfig): TransitionConfig {
	if (!prefersReducedMotion()) return config;
	return {
		duration: Math.min(
			typeof config.duration === 'number' ? config.duration : REDUCED_DURATION,
			REDUCED_DURATION
		),
		easing: cubicOut,
		css: (t) => `opacity:${t}`
	};
}

function visible(t: number) {
	return Math.max(0, Math.min(1, t));
}

export function overlayIn(_node: Element): TransitionConfig {
	return respectReducedMotion({
		duration: 180,
		easing: cubicOut,
		css: (t) => `opacity:${t}`
	});
}

export function overlayOut(_node: Element): TransitionConfig {
	return respectReducedMotion({
		duration: 160,
		easing: cubicIn,
		css: (t) => `opacity:${t}`
	});
}

export function modalIn(_node: Element): TransitionConfig {
	const mobile = isMobileViewport();
	return respectReducedMotion({
		duration: 220,
		easing: mobile ? cubicOut : backOut,
		css: (t, u) => {
			if (mobile) return `opacity:${t};transform:translateY(${12 * u}px)`;
			return `opacity:${visible(t)};transform:translateY(${8 * u}px) scale(${0.96 + 0.04 * t})`;
		}
	});
}

export function modalOut(_node: Element): TransitionConfig {
	const mobile = isMobileViewport();
	return respectReducedMotion({
		duration: 140,
		easing: cubicIn,
		css: (t, u) => {
			if (mobile) return `opacity:${t};transform:translateY(${12 * u}px)`;
			return `opacity:${t};transform:scale(${0.98 + 0.02 * t})`;
		}
	});
}

export function sheetIn(_node: Element): TransitionConfig {
	return respectReducedMotion({
		duration: 220,
		easing: cubicOut,
		css: (t, u) => `opacity:${t};transform:translateX(${24 * u}px)`
	});
}

export function sheetOut(_node: Element): TransitionConfig {
	return respectReducedMotion({
		duration: 160,
		easing: cubicIn,
		css: (t, u) => `opacity:${t};transform:translateX(${24 * u}px)`
	});
}

export function menuIn(_node: Element): TransitionConfig {
	return respectReducedMotion({
		duration: 160,
		easing: cubicOut,
		css: (t, u) => `opacity:${t};transform:translateY(${4 * u}px) scale(${0.96 + 0.04 * t})`
	});
}

export function menuOut(_node: Element): TransitionConfig {
	return respectReducedMotion({
		duration: 100,
		easing: cubicIn,
		css: (t, u) => `opacity:${t};transform:translateY(${4 * u}px) scale(${0.98 + 0.02 * t})`
	});
}

export function toolPanelIn(_node: Element): TransitionConfig {
	const mobile = isMobileViewport();
	return respectReducedMotion({
		duration: mobile ? 220 : 200,
		easing: mobile ? cubicOut : backOut,
		css: (t, u) => {
			if (mobile) return `transform:translateY(${100 * u}%)`;
			return `opacity:${visible(t)};transform:translateX(${12 * u}px) scale(${0.98 + 0.02 * t})`;
		}
	});
}

export function toolPanelOut(node: Element): TransitionConfig {
	const mobile = isMobileViewport();
	const dragOffset =
		node instanceof HTMLElement
			? Number.parseFloat(node.style.getPropertyValue('--sheet-drag')) || 0
			: 0;
	return respectReducedMotion({
		duration: mobile ? 160 : 120,
		easing: cubicIn,
		css: (t, u) => {
			if (mobile) return `transform:translateY(calc(${dragOffset}px + ${100 * u}%))`;
			return `opacity:${t};transform:translateX(${12 * u}px) scale(${0.98 + 0.02 * t})`;
		}
	});
}

export function toastIn(_node: Element): TransitionConfig {
	return respectReducedMotion({
		duration: 180,
		easing: cubicOut,
		css: (t, u) => `opacity:${t};transform:translateY(${8 * u}px)`
	});
}

export function toastOut(_node: Element): TransitionConfig {
	return respectReducedMotion({
		duration: 120,
		easing: cubicIn,
		css: (t, u) => `opacity:${t};transform:translateY(${4 * u}px)`
	});
}

export function toastStackDuration() {
	return prefersReducedMotion() ? 0 : 140;
}
