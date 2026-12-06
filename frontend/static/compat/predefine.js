// Predefine shim injected into same-origin card iframes before card scripts run.
(function () {
	'use strict';

	var parentCompat = null;
	try {
		parentCompat = window.parent && window.parent.AgenTavernCompat;
	} catch (_) {
		parentCompat = null;
	}
	if (!parentCompat) return;

	var iframeId = window.__AT_IFRAME_ID__ || '';
	var floor = typeof window.__AT_FLOOR__ === 'number' ? window.__AT_FLOOR__ : undefined;
	var scriptId = window.__AT_SCRIPT_ID__ || undefined;
	var scriptName = window.__AT_SCRIPT_NAME__ || undefined;
	var initialButtons = Array.isArray(window.__AT_SCRIPT_BUTTONS__)
		? window.__AT_SCRIPT_BUTTONS__
		: undefined;

	/*
	 * Card iframes are sized to their content, so the iframe "viewport" is the
	 * whole card (often taller than the screen). `position: fixed` modals and
	 * toasts written for a normal page would then sit relative to that tall
	 * box — e.g. a centred modal lands off-screen. Re-anchor fixed elements to
	 * the part of the iframe that is actually visible in the parent window.
	 */
	function installFixedViewportAdapter() {
		var frame = window.frameElement;
		var host = window.parent;
		if (!frame || !host) return;
		var tracked = []; // [{ el, top, bottom, full }]
		var scheduled = false;
		var needScan = false;

		function setIfChanged(style, prop, value) {
			// Writing an identical value would still trigger our MutationObserver.
			if (style.getPropertyValue(prop) !== value || style.getPropertyPriority(prop) !== 'important') {
				style.setProperty(prop, value, 'important');
			}
		}

		// The part of the parent window the iframe can show: the window clipped by
		// every scrolling/clipping ancestor (e.g. the chat list between header and composer).
		function clipRect() {
			var top = 0;
			var bottom = host.innerHeight;
			for (var el = frame.parentElement; el && el !== host.document.body; el = el.parentElement) {
				var oy = host.getComputedStyle(el).overflowY;
				if (oy === 'auto' || oy === 'scroll' || oy === 'hidden') {
					var cr = el.getBoundingClientRect();
					top = Math.max(top, cr.top);
					bottom = Math.min(bottom, cr.bottom);
				}
			}
			return { top: top, bottom: bottom };
		}

		function visibleWindow() {
			var r = frame.getBoundingClientRect();
			var c = clipRect();
			var top = Math.max(0, c.top - r.top);
			var bottom = Math.min(r.height, c.bottom - r.top);
			return {
				top: top,
				height: Math.max(0, bottom - top),
				frameHeight: r.height,
				clipHeight: c.bottom - c.top
			};
		}

		function isShown(el) {
			var cs = window.getComputedStyle(el);
			return cs.display !== 'none' && cs.visibility !== 'hidden';
		}

		// When a full-screen overlay opens while little of the iframe is on screen,
		// bring the iframe into view first so the dialog has room.
		function revealFor(vis, r) {
			if (vis.height >= 0.8 * Math.min(vis.clipHeight, vis.frameHeight)) return;
			try {
				frame.scrollIntoView({ block: r.top > clipRect().top ? 'start' : 'end' });
			} catch (_) {}
		}

		function remember(el) {
			for (var i = 0; i < tracked.length; i++) if (tracked[i].el === el) return;
			var cs = window.getComputedStyle(el);
			var vh = window.innerHeight;
			var top = cs.top === 'auto' ? null : parseFloat(cs.top);
			var bottom = cs.bottom === 'auto' ? null : parseFloat(cs.bottom);
			var full =
				(top === 0 && bottom === 0) || el.getBoundingClientRect().height >= vh - 1;
			tracked.push({ el: el, top: top, bottom: bottom, full: full, shown: false });
		}

		function scan() {
			var all = document.body ? document.body.getElementsByTagName('*') : [];
			for (var i = 0; i < all.length; i++) {
				if (window.getComputedStyle(all[i]).position === 'fixed') remember(all[i]);
			}
		}

		function place() {
			scheduled = false;
			if (needScan) {
				needScan = false;
				scan();
			}
			var vis = visibleWindow();
			for (var k = 0; k < tracked.length; k++) {
				var tk = tracked[k];
				var nowShown = tk.el.isConnected && isShown(tk.el);
				if (tk.full && nowShown && !tk.shown) {
					revealFor(vis, frame.getBoundingClientRect());
					vis = visibleWindow();
				}
				tk.shown = nowShown;
			}
			if (vis.height <= 0) return;
			var vh = window.innerHeight;
			tracked = tracked.filter(function (t) {
				return t.el.isConnected;
			});
			tracked.forEach(function (t) {
				var s = t.el.style;
				if (t.full) {
					setIfChanged(s, 'top', vis.top + 'px');
					setIfChanged(s, 'bottom', 'auto');
					setIfChanged(s, 'height', vis.height + 'px');
				} else if (t.top !== null) {
					// Small offsets are absolute (toasts); larger ones were percentages
					// of the viewport (centred dialogs), so scale them.
					var y = t.top <= 200 ? t.top : (t.top / vh) * vis.height;
					setIfChanged(s, 'top', vis.top + y + 'px');
				} else if (t.bottom !== null) {
					var below = vis.frameHeight - (vis.top + vis.height);
					setIfChanged(s, 'bottom', below + t.bottom + 'px');
				}
			});
		}

		function schedule(rescan) {
			if (rescan) needScan = true;
			if (scheduled) return;
			scheduled = true;
			window.requestAnimationFrame(place);
		}

		var start = function () {
			schedule(true);
			new MutationObserver(function () {
				schedule(true);
			}).observe(document.documentElement, {
				subtree: true,
				childList: true,
				attributes: true,
				attributeFilter: ['class', 'style']
			});
		};
		if (document.readyState === 'loading') {
			document.addEventListener('DOMContentLoaded', start);
		} else {
			start();
		}
		try {
			host.addEventListener('scroll', function () { schedule(false); }, true);
			host.addEventListener('resize', function () { schedule(false); });
		} catch (_) {}
	}

	function defineGetter(name, getter) {
		try {
			Object.defineProperty(window, name, {
				configurable: true,
				enumerable: true,
				get: getter
			});
		} catch (_) {
			try {
				window[name] = getter();
			} catch (_) {}
		}
	}

	installFixedViewportAdapter();

	if (typeof parentCompat.createIframeBindings === 'function') {
		var bindings = parentCompat.createIframeBindings({
			iframeId: iframeId,
			floor: floor,
			iframeWindow: window,
			scriptId: scriptId,
			scriptName: scriptName,
			initialButtons: initialButtons
		});
		if (bindings && typeof bindings === 'object') {
			Object.keys(bindings).forEach(function (key) {
				defineGetter(key, function () {
					return bindings[key];
				});
			});
		}
	}
})();
