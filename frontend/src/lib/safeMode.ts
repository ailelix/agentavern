export const SAFE_MODE_KEY = 'agentavern.safeMode';
export const SAFE_MODE_EVENT = 'at-safe-mode';

const URL_BG_RE = /url\s*\(/i;
const SAFE_MODE_STYLE_ATTR = 'data-at-sm';
const MARK_BG = 'data-at-sm-bg';
const MARK_BEFORE = 'data-at-sm-before';
const MARK_AFTER = 'data-at-sm-after';
const MARK_XFRAME = 'data-at-sm-xframe';
const SKIP_ATTR = 'data-at-sm-skip';
const PROBE_ATTR = 'data-at-sm-probe';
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

	const scanElement = (el: Element) => {
		if (!win) return;
		if (el.hasAttribute(SKIP_ATTR)) {
			setMark(el, MARK_BG, false);
			setMark(el, MARK_BEFORE, false);
			setMark(el, MARK_AFTER, false);
			return;
		}
		if (el.tagName === 'IFRAME') {
			const frame = el as HTMLIFrameElement;
			try {
				const d = frame.contentDocument;
				if (!d) {
					setMark(frame, MARK_XFRAME, true);
				} else {
					setMark(frame, MARK_XFRAME, false);
				}
			} catch {
				setMark(frame, MARK_XFRAME, true);
			}
			return;
		}
		const cs = win.getComputedStyle(el);
		setMark(el, MARK_BG, URL_BG_RE.test(cs.backgroundImage));
		const cb = win.getComputedStyle(el, '::before');
		setMark(el, MARK_BEFORE, cb.content !== 'none' && URL_BG_RE.test(cb.backgroundImage));
		const ca = win.getComputedStyle(el, '::after');
		setMark(el, MARK_AFTER, ca.content !== 'none' && URL_BG_RE.test(ca.backgroundImage));
	};

	const runScan = () => {
		rafId = 0;
		if (!win || !isSafeModeOn()) return;
		const docEl = isDoc ? target.documentElement : null;
		const prevDisabled = styleEl ? styleEl.disabled : false;
		if (docEl) docEl.setAttribute(PROBE_ATTR, '1');
		if (styleEl) styleEl.disabled = true;
		try {
			if (!isDoc && rootEl instanceof Element) scanElement(rootEl);
			const container: ParentNode | null = isDoc ? target.body ?? target.documentElement : target;
			if (container) {
				const nodes = container.querySelectorAll('*');
				for (let i = 0; i < nodes.length; i++) {
					scanElement(nodes[i]);
				}
			}
		} finally {
			if (styleEl) styleEl.disabled = prevDisabled;
			if (docEl) {
				docEl.removeAttribute(PROBE_ATTR);
				docEl.removeAttribute(PENDING_ATTR);
			}
		}
	};

	const scheduleScan = () => {
		if (!win || rafId || !isSafeModeOn()) return;
		rafId = win.requestAnimationFrame(runScan);
	};

	const startObserver = () => {
		if (observer || typeof MutationObserver === 'undefined') return;
		const observeTarget = isDoc ? target.documentElement : target;
		if (!observeTarget) return;
		observer = new MutationObserver(() => {
			scheduleScan();
		});
		observer.observe(observeTarget, {
			subtree: true,
			childList: true,
			attributes: true,
			attributeFilter: ['class', 'style']
		});
	};

	const stopObserver = () => {
		if (observer) {
			observer.disconnect();
			observer = null;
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
				runScan();
			}
			startObserver();
		} else {
			stopObserver();
			removeStyle();
			clearMarks(target);
			if (isDoc) {
				target.documentElement.removeAttribute(PENDING_ATTR);
				target.documentElement.removeAttribute(PROBE_ATTR);
			}
		}
	};

	const onEvent = () => sync();
	const onReady = () => {
		if (isSafeModeOn()) runScan();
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
				runScan();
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
