import { observeSafeModeScope } from '../safeMode.ts';

const SHADOW_BASE_STYLE = `
:host {
	display: block;
	color: var(--text, #e6e9f2);
	font-family: var(--font-sans, sans-serif);
	font-size: 14px;
	line-height: 1.6;
	word-break: break-word;
}
*, *::before, *::after {
	box-sizing: border-box;
}
p {
	margin: 0 0 0.7em;
}
p:last-child {
	margin-bottom: 0;
}
blockquote {
	margin: 0 0 0.7em;
	padding: 4px 12px;
	border-left: 3px solid var(--accent, #7c6ef6);
	color: var(--text-muted, #939db0);
	background: rgba(124, 110, 246, 0.06);
	border-radius: 0 6px 6px 0;
}
blockquote:last-child {
	margin-bottom: 0;
}
code {
	font-family: var(--font-mono, monospace);
	font-size: 0.9em;
	padding: 1px 5px;
	border-radius: 4px;
	background: var(--surface-3, #262c3d);
}
pre {
	margin: 0 0 0.7em;
	padding: 10px 12px;
	border-radius: 6px;
	background: var(--bg, #0e1017);
	border: 1px solid var(--border, #2c3347);
	overflow-x: auto;
}
pre code {
	padding: 0;
	background: transparent;
}
a {
	color: var(--accent-hover, #9185fb);
}
details {
	border: 1px solid var(--border, #2c3347);
	border-radius: 6px;
	padding: 6px 10px;
	margin: 0 0 0.7em;
}
/* Models write action choices as bare <option> tags, which browsers keep on one line by default. */
option {
	white-space: normal;
}
summary {
	cursor: pointer;
	color: var(--text-muted, #939db0);
}
`;

export function shadowHtml(node: HTMLElement, html: string) {
	const root = node.shadowRoot ?? node.attachShadow({ mode: 'open' });
	const sm = observeSafeModeScope(root, { injectShadowStyle: true });
	let lastHtml = '';

	const render = (content: string) => {
		lastHtml = content;
		const styleEl = document.createElement('style');
		styleEl.textContent = SHADOW_BASE_STYLE;
		const bodyEl = document.createElement('div');
		bodyEl.innerHTML = content;
		root.replaceChildren(styleEl, bodyEl);
		sm.rescan();
	};

	render(html);

	return {
		update(nextHtml: string) {
			if (nextHtml === lastHtml) return;
			render(nextHtml);
		},
		destroy() {
			sm.destroy();
		}
	};
}

export function lightHtml(node: HTMLElement, html: string) {
	const sm = observeSafeModeScope(node);
	let lastHtml = html;
	node.innerHTML = html;
	sm.rescan();

	return {
		update(nextHtml: string) {
			if (nextHtml === lastHtml) return;
			lastHtml = nextHtml;
			node.innerHTML = nextHtml;
			sm.rescan();
		},
		destroy() {
			sm.destroy();
		}
	};
}
