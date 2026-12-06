import { api } from './api.ts';
import type { CardScriptFull } from './types.ts';

export interface ZodExtractResult {
	ok: boolean;
	scriptName?: string;
	fieldCount?: number;
	tupleCount?: number;
	error?: string;
}

const TIMEOUT_MS = 5000;

function rewriteImportsForLocal(
	content: string,
	zodBlobUrl: string,
	lodashBlobUrl: string,
	mvuBlobUrl: string
): string {
	return content.replace(
		/(import\s+[\s\S]*?\s+from\s+['"])([^'"]+)(['"])/g,
		(full, prefix: string, spec: string, suffix: string) => {
			const lower = spec.toLowerCase();
			// MVU first: helper modules such as ".../util/mvu_zod.js" also contain "zod"
			// but export registerMvuSchema, not z.
			if (lower.includes('magvarupdate') || lower.includes('mvu')) {
				return `${prefix}${mvuBlobUrl}${suffix}`;
			}
			if (lower.includes('zod')) {
				return `${prefix}${zodBlobUrl}${suffix}`;
			}
			if (lower.includes('lodash')) {
				return `${prefix}${lodashBlobUrl}${suffix}`;
			}
			return full;
		}
	);
}

/**
 * Execute one Zod schema card script inside a temporary hidden same-origin iframe
 * with stubbed registerMvuSchema/Mvu globals, convert the captured Zod schema via
 * z.toJSONSchema, and fail cleanly after 5s.
 */
