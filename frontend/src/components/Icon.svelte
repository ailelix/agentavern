<script lang="ts">
	export type IconName =
		| 'cards'
		| 'models'
		| 'presets'
		| 'settings'
		| 'logout'
		| 'state'
		| 'memory'
		| 'lorebook'
		| 'skill'
		| 'usage'
		| 'chat-settings'
		| 'scripts'
		| 'copy'
		| 'edit'
		| 'delete'
		| 'branch'
		| 'polish'
		| 'fix'
		| 'regenerate'
		| 'details'
		| 'close'
		| 'back'
		| 'plus'
		| 'drag'
		| 'search'
		| 'import'
		| 'chevron-left'
		| 'chevron-right'
		| 'chevron-down'
		| 'chevron-up'
		| 'more'
		| 'menu'
		| 'send'
		| 'stop'
		| 'expand'
		| 'eye'
		| 'eye-off';

	interface Props {
		name: IconName;
		size?: number;
	}

	let { name, size = 18 }: Props = $props();
</script>

<svg
	width={size}
	height={size}
	viewBox="0 0 24 24"
	fill="none"
	stroke="currentColor"
	stroke-width="1.75"
	stroke-linecap="round"
	stroke-linejoin="round"
	aria-hidden="true"
>
	{#if name === 'cards'}
		<rect x="4" y="4" width="12" height="16" rx="2" />
		<path d="M16 7h2a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H9a2 2 0 0 1-2-2" />
		<circle cx="10" cy="10" r="2" />
		<path d="M7.5 16c.6-1.4 1.6-2 2.5-2s1.9.6 2.5 2" />
	{:else if name === 'models'}
		<rect x="7" y="7" width="10" height="10" rx="1.5" />
		<path d="M9 4v3M15 4v3M9 17v3M15 17v3M4 9h3M4 15h3M17 9h3M17 15h3" />
	{:else if name === 'presets'}
		<path d="M4 7h16M4 12h16M4 17h16" />
		<circle cx="9" cy="7" r="2" fill="var(--bg)" />
		<circle cx="15" cy="12" r="2" fill="var(--bg)" />
		<circle cx="10" cy="17" r="2" fill="var(--bg)" />
	{:else if name === 'settings'}
		<circle cx="12" cy="12" r="3" />
		<path
			d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9c.26.6.79 1 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z"
		/>
	{:else if name === 'logout'}
		<path d="M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4" />
		<polyline points="16 17 21 12 16 7" />
		<line x1="21" y1="12" x2="9" y2="12" />
	{:else if name === 'state'}
		<path d="M4 12h4l3-7 4 14 3-7h2" />
	{:else if name === 'memory'}
		<path d="M4 19.5A2.5 2.5 0 0 1 6.5 17H20" />
		<path d="M6.5 2H20v20H6.5A2.5 2.5 0 0 1 4 19.5v-15A2.5 2.5 0 0 1 6.5 2z" />
		<path d="M9 7h7M9 11h5" />
	{:else if name === 'lorebook'}
		<circle cx="12" cy="12" r="9" />
		<path d="M3 12h18" />
		<path d="M12 3a14 14 0 0 1 0 18a14 14 0 0 1 0-18z" />
	{:else if name === 'skill'}
		<path d="M12 20h9" />
		<path d="M16.5 3.5a2.1 2.1 0 0 1 3 3L8 18l-4 1 1-4L16.5 3.5z" />
		<path d="M14 6l3 3" />
	{:else if name === 'usage'}
		<path d="M5 20v-6" />
		<path d="M10 20V4" />
		<path d="M15 20v-9" />
		<path d="M20 20v-4" />
	{:else if name === 'chat-settings'}
		<path d="M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z" />
		<path d="M8 9h8M8 13h5" />
	{:else if name === 'scripts'}
		<polyline points="8 8 4 12 8 16" />
		<polyline points="16 8 20 12 16 16" />
		<line x1="13" y1="6" x2="11" y2="18" />
	{:else if name === 'copy'}
		<rect x="9" y="9" width="11" height="11" rx="2" />
		<path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1" />
	{:else if name === 'edit'}
		<path d="M12 20h9" />
		<path d="M16.5 3.5a2.1 2.1 0 0 1 3 3L7 19l-4 1 1-4z" />
	{:else if name === 'delete'}
		<polyline points="3 6 5 6 21 6" />
		<path d="M19 6l-1 14a2 2 0 0 1-2 2H8a2 2 0 0 1-2-2L5 6" />
		<path d="M10 11v6M14 11v6M9 6V4a1 1 0 0 1 1-1h4a1 1 0 0 1 1 1v2" />
	{:else if name === 'branch'}
		<circle cx="6" cy="6" r="2.5" />
		<circle cx="6" cy="18" r="2.5" />
		<circle cx="18" cy="9" r="2.5" />
		<path d="M6 8.5v7M8.5 17c4 0 9.5-1.5 9.5-5.5" />
	{:else if name === 'polish'}
		<path d="M12 3l1.8 4.2L18 9l-4.2 1.8L12 15l-1.8-4.2L6 9l4.2-1.8z" />
		<path d="M19 15l.9 2.1L22 18l-2.1.9L19 21l-.9-2.1L16 18l2.1-.9z" />
	{:else if name === 'fix'}
		<path d="M14.7 6.3a4 4 0 0 0-5.4 5.4l-5.3 5.3a1.5 1.5 0 0 0 2.1 2.1l5.3-5.3a4 4 0 0 0 5.4-5.4l-2.2 2.2-2.1-2.1z" />
	{:else if name === 'regenerate'}
		<polyline points="23 4 23 10 17 10" />
		<path d="M20.49 15a9 9 0 1 1-2.12-9.36L23 10" />
	{:else if name === 'details'}
		<circle cx="12" cy="12" r="9" />
		<line x1="12" y1="16" x2="12" y2="11" />
		<circle cx="12" cy="8" r="0.5" fill="currentColor" />
	{:else if name === 'close'}
		<line x1="18" y1="6" x2="6" y2="18" />
		<line x1="6" y1="6" x2="18" y2="18" />
	{:else if name === 'back'}
		<line x1="19" y1="12" x2="5" y2="12" />
		<polyline points="12 19 5 12 12 5" />
	{:else if name === 'plus'}
		<line x1="12" y1="5" x2="12" y2="19" />
		<line x1="5" y1="12" x2="19" y2="12" />
	{:else if name === 'drag'}
		<circle cx="9" cy="6" r="1" fill="currentColor" />
		<circle cx="15" cy="6" r="1" fill="currentColor" />
		<circle cx="9" cy="12" r="1" fill="currentColor" />
		<circle cx="15" cy="12" r="1" fill="currentColor" />
		<circle cx="9" cy="18" r="1" fill="currentColor" />
		<circle cx="15" cy="18" r="1" fill="currentColor" />
	{:else if name === 'search'}
		<circle cx="11" cy="11" r="7" />
		<line x1="21" y1="21" x2="16.65" y2="16.65" />
	{:else if name === 'import'}
		<path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4" />
		<polyline points="7 10 12 15 17 10" />
		<line x1="12" y1="15" x2="12" y2="3" />
	{:else if name === 'chevron-left'}
		<polyline points="15 18 9 12 15 6" />
	{:else if name === 'chevron-right'}
		<polyline points="9 18 15 12 9 6" />
	{:else if name === 'chevron-down'}
		<polyline points="6 9 12 15 18 9" />
	{:else if name === 'chevron-up'}
		<polyline points="18 15 12 9 6 15" />
	{:else if name === 'more'}
		<circle cx="6" cy="12" r="1" fill="currentColor" />
		<circle cx="12" cy="12" r="1" fill="currentColor" />
		<circle cx="18" cy="12" r="1" fill="currentColor" />
	{:else if name === 'menu'}
		<path d="M4 6h16M4 12h16M4 18h16" />
	{:else if name === 'send'}
		<path d="m22 2-7 20-4-9-9-4Z" />
		<path d="M22 2 11 13" />
	{:else if name === 'stop'}
		<rect x="6" y="6" width="12" height="12" rx="2" fill="currentColor" />
	{:else if name === 'expand'}
		<path d="M8 3H3v5M16 3h5v5M8 21H3v-5M16 21h5v-5" />
		<path d="m3 3 6 6M21 3l-6 6M3 21l6-6M21 21l-6-6" />
	{:else if name === 'eye'}
		<path d="M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7-10-7-10-7z" />
		<circle cx="12" cy="12" r="3" />
	{:else if name === 'eye-off'}
		<path d="M17.94 17.94A10.94 10.94 0 0 1 12 19c-6.5 0-10-7-10-7a18.45 18.45 0 0 1 5.06-5.94" />
		<path d="M9.9 4.24A9.12 9.12 0 0 1 12 4c6.5 0 10 7 10 7a18.5 18.5 0 0 1-2.16 3.19" />
		<path d="M14.12 14.12a3 3 0 1 1-4.24-4.24" />
		<line x1="2" y1="2" x2="22" y2="22" />
	{/if}
</svg>
