export const SAFE_MODE_KEY = 'agentavern.safeMode';
export const SAFE_MODE_EVENT = 'at-safe-mode';

const URL_BG_RE = /url\s*\(/i;
const SAFE_MODE_STYLE_ATTR = 'data-at-sm';
const MARK_BG = 'data-at-sm-bg';
const MARK_BEFORE = 'data-at-sm-before';
const MARK_AFTER = 'data-at-sm-after';
const MARK_XFRAME = 'data-at-sm-xframe';
const SKIP_ATTR = 'data-at-sm-skip';
const PENDING_ATTR = 'data-at-sm-pending';

export const SHADOW_SAFE_MODE_CSS = `
img, video, canvas, svg image { filter: blur(16px) !important; }
iframe[${MARK_XFRAME}="1"] { filter: blur(16px) !important; }
[${MARK_BG}="1"] { background-image: none !important; }
[${MARK_BEFORE}="1"]::before { background-image: none !important; }
[${MARK_AFTER}="1"]::after { background-image: none !important; }
`;

export function readSafeMode(storage?: Storage): boolean {
	try {
		const st = storage ?? (typeof localStorage !== 'undefined' ? localStorage : undefined);
		if (!st) return false;
		return st.getItem(SAFE_MODE_KEY) === '1';
	} catch {
		return false;
	}
}

export function writeSafeMode(on: boolean, storage?: Storage): void {
	try {
		const st = storage ?? (typeof localStorage !== 'undefined' ? localStorage : undefined);
		if (!st) return;
		if (on) {
			st.setItem(SAFE_MODE_KEY, '1');
		} else {
			st.removeItem(SAFE_MODE_KEY);
		}
	} catch {
		// Storage unavailable or blocked; keep current page state active.
	}
}

export function isSafeModeOn(): boolean {
	if (typeof document === 'undefined') return false;
	return document.documentElement.hasAttribute('data-safe-mode');
}

export function applySafeMode(on: boolean): void {
	if (typeof document === 'undefined') return;
	const root = document.documentElement;
	if (on) {
		root.setAttribute('data-safe-mode', '1');
	} else {
		root.removeAttribute('data-safe-mode');
		root.removeAttribute(PENDING_ATTR);
	}
	if (typeof window !== 'undefined') {
		window.dispatchEvent(new CustomEvent(SAFE_MODE_EVENT, { detail: { on } }));
	}
}

function setMark(el: Element, attr: string, on: boolean): void {
	if (on) {
		if (el.getAttribute(attr) !== '1') el.setAttribute(attr, '1');
	} else if (el.hasAttribute(attr)) {
		el.removeAttribute(attr);
	}
}

function clearMarks(root: ParentNode): void {
	const list = root.querySelectorAll(
		`[${MARK_BG}],[${MARK_BEFORE}],[${MARK_AFTER}],[${MARK_XFRAME}]`
	);
	for (const el of list) {
		el.removeAttribute(MARK_BG);
		el.removeAttribute(MARK_BEFORE);
		el.removeAttribute(MARK_AFTER);
		el.removeAttribute(MARK_XFRAME);
	}
	if (root instanceof Element) {
		root.removeAttribute(MARK_BG);
		root.removeAttribute(MARK_BEFORE);
		root.removeAttribute(MARK_AFTER);
		root.removeAttribute(MARK_XFRAME);
	}
}

export interface SafeModeScopeHandle {
	sync: () => void;
	rescan: () => void;
	destroy: () => void;
}

/**
 * Observes a Document, ShadowRoot, or HTMLElement subtree so that CSS `url()` background images
 * (including `::before` / `::after`) and dynamically inserted cross-origin iframes are masked
 * while safe mode is on, without touching inline styles.
 */
export function observeSafeModeScope(
	target: Document | ShadowRoot | HTMLElement,
	opts?: { injectShadowStyle?: boolean }
): SafeModeScopeHandle {
	const isDoc = typeof Document !== 'undefined' && target instanceof Document;
	const isShadow = typeof ShadowRoot !== 'undefined' && target instanceof ShadowRoot;
	const win = isDoc ? target.defaultView : typeof window !== 'undefined' ? window : null;
	const rootEl = isDoc ? target.documentElement : isShadow ? null : target;
	let observer: MutationObserver | null = null;
	let rafId = 0;
	let styleEl: HTMLStyleElement | null = null;

	const ensureStyle = () => {
		if (!opts?.injectShadowStyle || !isShadow) return;
		if (!styleEl || !styleEl.isConnected) {
			styleEl = target.ownerDocument.createElement('style');
			styleEl.setAttribute(SAFE_MODE_STYLE_ATTR, '1');
			styleEl.textContent = SHADOW_SAFE_MODE_CSS;
			target.prepend(styleEl);
		}
	};

	const removeStyle = () => {
		if (styleEl && styleEl.isConnected) {
			styleEl.remove();
		}
		styleEl = null;
	};

	const crossOrigin = (frame: HTMLIFrameElement): boolean => {
		try {
			return !frame.contentDocument;
		} catch {
			return true;
		}
	};

	/** Re-marks `els`. Old marks come off first, so computed styles show the element's own background. */
	const markElements = (els: Iterable<Element>) => {
		if (!win) return;
		const list: Element[] = [];
		for (const el of els) {
			if (el.tagName === 'IFRAME') {
				setMark(el, MARK_XFRAME, crossOrigin(el as HTMLIFrameElement));
				continue;
			}
			setMark(el, MARK_BG, false);
			setMark(el, MARK_BEFORE, false);
			setMark(el, MARK_AFTER, false);
			if (!el.hasAttribute(SKIP_ATTR)) list.push(el);
		}
		const found = list.map((el) => {
			const before = win.getComputedStyle(el, '::before');
			const after = win.getComputedStyle(el, '::after');
			return [
				URL_BG_RE.test(win.getComputedStyle(el).backgroundImage),
				before.content !== 'none' && URL_BG_RE.test(before.backgroundImage),
				after.content !== 'none' && URL_BG_RE.test(after.backgroundImage)
			];
		});
		found.forEach(([bg, before, after], i) => {
			if (bg) setMark(list[i], MARK_BG, true);
			if (before) setMark(list[i], MARK_BEFORE, true);
			if (after) setMark(list[i], MARK_AFTER, true);
		});
	};

	// Subtrees changed since the last scan; null means everything. Keeps typing and streaming cheap.
	let dirty: Set<Element> | null = new Set();

	const runScan = () => {
		rafId = 0;
		const roots = dirty;
		dirty = new Set();
		if (!win || !isSafeModeOn()) return;
		if (isDoc) target.documentElement.removeAttribute(PENDING_ATTR);
		const els = new Set<Element>();
		const add = (root: ParentNode) => {
			if (root instanceof Element) els.add(root);
			for (const el of root.querySelectorAll('*')) els.add(el);
		};
		if (roots === null) {
			add(isDoc ? (target.body ?? target.documentElement) : target);
		} else {
			for (const root of roots) if (root.isConnected) add(root);
		}
		markElements(els);
	};

	const scanAll = () => {
		dirty = null;
		runScan();
	};

	const collectDirty = (records: MutationRecord[]) => {
		for (const r of records) {
			if (dirty === null) return;
			if (r.type === 'attributes') {
				// A class can also restyle siblings, so rescan from the parent.
				const el = r.target as Element;
				dirty.add(r.attributeName === 'class' ? (el.parentElement ?? el) : el);
				continue;
			}
			for (const node of r.addedNodes) {
				if (!(node instanceof Element) || node === styleEl) continue;
				if (node.matches('style, link') || node.querySelector('style, link')) dirty = null;
				else dirty.add(node);
				if (dirty === null) return;
			}
		}
	};

	const scheduleScan = () => {
		if (!win || rafId || !isSafeModeOn()) return;
		if (dirty !== null && dirty.size === 0) return;
		rafId = win.requestAnimationFrame(runScan);
	};

	// A stylesheet finishing its download restyles the page without any DOM mutation.
	const onLoad = (e: Event) => {
		if (!(e.target instanceof HTMLLinkElement)) return;
		dirty = null;
		scheduleScan();
	};

	const startObserver = () => {
		if (observer || typeof MutationObserver === 'undefined') return;
		const observeTarget = isDoc ? target.documentElement : target;
		if (!observeTarget) return;
		observer = new MutationObserver((records) => {
			collectDirty(records);
			scheduleScan();
		});
		observer.observe(observeTarget, {
			subtree: true,
			childList: true,
			attributes: true,
			attributeFilter: ['class', 'style']
		});
		target.addEventListener('load', onLoad, true);
	};

	const stopObserver = () => {
		if (observer) {
			observer.disconnect();
			observer = null;
			target.removeEventListener('load', onLoad, true);
		}
		if (rafId && win) {
			win.cancelAnimationFrame(rafId);
			rafId = 0;
		}
	};

	const sync = () => {
		if (isSafeModeOn()) {
			ensureStyle();
			if (isDoc && target.readyState === 'loading') {
				target.documentElement.setAttribute(PENDING_ATTR, '1');
			} else {
				scanAll();
			}
			startObserver();
		} else {
			stopObserver();
			removeStyle();
			clearMarks(target);
			if (isDoc) {
				target.documentElement.removeAttribute(PENDING_ATTR);
			}
		}
	};

	const onEvent = () => sync();
	const onReady = () => {
		if (isSafeModeOn()) scanAll();
	};
	if (typeof window !== 'undefined') {
		window.addEventListener(SAFE_MODE_EVENT, onEvent);
	}
	if (isDoc && target.readyState === 'loading') {
		target.addEventListener('DOMContentLoaded', onReady, { once: true });
	}
	sync();

	return {
		sync,
		rescan: () => {
			if (isSafeModeOn()) {
				ensureStyle();
				scanAll();
			}
		},
		destroy: () => {
			stopObserver();
			removeStyle();
			clearMarks(target);
			if (typeof window !== 'undefined') {
				window.removeEventListener(SAFE_MODE_EVENT, onEvent);
			}
			if (isDoc) {
				target.removeEventListener('DOMContentLoaded', onReady);
			}
		}
	};
}
