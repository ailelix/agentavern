<script lang="ts">
	import Icon, { type IconName } from './Icon.svelte';
	import { t } from '../i18n/index.ts';
	import { currentRoute } from '../router.svelte.ts';

	interface Props {
		showLogout?: boolean;
		onlogout?: () => void;
	}

	let { showLogout = false, onlogout }: Props = $props();

	const navItems: Array<{ id: string; href: string; icon: IconName; labelKey: string }> = [
		{ id: 'cards', href: '/', icon: 'cards', labelKey: 'nav.cards' },
		{ id: 'models', href: '/models', icon: 'models', labelKey: 'nav.models' },
		{ id: 'presets', href: '/presets', icon: 'presets', labelKey: 'nav.presets' },
		{ id: 'settings', href: '/settings', icon: 'settings', labelKey: 'nav.settings' }
	];

	function isActive(id: string): boolean {
		const r = currentRoute.name;
		if (id === 'cards') {
			return r === 'home' || r === 'character' || r === 'chat' || r === 'lorebook';
		}
		return r === id;
	}
</script>

<nav class="rail" aria-label={t('app.name')}>
	<a href="/" class="brand" title={t('app.name')}>
		<svg viewBox="0 0 512 512" width="24" height="24" aria-hidden="true">
			<g
				transform="translate(256 256) scale(1.06) translate(-256.5 -256)"
				fill="none"
				stroke="#FFFFFF"
				stroke-width="26"
				stroke-linecap="round"
				stroke-linejoin="round"
			>
				<path
					d="M168.0 322.0 C169.9 304.2 160.4 283.7 144.2 276.2 C128.0 268.6 106.4 275.6 94.9 294.9 C83.5 314.3 83.9 344.7 98.2 365.0 C112.5 385.3 139.9 393.2 162.1 380.4 C212.3 351.4 288.2 186.7 356.0 100.0 L340 412"
				/>
				<path
					d="M425.0 244.0 C400.0 262.0 336.8 312.0 273.0 312.0 C233.2 312.0 201.0 289.6 201.0 262.0 C201.0 234.4 233.2 212.0 273.0 212.0 C312.8 212.0 345.0 234.4 345.0 262.0 C345.0 280.0 338.0 295.0 320.1 303.9"
				/>
			</g>
		</svg>
	</a>

	<div class="items">
		{#each navItems as item (item.id)}
			{@const active = isActive(item.id)}
			<a
				href={item.href}
				class="rail-item"
				class:active
				title={t(item.labelKey)}
				aria-label={t(item.labelKey)}
				aria-current={active ? 'page' : undefined}
			>
				<Icon name={item.icon} size={19} />
				<span class="tip" role="tooltip">{t(item.labelKey)}</span>
			</a>
		{/each}
	</div>

	{#if showLogout && onlogout}
		<button
			type="button"
			class="rail-item logout"
			title={t('nav.logout')}
			aria-label={t('nav.logout')}
			onclick={onlogout}
		>
			<Icon name="logout" size={18} />
			<span class="tip" role="tooltip">{t('nav.logout')}</span>
		</button>
	{/if}
</nav>

<style>
	.rail {
		width: 44px;
		flex-shrink: 0;
		background: var(--bg);
		border-right: 1px solid var(--line);
		display: flex;
		flex-direction: column;
		align-items: center;
		padding: 10px 0;
		gap: 12px;
		position: relative;
		z-index: 30;
	}

	.brand {
		display: flex;
		align-items: center;
		justify-content: center;
		width: 32px;
		height: 32px;
		border-radius: var(--radius);
	}

	.items {
		display: flex;
		flex-direction: column;
		align-items: center;
		gap: 6px;
		flex: 1;
	}

	.rail-item {
		position: relative;
		width: 32px;
		height: 32px;
		display: flex;
		align-items: center;
		justify-content: center;
		border-radius: var(--radius);
		color: var(--muted);
		border: 1px solid transparent;
		padding: 0;
	}

	.rail-item:hover {
		color: var(--text);
		background: var(--surface);
		border-color: var(--line);
	}

	.rail-item.active {
		color: var(--accent);
		background: var(--accent-soft);
		border-color: var(--accent);
	}

	.tip {
		position: absolute;
		left: 42px;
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
		z-index: 50;
	}

	.rail-item:hover .tip,
	.rail-item:focus-visible .tip {
		opacity: 1;
	}

	@media (max-width: 767px) {
		.rail {
			display: none;
		}
	}
</style>
