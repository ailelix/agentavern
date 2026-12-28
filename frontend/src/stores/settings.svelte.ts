import { api } from '../lib/api.ts';
import type { Appearance, AppearanceStats, Settings } from '../lib/types.ts';
import { applyTheme } from '../theme.ts';

/** Max width of the chat column in px; 0 = fill the available width. */
export const CHAT_WIDTHS = [720, 900, 1200, 0];

export const DEFAULT_APPEARANCE: Appearance = {
	accent: '#D9A25B',
	fontSize: 14,
	avatarShape: 'circle',
	processDisplay: 'compact',
	chatWidth: 900,
	wallpaper: '',
	messageOpacity: 85,
	stats: {
		profile: false,
		chars: true,
		duration: false,
		timestamp: false,
		floor: false,
		ttft: false,
		tps: false,
		cacheRate: true,
		cost: false
	}
};

export const appearance: Appearance = $state({
	...DEFAULT_APPEARANCE,
	stats: { ...DEFAULT_APPEARANCE.stats }
});

export const settingsStore: {
	loaded: boolean;
	data: Settings;
} = $state({
	loaded: false,
	data: {
		default_profile_id: null,
		background_provider_id: null,
		background_model: '',
		memory_update_mode: 'compaction',
		memory_compact_ratio: 60,
		memory_keep_ratio: 45,
		render_depth: 5,
		appearance: {},
		user_profile_enabled: false,
		user_profile_batch: 20,
		web_search_enabled: false,
		wiki_sites: [],
		web_contact: ''
	}
});

function mergeAppearance(raw?: Partial<Appearance> | null): Appearance {
	const src = raw ?? {};
	const stats: AppearanceStats = {
		...DEFAULT_APPEARANCE.stats,
		...(src.stats ?? {})
	};
	return {
		accent: typeof src.accent === 'string' && src.accent ? src.accent : DEFAULT_APPEARANCE.accent,
		fontSize:
			typeof src.fontSize === 'number' && Number.isFinite(src.fontSize)
				? Math.max(12, Math.min(18, src.fontSize))
				: DEFAULT_APPEARANCE.fontSize,
		avatarShape:
			src.avatarShape === 'circle' || src.avatarShape === 'square' || src.avatarShape === 'hidden'
				? src.avatarShape
				: DEFAULT_APPEARANCE.avatarShape,
		processDisplay:
			src.processDisplay === 'compact' || src.processDisplay === 'detailed'
				? src.processDisplay
				: DEFAULT_APPEARANCE.processDisplay,
		chatWidth:
			typeof src.chatWidth === 'number' && CHAT_WIDTHS.includes(src.chatWidth)
				? src.chatWidth
				: DEFAULT_APPEARANCE.chatWidth,
		wallpaper: typeof src.wallpaper === 'string' ? src.wallpaper : DEFAULT_APPEARANCE.wallpaper,
		messageOpacity:
			typeof src.messageOpacity === 'number' && Number.isFinite(src.messageOpacity)
				? Math.max(0, Math.min(100, Math.round(src.messageOpacity)))
				: DEFAULT_APPEARANCE.messageOpacity,
		stats
	};
}

function syncAppearanceState(next: Appearance) {
	appearance.accent = next.accent;
	appearance.fontSize = next.fontSize;
	appearance.avatarShape = next.avatarShape;
	appearance.processDisplay = next.processDisplay;
	appearance.chatWidth = next.chatWidth;
	appearance.wallpaper = next.wallpaper;
	appearance.messageOpacity = next.messageOpacity;
	appearance.stats.profile = next.stats.profile;
	appearance.stats.chars = next.stats.chars;
	appearance.stats.duration = next.stats.duration;
	appearance.stats.timestamp = next.stats.timestamp;
	appearance.stats.floor = next.stats.floor;
	appearance.stats.ttft = next.stats.ttft;
	appearance.stats.tps = next.stats.tps;
	appearance.stats.cacheRate = next.stats.cacheRate;
	appearance.stats.cost = next.stats.cost;
	applyTheme(next.accent, next.fontSize);
}

export async function loadSettings(): Promise<Settings> {
	const res = await api.getSettings();
	settingsStore.data = res;
	settingsStore.loaded = true;
	const merged = mergeAppearance(res.appearance);
	syncAppearanceState(merged);
	return res;
}

let saveTimer: ReturnType<typeof setTimeout> | null = null;

export interface AppearancePatch {
	accent?: string;
	fontSize?: number;
	avatarShape?: Appearance['avatarShape'];
	processDisplay?: Appearance['processDisplay'];
	chatWidth?: number;
	wallpaper?: string;
	messageOpacity?: number;
	stats?: Partial<AppearanceStats>;
}

export function saveAppearance(patch: AppearancePatch) {
	const next = mergeAppearance({
		accent: patch.accent ?? appearance.accent,
		fontSize: patch.fontSize ?? appearance.fontSize,
		avatarShape: patch.avatarShape ?? appearance.avatarShape,
		processDisplay: patch.processDisplay ?? appearance.processDisplay,
		chatWidth: patch.chatWidth ?? appearance.chatWidth,
		wallpaper: patch.wallpaper ?? appearance.wallpaper,
		messageOpacity: patch.messageOpacity ?? appearance.messageOpacity,
		stats: {
			...appearance.stats,
			...(patch.stats ?? {})
		}
	});
	syncAppearanceState(next);

	if (saveTimer !== null) {
		clearTimeout(saveTimer);
	}
	saveTimer = setTimeout(() => {
		saveTimer = null;
		const snapshot: Appearance = {
			accent: appearance.accent,
			fontSize: appearance.fontSize,
			avatarShape: appearance.avatarShape,
			processDisplay: appearance.processDisplay,
			chatWidth: appearance.chatWidth,
			wallpaper: appearance.wallpaper,
			messageOpacity: appearance.messageOpacity,
			stats: { ...appearance.stats }
		};
		void api.putSettings({ appearance: snapshot }).then((updated) => {
			settingsStore.data = updated;
		});
	}, 500);
}

export function wallpaperUrl(path: string): string {
	return path ? `/api/assets/${path}` : '';
}
