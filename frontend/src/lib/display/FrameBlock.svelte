<script lang="ts">
	import { onDestroy, onMount } from 'svelte';
	import { emitIfCompatLoaded, ensureCompatLoaded } from './compatLoader.ts';
	import type { ExtractedFrame } from './split.ts';

	interface Props {
		frame: ExtractedFrame;
		chatId: number;
		floor: number;
		depth: number;
		renderDepth: number;
		charAvatar?: string;
		userAvatar?: string;
	}

	let {
		frame,
		chatId,
		floor,
		depth,
		renderDepth,
		charAvatar = '',
		userAvatar = ''
	}: Props = $props();

	let forceRender = $state(false);
	let compatReady = $state(false);
	let renderStartedEmitted = false;
	let renderEndedEmitted = false;
	let iframeEl: HTMLIFrameElement | undefined = $state();
	let heightPx = $state(50);

	const nonce = Math.random().toString(36).slice(2, 8);
	let iframeId = $derived(`at-frame-${floor}-${frame.index}-${nonce}`);

	let shouldRender = $derived(depth < renderDepth || forceRender);

	function escapeAttr(val: string): string {
		return val.replace(/&/g, '&amp;').replace(/"/g, '&quot;').replace(/</g, '&lt;');
	}

	function buildHeadInjection(): string {
		const charCss = charAvatar ? `url("${escapeAttr(charAvatar)}")` : 'none';
		const userCss = userAvatar ? `url("${escapeAttr(userAvatar)}")` : 'none';
		return `
<meta charset="utf-8" />
<style data-at-base>
:root {
	--xb-char-avatar: ${charCss};
	--xb-user-avatar: ${userCss};
}
html { height: auto; }
body {
	margin: 0;
	padding: 0;
	height: auto;
	background: transparent;
	color: #e6e9f2;
	font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', 'PingFang SC', sans-serif;
}
.xb-user-avatar, .xb-char-avatar {
	display: inline-block;
	width: 36px;
	height: 36px;
	border-radius: 50%;
	background-size: cover;
	background-position: center;
}
.xb-user-avatar { background-image: var(--xb-user-avatar); }
.xb-char-avatar { background-image: var(--xb-char-avatar); }
</style>
<link rel="stylesheet" href="/compat/vendor/toastr.min.css" />
<script src="/compat/vendor/jquery.min.js"><\/script>
<script src="/compat/vendor/lodash.min.js"><\/script>
<script src="/compat/vendor/toastr.min.js"><\/script>
<script src="/compat/vendor/yaml.min.js"><\/script>
<script src="/compat/vendor/zod.min.js"><\/script>
<script src="/compat/vendor/vue.runtime.global.prod.js"><\/script>
<script src="/compat/vendor/vue-router.global.prod.js"><\/script>
<script>
window.__AT_IFRAME_ID__ = ${JSON.stringify(iframeId)};
window.__AT_FLOOR__ = ${JSON.stringify(floor)};
window.addEventListener('error', function(e) {
	try {
		var c = window.parent && window.parent.AgenTavernCompat;
		if (c && c.reportIframeError) {
			c.reportIframeError({
				iframeId: window.__AT_IFRAME_ID__,
				floor: window.__AT_FLOOR__,
				message: e.message || String(e.error || 'Unknown error'),
				stack: e.error && e.error.stack ? String(e.error.stack) : ''
			});
		}
	} catch (_) {}
});
window.addEventListener('unhandledrejection', function(e) {
	try {
		var c = window.parent && window.parent.AgenTavernCompat;
		if (c && c.reportIframeError) {
			var r = e.reason;
			c.reportIframeError({
				iframeId: window.__AT_IFRAME_ID__,
				floor: window.__AT_FLOOR__,
				message: r && r.message ? r.message : String(r || 'Unhandled rejection'),
				stack: r && r.stack ? String(r.stack) : ''
			});
		}
	} catch (_) {}
});
<\/script>
<script src="/compat/predefine.js"><\/script>`;
	}

	function assembleSrcdoc(rawHtml: string): string {
		const injection = buildHeadInjection();
		const headMatch = /<head\b[^>]*>/i.exec(rawHtml);
		if (headMatch) {
			const idx = headMatch.index + headMatch[0].length;
			return rawHtml.slice(0, idx) + injection + rawHtml.slice(idx);
		}
		const htmlMatch = /<html\b[^>]*>/i.exec(rawHtml);
		if (htmlMatch) {
			const idx = htmlMatch.index + htmlMatch[0].length;
			return rawHtml.slice(0, idx) + `<head>${injection}</head>` + rawHtml.slice(idx);
		}
		return `<!DOCTYPE html><html><head>${injection}</head><body>${rawHtml}</body></html>`;
	}

	let srcdocValue = $derived(
		frame.kind === 'html' && shouldRender && compatReady ? assembleSrcdoc(frame.code) : ''
	);

	let resizeObs: ResizeObserver | null = null;
	let observedDoc: Document | null = null;
	// The iframe element must use the same color-scheme as the card's document, otherwise the
	// browser paints an opaque (white) canvas behind it instead of letting the chat show through.
	let frameScheme = $state('normal');

	function syncHeight() {
		const doc = iframeEl?.contentDocument;
		if (!doc) return;
		const next = Math.max(
			50,
			Math.ceil(Math.max(doc.body?.scrollHeight ?? 0, doc.documentElement?.offsetHeight ?? 0))
		);
		if (next !== heightPx) heightPx = next;
	}

	// Sizes the frame to the card's document and follows its changes. Runs once the card's DOM
	// is parsed, not on `load`: `load` waits for every image, font and CDN script (and nested
	// frame), and one blocked host would leave the card squashed at the minimum height.
	function attachResizeObserver() {
		if (!iframeEl) return;
		try {
			const doc = iframeEl.contentDocument;
			if (!doc || !doc.body || doc.URL !== 'about:srcdoc') return;
			if (doc !== observedDoc) {
				resizeObs?.disconnect();
				observedDoc = doc;
				frameScheme =
					iframeEl.contentWindow?.getComputedStyle(doc.documentElement).colorScheme || 'normal';
				resizeObs = new ResizeObserver(() => syncHeight());
				resizeObs.observe(doc.body);
			}
			syncHeight();
		} catch {
			// Cross-origin URL iframe cannot access contentDocument.
		}
	}

	function handleFrameLoad() {
		attachResizeObserver();
		if (!renderEndedEmitted) {
			renderEndedEmitted = true;
			void emitIfCompatLoaded('message_iframe_render_ended', iframeId, floor);
		}
	}

	let lastEmittedSrcdoc = '';

	$effect(() => {
		const cur = srcdocValue;
		if (cur !== lastEmittedSrcdoc) {
			lastEmittedSrcdoc = cur;
			renderStartedEmitted = false;
			renderEndedEmitted = false;
		}
		if (frame.kind === 'html' && shouldRender && compatReady && !renderStartedEmitted) {
			renderStartedEmitted = true;
			void emitIfCompatLoaded('message_iframe_render_started', iframeId, floor);
		}
	});

	$effect(() => {
		if (!iframeEl || !srcdocValue) return;
		const started = Date.now();
		const timer = setInterval(() => {
			const doc = iframeEl?.contentDocument;
			if (doc && doc.URL === 'about:srcdoc' && doc.readyState !== 'loading') {
				attachResizeObserver();
				clearInterval(timer);
			} else if (Date.now() - started > 30000) {
				clearInterval(timer);
			}
		}, 100);
		return () => clearInterval(timer);
	});

	onMount(() => {
		if (frame.kind === 'html') {
			void ensureCompatLoaded(chatId).then(async () => {
				if (shouldRender && !renderStartedEmitted) {
					renderStartedEmitted = true;
					await emitIfCompatLoaded('message_iframe_render_started', iframeId, floor);
				}
				compatReady = true;
			});
		}
	});

	onDestroy(() => {
		resizeObs?.disconnect();
		resizeObs = null;
		observedDoc = null;
	});

	$effect(() => {
		const idToClean = iframeId;
		return () => {
			if (typeof window !== 'undefined') {
				const w = window as unknown as {
					AgenTavernCompat?: { unregisterIframe?: (id: string) => void };
				};
				w.AgenTavernCompat?.unregisterIframe?.(idToClean);
			}
		};
	});
</script>

{#if !shouldRender}
	<div class="collapsed-frame">
		<span class="muted">前端内容（较早楼层）</span>
		<button type="button" class="small" onclick={() => (forceRender = true)}>点击渲染</button>
	</div>
{:else if frame.kind === 'url'}
	<iframe
		bind:this={iframeEl}
		id={iframeId}
		data-floor={floor}
		src={frame.url}
		title={`楼层 #${floor} 外部页面`}
		class="card-frame url-frame"
	></iframe>
{:else if compatReady}
	<iframe
		bind:this={iframeEl}
		id={iframeId}
		data-floor={floor}
		srcdoc={srcdocValue}
		title={`楼层 #${floor} 前端卡片`}
		class="card-frame"
		style={`height: ${heightPx}px; color-scheme: ${frameScheme};`}
		onload={handleFrameLoad}
	></iframe>
{:else}
	<div class="collapsed-frame muted">正在初始化兼容环境…</div>
{/if}

<style>
	.collapsed-frame {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 10px;
		padding: 10px 12px;
		margin: 6px 0;
		background: var(--bg);
		border: 1px dashed var(--border);
		border-radius: var(--radius-sm);
		font-size: 13px;
	}
	.card-frame {
		width: 100%;
		border: none;
		display: block;
		background: transparent;
		min-height: 50px;
	}
	.url-frame {
		min-height: 800px;
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
	}
	button.small {
		padding: 3px 10px;
		font-size: 12px;
	}
</style>
