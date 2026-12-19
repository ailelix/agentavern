<script module lang="ts">
	import type { IconName } from '../../components/Icon.svelte';

	export type ChatToolPanel =
		| 'state'
		| 'memory'
		| 'lorebook'
		| 'skills'
		| 'usage'
		| 'settings'
		| 'scripts';

	export function chatTools(
		showScripts: boolean,
		showState: boolean
	): Array<{ id: ChatToolPanel; icon: IconName; labelKey: string }> {
		const list: Array<{ id: ChatToolPanel; icon: IconName; labelKey: string }> = [];
		// Only MVU cards (or ones whose scripts wrote state) have a state schema to show.
		if (showState) {
			list.push({ id: 'state', icon: 'state', labelKey: 'chat.toolState' });
		}
		list.push(
			{ id: 'memory', icon: 'memory', labelKey: 'chat.toolMemory' },
			{ id: 'lorebook', icon: 'lorebook', labelKey: 'chat.toolLorebook' },
			{ id: 'skills', icon: 'skill', labelKey: 'chat.toolSkills' },
			{ id: 'usage', icon: 'usage', labelKey: 'chat.toolUsage' },
			{ id: 'settings', icon: 'chat-settings', labelKey: 'chat.toolSettings' }
		);
		if (showScripts) {
			list.push({ id: 'scripts', icon: 'scripts', labelKey: 'chat.toolScripts' });
		}
		return list;
	}
</script>

<script lang="ts">
	import Icon from '../../components/Icon.svelte';
	import { t } from '../../i18n/index.ts';

	interface Props {
		activePanel: ChatToolPanel | null;
		showScripts: boolean;
		showState: boolean;
		ontoggle: (panel: ChatToolPanel) => void;
	}

	let { activePanel, showScripts, showState, ontoggle }: Props = $props();
	let tools = $derived(chatTools(showScripts, showState));
</script>

<div class="tool-rail" role="toolbar" aria-label={t('chat.toolSettings')}>
	{#each tools as item (item.id)}
		{@const active = activePanel === item.id}
		<button
			type="button"
			class="tool-btn"
			class:active
			title={t(item.labelKey)}
			aria-label={t(item.labelKey)}
			aria-pressed={active}
			onclick={() => ontoggle(item.id)}
		>
			<Icon name={item.icon} size={18} />
			<span class="tip" role="tooltip">{t(item.labelKey)}</span>
		</button>
	{/each}
</div>

<style>
	.tool-rail {
		position: absolute;
		right: 12px;
		top: 50%;
		transform: translateY(-50%);
		width: 44px;
		display: flex;
		flex-direction: column;
		align-items: center;
		padding: 4px 0;
		gap: 4px;
		border-radius: var(--radius-pill);
		background: var(--surface-float);
		box-shadow: var(--shadow-float);
		z-index: 26;
	}

	.tool-btn {
		position: relative;
		width: 36px;
		height: 36px;
		padding: 0;
		border: 1px solid transparent;
		border-radius: var(--radius-pill);
		color: var(--muted);
	}

	.tool-btn:hover {
		color: var(--text);
		background: var(--surface);
		border-color: var(--line);
	}

	.tool-btn.active {
		color: var(--accent);
		background: var(--accent-soft);
		border-color: var(--accent);
	}

	.tip {
		position: absolute;
		right: 42px;
		top: 50%;
		transform: translateY(-50%);
		background: var(--surface-2);
		color: var(--text);
		border: 1px solid var(--line);
		border-radius: var(--radius);
		padding: 2px 8px;
		font-size: 12px;
		white-space: nowrap;
		pointer-events: none;
		opacity: 0;
		z-index: 40;
	}

	.tool-btn:hover .tip {
		opacity: 1;
	}

	@media (max-width: 767px) {
		.tool-rail {
			display: none;
		}

		.tip {
			display: none;
		}
	}
</style>