export function extractJsonSchemaFromScript(
	script: CardScriptFull
): Promise<Record<string, unknown>> {
	return new Promise((resolve, reject) => {
		if (typeof window === 'undefined' || typeof document === 'undefined') {
			reject(new Error('仅支持在浏览器环境中解析 Zod schema'));
			return;
		}

		const zodBlob = new Blob(
			[
				'const zRef = window.z || window.zod || window.Zod;\nexport const z = zRef;\nexport const Zod = zRef;\nexport default zRef;\n'
			],
			{ type: 'text/javascript' }
		);
		const lodashBlob = new Blob(['export default window._;\n'], { type: 'text/javascript' });
		const mvuBlob = new Blob(
			[
				'export const registerMvuSchema = window.registerMvuSchema;\nexport const Mvu = window.Mvu;\nexport default window.Mvu;\n'
			],
			{ type: 'text/javascript' }
		);

		const zodUrl = URL.createObjectURL(zodBlob);
		const lodashUrl = URL.createObjectURL(lodashBlob);
		const mvuUrl = URL.createObjectURL(mvuBlob);

		const token = `cb_${Date.now()}_${Math.random().toString(36).slice(2, 9)}`;
		const cbName = `__AT_ZOD_EXTRACT_${token}`;
		const iframe = document.createElement('iframe');
		iframe.style.display = 'none';
		iframe.setAttribute('aria-hidden', 'true');

		let settled = false;
		let timer: ReturnType<typeof setTimeout> | null = null;

		const cleanup = () => {
			if (timer !== null) {
				clearTimeout(timer);
				timer = null;
			}
			delete (window as unknown as Record<string, unknown>)[cbName];
			iframe.remove();
			URL.revokeObjectURL(zodUrl);
			URL.revokeObjectURL(lodashUrl);
			URL.revokeObjectURL(mvuUrl);
		};

		const finishOk = (jsonSchema: Record<string, unknown>) => {
			if (settled) return;
			settled = true;
			cleanup();
			resolve(jsonSchema);
		};

		const finishErr = (msg: string) => {
			if (settled) return;
			settled = true;
			cleanup();
			reject(new Error(msg));
		};

		(window as unknown as Record<string, unknown>)[cbName] = (payload: {
			ok: boolean;
			schema?: Record<string, unknown>;
			error?: string;
		}) => {
			if (payload && payload.ok && payload.schema) {
				finishOk(payload.schema);
			} else {
				finishErr(payload?.error || 'Zod schema 提取失败');
			}
		};

		timer = setTimeout(() => {
			finishErr(`解析超时（超过 ${TIMEOUT_MS / 1000} 秒未调用 registerMvuSchema）`);
		}, TIMEOUT_MS);

		const rewritten = rewriteImportsForLocal(script.content, zodUrl, lodashUrl, mvuUrl).replace(
			/<\/script/gi,
			'<\\/script'
		);
		const endScript = '</scr' + 'ipt>';
		const cbNameLiteral = JSON.stringify(cbName).replace(/</g, '\\u003c');

		const shimScript = `
(function() {
	var done = false;
	function notify(payload) {
		if (done) return;
		done = true;
		try {
			var fn = window.parent && window.parent[${cbNameLiteral}];
			if (typeof fn === 'function') fn(payload);
		} catch (_) {}
	}
	function capture(schema) {
		try {
			var zRef = window.z || window.zod || window.Zod;
			if (!zRef || typeof zRef.toJSONSchema !== 'function') {
				notify({ ok: false, error: 'Zod v4 toJSONSchema 不可用' });
				return;
			}
			// MVU schemas use .transform(v => _.clamp(v, lo, hi)) etc., which plain
			// toJSONSchema rejects. Take the input side of pipes, degrade other
			// unrepresentable parts to {}, and recover recognisable clamps as bounds.
			var jsonSchema = zRef.toJSONSchema(schema, {
				io: 'input',
				unrepresentable: 'any',
				override: function (ctx) {
					try {
						var def = ctx.zodSchema && ctx.zodSchema._zod && ctx.zodSchema._zod.def;
						var out = def && def.type === 'pipe' && def.out && def.out._zod && def.out._zod.def;
						if (!out || out.type !== 'transform' || typeof out.transform !== 'function') return;
						var m = /clamp\\(\\s*[\\w$.]+\\s*,\\s*(-?[\\d.]+)\\s*,\\s*(-?[\\d.]+)\\s*\\)/.exec(String(out.transform));
						if (m) {
							ctx.jsonSchema.minimum = Number(m[1]);
							ctx.jsonSchema.maximum = Number(m[2]);
						}
					} catch (_) {}
				}
			});
			notify({ ok: true, schema: jsonSchema });
		} catch (e) {
			notify({ ok: false, error: (e && e.message) || String(e) });
		}
	}
	window.Zod = window.z || window.zod;
	window.registerMvuSchema = capture;
	window.registerVariableSchema = capture;
	window.Mvu = {
		registerMvuSchema: capture,
		parseMessage: function() {},
		events: {
			VARIABLE_UPDATE_STARTED: 'mvu_variable_update_started',
			VARIABLE_UPDATE_ENDED: 'mvu_variable_update_ended',
			SINGLE_VARIABLE_UPDATED: 'mvu_single_variable_updated'
		}
	};
	window.waitGlobalInitialized = function(name) {
		return Promise.resolve(name === 'Mvu' ? window.Mvu : window[name]);
	};
	window.eventOn = function() { return { stop: function() {} }; };
	window.eventOnce = function() { return { stop: function() {} }; };
	window.getVariables = function() { return {}; };
	window.replaceVariables = function() {};
	window.getChatMessages = function() { return []; };
	window.substitudeMacros = function(s) { return s || ''; };
	window.addEventListener('error', function(e) {
		notify({ ok: false, error: (e && e.message) || '脚本执行出错' });
	});
	window.addEventListener('unhandledrejection', function(e) {
		var r = e && e.reason;
		notify({ ok: false, error: (r && r.message) || String(r || '未捕获 Promise 异常') });
	});
})();
`;

		iframe.srcdoc = [
			'<!doctype html><html><head><meta charset="utf-8">',
			// Schema scripts commonly register inside $(() => ...), so jQuery must exist.
			`<script src="/compat/vendor/jquery.min.js">${endScript}`,
			`<script src="/compat/vendor/lodash.min.js">${endScript}`,
			`<script src="/compat/vendor/yaml.min.js">${endScript}`,
			`<script src="/compat/vendor/zod.min.js">${endScript}`,
			`<script>${shimScript}${endScript}`,
			'</head><body>',
			`<script type="module">${rewritten}${endScript}`,
			'</body></html>'
		].join('');

		document.body.appendChild(iframe);
	});
}

/**
 * Fetches scripts for charId, locates the first enabled/available Zod script,
 * extracts its JSON Schema, and pushes it to PUT /api/characters/:id/state-schema.
 */
export async function extractAndSaveZodSchema(charId: number): Promise<ZodExtractResult> {
	const scripts = await api.listCharacterScripts(charId);
	const zodScripts = scripts.filter((s) => s.is_mvu_zod && s.content.trim() !== '');
	if (zodScripts.length === 0) {
		return { ok: false, error: '未找到可用的 Zod schema 脚本' };
	}

	let lastErr = '未检测到 registerMvuSchema 调用';
	for (const sc of zodScripts) {
		try {
			const jsonSchema = await extractJsonSchemaFromScript(sc);
			const saved = await api.putCharacterStateSchema(charId, jsonSchema);
			return {
				ok: true,
				scriptName: sc.name,
				fieldCount: saved.state_template.field_count,
				tupleCount: saved.state_template.tuple_count
			};
		} catch (err) {
			lastErr = err instanceof Error ? err.message : String(err);
		}
	}

	return { ok: false, error: lastErr };
}
