import { escapeHtml } from '../lib/markdown.ts';
import { compatReport } from '../lib/compatReport.ts';

export interface BuiltinDeps {
	getCardName: () => string;
	duringGenerating: () => boolean;
	saveSettings: () => Promise<void>;
	reloadChatWithoutEvents: () => Promise<void>;
	reloadAndRenderChatWithoutEvents: () => Promise<void>;
	getPromptCollection?: () => Array<Record<string, unknown>>;
}

function formatInlineMarkdown(escapedLine: string): string {
	const codeTokens: string[] = [];
	const withCode = escapedLine.replace(/`([^`\n]+)`/g, (_m, inner: string) => {
		const idx = codeTokens.length;
		codeTokens.push(`<code>${inner}</code>`);
		return `\u0000BCODE${idx}\u0000`;
	});

	const formatted = withCode
		.replace(/\[([^\]]+)\]\((https?:\/\/[^)\s]+)\)/g, '<a href="$2" target="_blank" rel="noopener noreferrer">$1</a>')
		.replace(/\*\*([^*\n]+?)\*\*/g, '<strong>$1</strong>')
		.replace(/__([^_\n]+?)__/g, '<strong>$1</strong>')
		.replace(/~~([^~\n]+?)~~/g, '<del>$1</del>')
		.replace(/\*([^*\n]+?)\*/g, '<em>$1</em>');

	return formatted.replace(/\u0000BCODE(\d+)\u0000/g, (_m, idxStr: string) => {
		return codeTokens[Number(idxStr)] ?? '';
	});
}

/**
 * Lightweight, zero-dependency, XSS-safe Markdown-to-HTML renderer used by
 * `builtin.renderMarkdown` and the minimal `showdown.Converter` shim.
 */
export function renderBuiltinMarkdown(raw: string): string {
	if (!raw) return '';
	const normalized = String(raw).replace(/\r\n/g, '\n');

	const fencedBlocks: string[] = [];
	const withFences = normalized.replace(
		/(^|\n)[ \t]*```([a-zA-Z0-9_-]*)[ \t]*\n([\s\S]*?)(?:\n)?[ \t]*```(?=[ \t]*(?:\n|$))/g,
		(_m, lead: string, lang: string, code: string) => {
			const idx = fencedBlocks.length;
			const cls = lang ? ` class="language-${escapeHtml(lang)}"` : '';
			fencedBlocks.push(`<pre><code${cls}>${escapeHtml(code)}</code></pre>`);
			return `${lead}\n\n\u0000BFENCE${idx}\u0000\n\n`;
		}
	);

	const blocks = withFences.split(/\n\s*\n/);
	const out: string[] = [];

	for (const block of blocks) {
		const trimmed = block.trim();
		if (!trimmed) continue;
		if (/^\u0000BFENCE\d+\u0000$/.test(trimmed)) {
			out.push(trimmed);
			continue;
		}
		if (/^(?:-{3,}|\*{3,}|_{3,})$/.test(trimmed)) {
			out.push('<hr>');
			continue;
		}

		const lines = block.split('\n');
		let i = 0;
		while (i < lines.length) {
			const line = lines[i];
			const headingMatch = /^(#{1,6})\s+(.*)$/.exec(line);
			if (headingMatch) {
				const level = headingMatch[1].length;
				out.push(`<h${level}>${formatInlineMarkdown(escapeHtml(headingMatch[2]))}</h${level}>`);
				i++;
				continue;
			}
			if (line.startsWith('>')) {
				const quoteLines: string[] = [];
				while (i < lines.length && lines[i].startsWith('>')) {
					quoteLines.push(formatInlineMarkdown(escapeHtml(lines[i].slice(1).replace(/^ /, ''))));
					i++;
				}
				out.push(`<blockquote>${quoteLines.join('<br>')}</blockquote>`);
				continue;
			}
			if (/^[ \t]*[-*+]\s+/.test(line)) {
				const items: string[] = [];
				while (i < lines.length && /^[ \t]*[-*+]\s+/.test(lines[i])) {
					const content = lines[i].replace(/^[ \t]*[-*+]\s+/, '');
					items.push(`<li>${formatInlineMarkdown(escapeHtml(content))}</li>`);
					i++;
				}
				out.push(`<ul>${items.join('')}</ul>`);
				continue;
			}
			if (/^[ \t]*\d+\.\s+/.test(line)) {
				const items: string[] = [];
				while (i < lines.length && /^[ \t]*\d+\.\s+/.test(lines[i])) {
					const content = lines[i].replace(/^[ \t]*\d+\.\s+/, '');
					items.push(`<li>${formatInlineMarkdown(escapeHtml(content))}</li>`);
					i++;
				}
				out.push(`<ol>${items.join('')}</ol>`);
				continue;
			}

			const paraLines: string[] = [];
			while (
				i < lines.length &&
				!lines[i].startsWith('>') &&
				!/^(#{1,6})\s+/.test(lines[i]) &&
				!/^[ \t]*[-*+]\s+/.test(lines[i]) &&
				!/^[ \t]*\d+\.\s+/.test(lines[i])
			) {
				paraLines.push(formatInlineMarkdown(escapeHtml(lines[i])));
				i++;
			}
			const joined = paraLines.join('<br>');
			if (joined) out.push(`<p>${joined}</p>`);
		}
	}

	return out.join('').replace(/\u0000BFENCE(\d+)\u0000/g, (_m, idxStr: string) => {
		return fencedBlocks[Number(idxStr)] ?? '';
	});
}

export function generateUuidV4(): string {
	if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
		return crypto.randomUUID();
	}
	return 'xxxxxxxx-xxxx-4xxx-yxxx-xxxxxxxxxxxx'.replace(/[xy]/g, (c) => {
		const r = (Math.random() * 16) | 0;
		const v = c === 'x' ? r : (r & 0x3) | 0x8;
		return v.toString(16);
	});
}

export function parseRegexFromString(raw: string): RegExp | null {
	if (typeof raw !== 'string' || !raw) return null;
	const match = /^\/([\s\S]*)\/([dgimsuvy]*)$/.exec(raw);
	try {
		if (match) {
			return new RegExp(match[1], match[2]);
		}
		return new RegExp(raw);
	} catch {
		return null;
	}
}

/**
 * Minimal zero-dependency `showdown` global compatible with `tavern_helper_template`
 * (`externals: { showdown: 'var showdown' }`).
 */
export function createShowdownCompat(): Record<string, unknown> {
	let globalFlavor = 'github';
	const globalOptions: Record<string, unknown> = {};

	class Converter {
		private options: Record<string, unknown>;
		private flavor: string;

		constructor(opts?: Record<string, unknown>) {
			this.flavor = globalFlavor;
			this.options = { ...globalOptions, ...(opts ?? {}) };
		}

		makeHtml(text: string): string {
			return renderBuiltinMarkdown(text ?? '');
		}

		setOption(key: string, value: unknown): void {
			this.options[key] = value;
		}

		getOption(key: string): unknown {
			return this.options[key];
		}

		getOptions(): Record<string, unknown> {
			return { ...this.options };
		}

		setFlavor(name: string): void {
			this.flavor = String(name ?? 'github');
		}

		getFlavor(): string {
			return this.flavor;
		}
	}

	return {
		Converter,
		setFlavor: (name: string) => {
			globalFlavor = String(name ?? 'github');
		},
		getFlavor: () => globalFlavor,
		setOption: (key: string, value: unknown) => {
			globalOptions[key] = value;
		},
		getOption: (key: string) => globalOptions[key],
		getOptions: () => ({ ...globalOptions }),
		getDefaultOptions: () => ({})
	};
}

/**
 * TavernHelper `builtin` global helper object (`@types/function/builtin.d.ts`).
 */
export function createBuiltinBindings(deps: BuiltinDeps): Record<string, unknown> {
	const reportNoop = (name: string) => {
		compatReport.recordUnimplemented(deps.getCardName(), `builtin.${name}`);
	};

	return {
		renderMarkdown: (text: string) => renderBuiltinMarkdown(text ?? ''),
		uuidv4: generateUuidV4,
		parseRegexFromString,
		duringGenerating: () => deps.duringGenerating(),
		copyText: (text: string) => {
			const str = String(text ?? '');
			try {
				if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
					void navigator.clipboard.writeText(str);
				}
			} catch {
				// Ignore clipboard permission errors in non-interactive contexts.
			}
		},
		saveSettings: () => deps.saveSettings(),
		reloadChatWithoutEvents: () => deps.reloadChatWithoutEvents(),
		reloadAndRenderChatWithoutEvents: () => deps.reloadAndRenderChatWithoutEvents(),
		getImageTokenCost: async () => 0,
		getVideoTokenCost: async () => 0,
		promptManager: {
			messages: [],
			getPromptCollection: () => ({
				collection: deps.getPromptCollection ? deps.getPromptCollection() : []
			})
		},
		addOneMessage: () => {
			reportNoop('addOneMessage');
		},
		reloadEditor: () => {
			reportNoop('reloadEditor');
		},
		reloadEditorDebounced: () => {
			reportNoop('reloadEditorDebounced');
		},
		renderPromptManager: () => {
			reportNoop('renderPromptManager');
		},
		renderPromptManagerDebounced: () => {
			reportNoop('renderPromptManagerDebounced');
		}
	};
}
