<script lang="ts">
	import Icon, { type IconName } from './Icon.svelte';
	import { t } from '../i18n/index.ts';
	import { cardsNavHref, isNavActive } from '../lib/navMemory.ts';
	import { currentRoute } from '../router.svelte.ts';

	const navItems: Array<{ id: string; href: string; icon: IconName; labelKey: string }> = [
		{ id: 'cards', href: '/', icon: 'cards', labelKey: 'nav.cards' },
		{ id: 'models', href: '/models', icon: 'models', labelKey: 'nav.models' },
		{ id: 'presets', href: '/presets', icon: 'presets', labelKey: 'nav.presets' },
		{ id: 'settings', href: '/settings', icon: 'settings', labelKey: 'nav.settings' }
	];
</script>

{#if currentRoute.name !== 'chat'}
	<nav class="bottom-nav" aria-label={t('app.name')}>
		{#each navItems as item (item.id)}
			{@const active = isNavActive(item.id, currentRoute.name)}
			{@const href = item.id === 'cards' ? cardsNavHref(currentRoute.name) : item.href}
			<a
				{href}
				class="bottom-item"
				class:active
				aria-current={active ? 'page' : undefined}
			>
				<Icon name={item.icon} size={18} />
				<span>{t(item.labelKey)}</span>
			</a>
		{/each}
	</nav>
{/if}

<style>
	.bottom-nav {
		display: none;
	}

	@media (max-width: 767px) {
		.bottom-nav {
			display: flex;
			align-items: center;
			justify-content: space-around;
			height: 52px;
			flex-shrink: 0;
			background: var(--bg);
			border-top: 1px solid var(--line);
			z-index: 30;
		}

		.bottom-item {
			flex: 1;
			height: 100%;
			display: flex;
			flex-direction: column;
			align-items: center;
			justify-content: center;
			gap: 2px;
			color: var(--muted);
			font-size: 11px;
		}

		.bottom-item:hover {
			color: var(--text);
		}

		.bottom-item.active {
			color: var(--accent);
		}
	}
</style>
