<script lang="ts">
	import Icon, { type IconName } from '../../components/Icon.svelte';
	import { t } from '../../i18n/index.ts';

	export type ChatToolPanel = 'state' | 'memory' | 'settings' | 'scripts';

	interface Props {
		activePanel: ChatToolPanel | null;
		showScripts: boolean;
		ontoggle: (panel: ChatToolPanel) => void;
	}

	let { activePanel, showScripts, ontoggle }: Props = $props();

	let tools = $derived.by(() => {
		const list: Array<{ id: ChatToolPanel; icon: IconName; labelKey: string }> = [
			{ id: 'state', icon: 'state', labelKey: 'chat.toolState' },
			{ id: 'memory', icon: 'memory', labelKey: 'chat.toolMemory' },
			{ id: 'settings', icon: 'chat-settings', labelKey: 'chat.toolSettings' }
		];
		if (showScripts) {
			list.push({ id: 'scripts', icon: 'scripts', labelKey: 'chat.toolScripts' });
		}
		return list;
	});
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
		width: 40px;
		flex-shrink: 0;
		border-left: 1px solid var(--line);
		background: var(--bg);
		display: flex;
		flex-direction: column;
		align-items: center;
		padding: 10px 0;
		gap: 8px;
		z-index: 26;
	}

	.tool-btn {
		position: relative;
		width: 30px;
		height: 30px;
		padding: 0;
		border: 1px solid transparent;
		border-radius: var(--radius);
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
		right: 38px;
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
			width: 100%;
			height: 38px;
			flex-direction: row;
			justify-content: space-around;
			padding: 0 8px;
			border-left: none;
			border-bottom: 1px solid var(--line);
		}

		.tip {
			display: none;
		}
	}
</style>
