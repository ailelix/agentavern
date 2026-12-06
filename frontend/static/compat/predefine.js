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

	if (typeof parentCompat.createIframeBindings === 'function') {
		var bindings = parentCompat.createIframeBindings({
			iframeId: iframeId,
			floor: floor,
			iframeWindow: window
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
