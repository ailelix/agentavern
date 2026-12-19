export type AudioType = 'bgm' | 'ambient';
export type AudioMode = 'repeat' | 'random' | 'single' | 'stop';

export interface AudioItem {
	title: string;
	url: string;
}

export interface AudioInput {
	title?: string;
	url: string;
}

export interface AudioSettings {
	enabled: boolean;
	volume: number;
	mode: AudioMode;
}

export interface AudioElementLike {
	src: string;
	volume: number;
	loop: boolean;
	paused: boolean;
	currentTime: number;
	play: () => Promise<void> | void;
	pause: () => void;
	addEventListener?: (type: string, listener: () => void) => void;
	removeEventListener?: (type: string, listener: () => void) => void;
}

export type AudioFactory = () => AudioElementLike;

export interface AudioManager {
	playAudio: (type: AudioType, audio?: AudioInput) => void;
	pauseAudio: (type: AudioType) => void;
	getAudioList: (type: AudioType) => AudioItem[];
	replaceAudioList: (type: AudioType, list: AudioInput[]) => void;
	appendAudioList: (type: AudioType, list: AudioInput[]) => void;
	getAudioSettings: (type: AudioType) => AudioSettings;
	setAudioSettings: (type: AudioType, settings: Partial<AudioSettings>) => void;
	getCurrentAudio: (type: AudioType) => AudioItem | null;
}

interface ChannelState {
	list: AudioItem[];
	current: AudioItem | null;
	settings: AudioSettings;
	element: AudioElementLike | null;
}

const VALID_MODES = new Set<AudioMode>(['repeat', 'random', 'single', 'stop']);

function clampVolume(volume: number): number {
	if (!Number.isFinite(volume)) return 100;
	if (volume < 0) return 0;
	if (volume > 100) return 100;
	return volume;
}

function deriveTitle(url: string): string {
	const clean = url.split(/[?#]/, 1)[0] ?? '';
	const segments = clean.split('/').filter(Boolean);
	return segments.length > 0 ? segments[segments.length - 1] : url;
}

function normalizeAudio(input: AudioInput): AudioItem {
	const url = String(input.url);
	const title =
		typeof input.title === 'string' && input.title.trim().length > 0
			? input.title
			: deriveTitle(url);
	return { title, url };
}

function normalizeList(list: AudioInput[]): AudioItem[] {
	if (!Array.isArray(list)) return [];
	return list
		.filter((item): item is AudioInput => Boolean(item && typeof item.url === 'string'))
		.map(normalizeAudio);
}

function defaultAudioFactory(): AudioElementLike | null {
	if (typeof Audio === 'function') {
		return new Audio() as unknown as AudioElementLike;
	}
	return null;
}

function createChannelState(): ChannelState {
	return {
		list: [],
		current: null,
		settings: {
			enabled: true,
			volume: 100,
			mode: 'repeat'
		},
		element: null
	};
}

export function createAudioManager(audioFactory?: AudioFactory): AudioManager {
	const channels: Record<AudioType, ChannelState> = {
		bgm: createChannelState(),
		ambient: createChannelState()
	};

	const getChannel = (type: AudioType): ChannelState =>
		type === 'ambient' ? channels.ambient : channels.bgm;

	const syncElement = (state: ChannelState): void => {
		const el = state.element;
		if (!el) return;
		el.volume = clampVolume(state.settings.volume) / 100;
		el.loop = state.settings.mode === 'single';
		if (!state.settings.enabled) {
			el.pause();
		}
	};

	const ensureElement = (type: AudioType, state: ChannelState): AudioElementLike | null => {
		if (state.element) return state.element;
		const el = audioFactory ? audioFactory() : defaultAudioFactory();
		if (!el) return null;
		state.element = el;
		syncElement(state);
		el.addEventListener?.('ended', () => {
			handleEnded(type);
		});
		return el;
	};

	const startPlayback = (type: AudioType, state: ChannelState, track: AudioItem): void => {
		state.current = { ...track };
		const el = ensureElement(type, state);
		if (!el) return;
		if (el.src !== track.url) {
			el.src = track.url;
		}
		syncElement(state);
		if (!state.settings.enabled) {
			return;
		}
		try {
			const result = el.play();
			if (result && typeof result.catch === 'function') {
				void result.catch(() => {
					// Ignore autoplay rejections or aborted play promises.
				});
			}
		} catch {
			// Ignore synchronous playback errors.
		}
	};

	const pickNextTrack = (state: ChannelState): AudioItem | null => {
		const { list, current, settings } = state;
		if (list.length === 0) return null;
		if (settings.mode === 'stop') return null;
		if (settings.mode === 'single') return current ?? list[0];
		const currentIdx = current ? list.findIndex((item) => item.url === current.url) : -1;
		if (settings.mode === 'random') {
			if (list.length === 1) return list[0];
			let nextIdx = Math.floor(Math.random() * list.length);
			if (nextIdx === currentIdx) {
				nextIdx = (currentIdx + 1) % list.length;
			}
			return list[nextIdx];
		}
		// repeat
		return list[(currentIdx + 1) % list.length];
	};

	const handleEnded = (type: AudioType): void => {
		const state = getChannel(type);
		if (!state.settings.enabled) return;
		const next = pickNextTrack(state);
		if (!next) {
			state.element?.pause();
			return;
		}
		startPlayback(type, state, next);
	};

	const playAudio = (type: AudioType, audio?: AudioInput): void => {
		const state = getChannel(type);
		if (audio && typeof audio.url === 'string') {
			startPlayback(type, state, normalizeAudio(audio));
			return;
		}
		if (state.current) {
			startPlayback(type, state, state.current);
			return;
		}
		if (state.list.length > 0) {
			const initial =
				state.settings.mode === 'random'
					? state.list[Math.floor(Math.random() * state.list.length)]
					: state.list[0];
			startPlayback(type, state, initial);
		}
	};

	const pauseAudio = (type: AudioType): void => {
		const state = getChannel(type);
		state.element?.pause();
	};

	const getAudioList = (type: AudioType): AudioItem[] => {
		return getChannel(type).list.map((item) => ({ ...item }));
	};

	const replaceAudioList = (type: AudioType, list: AudioInput[]): void => {
		getChannel(type).list = normalizeList(list);
	};

	const appendAudioList = (type: AudioType, list: AudioInput[]): void => {
		const state = getChannel(type);
		state.list.push(...normalizeList(list));
	};

	const getAudioSettings = (type: AudioType): AudioSettings => {
		return { ...getChannel(type).settings };
	};

	const setAudioSettings = (type: AudioType, settings: Partial<AudioSettings>): void => {
		if (!settings || typeof settings !== 'object') return;
		const state = getChannel(type);
		if (typeof settings.enabled === 'boolean') {
			state.settings.enabled = settings.enabled;
		}
		if (typeof settings.volume === 'number' && Number.isFinite(settings.volume)) {
			state.settings.volume = clampVolume(settings.volume);
		}
		if (settings.mode && VALID_MODES.has(settings.mode)) {
			state.settings.mode = settings.mode;
		}
		syncElement(state);
	};

	const getCurrentAudio = (type: AudioType): AudioItem | null => {
		const current = getChannel(type).current;
		return current ? { ...current } : null;
	};

	return {
		playAudio,
		pauseAudio,
		getAudioList,
		replaceAudioList,
		appendAudioList,
		getAudioSettings,
		setAudioSettings,
		getCurrentAudio
	};
}
