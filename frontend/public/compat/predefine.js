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

		// Intentionally not handled: vmin/vmax units and window.innerHeight reads in card scripts.
		var VH_UNIT_RE = /(var\(--at-vh\s*,\s*1vh\))|(^|[\s(,:+\-*/])(-?(?:\d+(?:\.\d+)?|\.\d+))(?:[sdl]?vh)\b/gi;
		var processedSheets = typeof WeakSet === 'function' ? new WeakSet() : null;

		function rewriteVh(value) {
			if (!value || !/[sdl]?vh/i.test(value)) return value;
			return value.replace(VH_UNIT_RE, function (m, existing, prefix, num) {
				if (existing) return existing;
				return prefix + 'calc(' + num + ' * var(--at-vh, 1vh))';
			});
		}

		function rewriteStyleDecl(style) {
			if (!style || !style.length) return;
			var props = [];
			for (var i = 0; i < style.length; i++) {
				props.push(style[i]);
			}
			for (var j = 0; j < props.length; j++) {
				var prop = props[j];
				var val = style.getPropertyValue(prop);
				var next = rewriteVh(val);
				if (next !== val) {
					style.setProperty(prop, next, style.getPropertyPriority(prop));
				}
			}
		}

		function rewriteRules(rules) {
			if (!rules) return;
			for (var i = 0; i < rules.length; i++) {
				var rule = rules[i];
				if (rule.style) rewriteStyleDecl(rule.style);
				if (rule.cssRules) rewriteRules(rule.cssRules);
			}
		}

		function rewriteStyleSheets() {
			var sheets = document.styleSheets;
			if (!sheets) return;
			for (var i = 0; i < sheets.length; i++) {
				var sheet = sheets[i];
				if (processedSheets && processedSheets.has(sheet)) continue;
				try {
					var rules = sheet.cssRules;
					if (rules) rewriteRules(rules);
					if (processedSheets) processedSheets.add(sheet);
				} catch (_) {
					// Cross-origin or unreadable stylesheets cannot be inspected; skip them.
					if (processedSheets) processedSheets.add(sheet);
				}
			}
		}

		// vh means "screen height" to card authors (in SillyTavern it is the browser window), so map it
		// to the chat viewport, which does not move. Deriving it from the visible slice of this iframe
		// made card layout depend on scroll position: a card peeking in at an edge got a near-zero vh,
		// shrank, was pushed off screen, regrew, and pinned the chat scroll at that spot. Full-screen
		// fixed overlays are sized to the visible slice separately (see place()).
		function updateVhVar(vis) {
			var height = Math.max(0, vis.clipHeight);
			var atVh = height / 100 + 'px';
			var rootStyle = document.documentElement.style;
			if (rootStyle.getPropertyValue('--at-vh') !== atVh) {
				rootStyle.setProperty('--at-vh', atVh);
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
			rewriteStyleSheets();
			var all = document.body ? document.body.getElementsByTagName('*') : [];
			for (var i = 0; i < all.length; i++) {
				var el = all[i];
				if (el.style && el.style.length) rewriteStyleDecl(el.style);
				if (window.getComputedStyle(el).position === 'fixed') remember(el);
			}
		}

		function place() {
			scheduled = false;
			var vis = visibleWindow();
			updateVhVar(vis);
			if (needScan) {
				needScan = false;
				scan();
			}
			for (var k = 0; k < tracked.length; k++) {
				var tk = tracked[k];
				var nowShown = tk.el.isConnected && isShown(tk.el);
				if (tk.full && nowShown && !tk.shown) {
					revealFor(vis, frame.getBoundingClientRect());
					vis = visibleWindow();
					updateVhVar(vis);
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

	/*
	 * A card can embed another complete HTML document (e.g. a preset's option panel inside a
	 * character's message skin). The display pipeline turns such inner documents into
	 * <iframe data-at-nested="<base64>">; fill them in here — including copies the card makes
	 * by cloning innerHTML — size them to their content, and let them reach the app's composer
	 * through `window.parent.document.getElementById('send_textarea')` as they would in a
	 * top-level card frame.
	 */
	function installNestedFrames() {
		var HOST_IDS = { send_textarea: 1, send_but: 1, send_form: 1 };
		var nativeGetById = document.getElementById;
		document.getElementById = function (id) {
			var el = nativeGetById.call(document, id);
			if (el || !HOST_IDS[id]) return el;
			try {
				return window.top.document.getElementById(id);
			} catch (_) {
				return el;
			}
		};

		function decode(b64) {
			var bin = atob(b64);
			var bytes = new Uint8Array(bin.length);
			for (var i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
			return new TextDecoder().decode(bytes);
		}

		function fit(frame) {
			try {
				var d = frame.contentDocument;
				if (!d || !d.body) return;
				var h = Math.ceil(Math.max(d.body.scrollHeight, d.documentElement.offsetHeight));
				if (h > 0) frame.style.height = h + 'px';
			} catch (_) {}
		}

		function hydrate(frame) {
			if (frame.__atNested) return;
			var src = frame.getAttribute('data-at-nested');
			if (!src) return;
			frame.__atNested = true;
			try {
				var doc = frame.contentDocument;
				doc.open();
				doc.write(decode(src));
				doc.close();
				// Same rule as the app's card frames: matching color-scheme keeps the frame transparent.
				var scheme = frame.contentWindow.getComputedStyle(doc.documentElement).colorScheme;
				frame.style.colorScheme = scheme || 'normal';
				fit(frame);
				if (typeof ResizeObserver === 'function' && doc.body) {
					new ResizeObserver(function () {
						fit(frame);
					}).observe(doc.body);
				}
			} catch (err) {
				frame.__atNested = false;
				console.warn('[AgenTavern] nested frame failed', err);
			}
		}

		function scan(root) {
			if (!root || root.nodeType !== 1) return;
			if (root.tagName === 'IFRAME') {
				hydrate(root);
				return;
			}
			var list = root.querySelectorAll('iframe[data-at-nested]');
			for (var i = 0; i < list.length; i++) hydrate(list[i]);
		}

		new MutationObserver(function (records) {
			for (var r = 0; r < records.length; r++) {
				var added = records[r].addedNodes;
				for (var n = 0; n < added.length; n++) scan(added[n]);
			}
		}).observe(document.documentElement, { childList: true, subtree: true });
		if (document.readyState === 'loading') {
			document.addEventListener('DOMContentLoaded', function () {
				scan(document.documentElement);
			});
		} else {
			scan(document.documentElement);
		}

		// Inner documents written for a top-level card frame report their height this way.
		window.addEventListener('message', function (e) {
			var data = e.data;
			if (!data || data.type !== 'resizeIframe' || typeof data.height !== 'number') return;
			var list = document.querySelectorAll('iframe[data-at-nested]');
			for (var i = 0; i < list.length; i++) {
				if (list[i].contentWindow === e.source) list[i].style.height = Math.ceil(data.height) + 'px';
			}
		});
	}

	/*
	 * Hidden card scripts (TavernHelper script iframes, where `scriptId` is set and
	 * `floor` is undefined) expect jQuery `$` to query and create nodes against the
	 * host page (`window.parent.document`) by default — e.g. `$('#chat > .mes')`,
	 * `$('.mes[mesid=1]')`, or `$('<div>').attr('script_id', getScriptId()).appendTo('head')`
	 * — while an explicit second context argument like `$('head > style', document)`
	 * continues to target the script iframe's own document.
	 */
	function installScriptParentJQuery() {
		if (!scriptId || typeof floor === 'number') return;
		var origJQuery = window.jQuery || window.$;
		if (typeof origJQuery !== 'function') return;
		var parentDoc = null;
		try {
			if (window.parent && window.parent !== window) {
				parentDoc = window.parent.document;
			}
		} catch (_) {
			parentDoc = null;
		}
		if (!parentDoc) return;

		function parentBoundJQuery(selector, context) {
			if (arguments.length >= 2) {
				return origJQuery(selector, context);
			}
			if (typeof selector === 'string') {
				return origJQuery(selector, parentDoc);
			}
			return origJQuery(selector);
		}

		try {
			Object.setPrototypeOf(parentBoundJQuery, origJQuery);
		} catch (_) {}
		Object.keys(origJQuery).forEach(function (k) {
			try {
				parentBoundJQuery[k] = origJQuery[k];
			} catch (_) {}
		});
		parentBoundJQuery.fn = origJQuery.fn;
		parentBoundJQuery.prototype = origJQuery.prototype;

		['appendTo', 'prependTo', 'insertBefore', 'insertAfter', 'replaceAll'].forEach(
			function (method) {
				var origMethod = origJQuery.fn && origJQuery.fn[method];
				if (typeof origMethod !== 'function') return;
				origJQuery.fn[method] = function (target) {
					if (typeof target === 'string') {
						return origMethod.call(this, parentBoundJQuery(target));
					}
					return origMethod.call(this, target);
				};
			}
		);

		window.$ = parentBoundJQuery;
		window.jQuery = parentBoundJQuery;

		var cleaned = false;
		function cleanupHostNodes() {
			if (cleaned) return;
			cleaned = true;
			var scheduleCleanup =
				window.parent && typeof window.parent.setTimeout === 'function'
					? window.parent.setTimeout.bind(window.parent)
					: setTimeout;
			scheduleCleanup(function () {
				try {
					if (parentCompat && typeof parentCompat.cleanupScriptDom === 'function') {
						parentCompat.cleanupScriptDom(scriptId);
					}
				} catch (_) {}
			}, 0);
		}
		window.addEventListener('pagehide', cleanupHostNodes);
		window.addEventListener('unload', cleanupHostNodes);
	}

	installScriptParentJQuery();
	if (!scriptId || typeof floor === 'number') {
		installFixedViewportAdapter();
		installNestedFrames();
	}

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
