export const ACCENT_PRESETS = {
	amber: '#D9A25B',
	mint: '#4FBFA5',
	mono: '#E8EAF0'
} as const;

export interface DerivedAccent {
	accent: string;
	accentHover: string;
	accentSoft: string;
	onAccent: '#12141C' | '#FFFFFF';
}

const HEX_RE = /^#([0-9a-fA-F]{6})$/;

function parseHex(hex: string): [number, number, number] | null {
	const m = HEX_RE.exec(hex.trim());
	if (!m) return null;
	const raw = m[1];
	return [
		parseInt(raw.slice(0, 2), 16),
		parseInt(raw.slice(2, 4), 16),
		parseInt(raw.slice(4, 6), 16)
	];
}

function toHex(r: number, g: number, b: number): string {
	const clampByte = (v: number) => Math.max(0, Math.min(255, Math.round(v)));
	return (
		'#' +
		[clampByte(r), clampByte(g), clampByte(b)]
			.map((v) => v.toString(16).padStart(2, '0').toUpperCase())
			.join('')
	);
}

function relativeLuminance(r: number, g: number, b: number): number {
	const linearize = (channel: number) => {
		const c = channel / 255;
		return c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
	};
	return 0.2126 * linearize(r) + 0.7152 * linearize(g) + 0.0722 * linearize(b);
}

function contrastRatio(l1: number, l2: number): number {
	return (Math.max(l1, l2) + 0.05) / (Math.min(l1, l2) + 0.05);
}

const DARK_TEXT_LUM = relativeLuminance(0x12, 0x14, 0x1c);
const LIGHT_TEXT_LUM = 1;

export function deriveAccent(hex: string): DerivedAccent {
	const rgb = parseHex(hex) ?? parseHex(ACCENT_PRESETS.amber)!;
	const [r, g, b] = rgb;
	const accent = toHex(r, g, b);
	const lum = relativeLuminance(r, g, b);

	const onAccent: '#12141C' | '#FFFFFF' =
		contrastRatio(lum, DARK_TEXT_LUM) >= contrastRatio(lum, LIGHT_TEXT_LUM) ? '#12141C' : '#FFFFFF';

	// Mix toward white (for darker accents) or toward #12141C (for very light accents) for hover state.
	const mix = (target: [number, number, number], ratio: number): string =>
		toHex(
			r + (target[0] - r) * ratio,
			g + (target[1] - g) * ratio,
			b + (target[2] - b) * ratio
		);
	const accentHover = lum > 0.6 ? mix([0x12, 0x14, 0x1c], 0.14) : mix([255, 255, 255], 0.14);

	return {
		accent,
		accentHover,
		accentSoft: `rgba(${r}, ${g}, ${b}, 0.18)`,
		onAccent
	};
}

export function applyTheme(accentHex: string, fontSize: number) {
	if (typeof document === 'undefined') return;
	const derived = deriveAccent(accentHex);
	const clampedSize = Math.max(12, Math.min(18, Math.round(fontSize) || 14));
	const style = document.documentElement.style;
	style.setProperty('--accent', derived.accent);
	style.setProperty('--accent-hover', derived.accentHover);
	style.setProperty('--accent-soft', derived.accentSoft);
	style.setProperty('--on-accent', derived.onAccent);
	style.setProperty('--font-size', `${clampedSize}px`);
}
