<script lang="ts">
	import { onMount } from 'svelte';
	import BottomNav from './components/BottomNav.svelte';
	import Rail from './components/Rail.svelte';
	import Toasts from './components/Toasts.svelte';
	import { t } from './i18n/index.ts';
	import { api } from './lib/api.ts';
	import { isCardsSection, rememberCardsPath } from './lib/navMemory.ts';
	import Character from './pages/Character.svelte';
	import Chat from './pages/Chat.svelte';
	import Home from './pages/Home.svelte';
	import Login from './pages/Login.svelte';
	import Lorebook from './pages/Lorebook.svelte';
	import Models from './pages/Models.svelte';
	import NotFound from './pages/NotFound.svelte';
	import Presets from './pages/Presets.svelte';
	import Settings from './pages/Settings.svelte';
	import { currentRoute, navigate } from './router.svelte.ts';
	import { loadSettings } from './stores/settings.svelte.ts';

	let authEnabled = $state(false);
	let authenticated = $state(true);

	async function refreshAuthAndSettings() {
		try {
			const st = await api.authStatus();
			authEnabled = st.enabled;
			authenticated = st.authenticated;
			if (st.enabled && !st.authenticated) {
				if (currentRoute.name !== 'login') {
					navigate('/login', { replace: true });
				}
				return;
			}
			await loadSettings();
		} catch {
			// ignore transient startup errors
		}
	}

	onMount(() => {
		void refreshAuthAndSettings();
	});

	$effect(() => {
		const name = currentRoute.name;
		void currentRoute.params.id;
		if (typeof window !== 'undefined' && isCardsSection(name)) {
			rememberCardsPath(window.location.pathname);
		}
	});

	async function handleLogout() {
		await api.logout();
		authenticated = false;
		navigate('/login', { replace: true });
	}
</script>

{#if currentRoute.name === 'login'}
	<Login onauthenticated={() => void refreshAuthAndSettings()} />
{:else}
	<div class="shell">
		<Rail showLogout={authEnabled && authenticated} onlogout={handleLogout} />
		<main class="main" class:chat-mode={currentRoute.name === 'chat'}>
			{#if currentRoute.name === 'notFound'}
				<NotFound />
			{:else if currentRoute.name === 'home'}
				<Home />
			{:else if currentRoute.name === 'lorebook'}
				<Lorebook id={Number(currentRoute.params.id)} />
			{:else if currentRoute.name === 'character'}
				<Character id={Number(currentRoute.params.id)} />
			{:else if currentRoute.name === 'chat'}
				<Chat id={Number(currentRoute.params.id)} />
			{:else if currentRoute.name === 'models'}
				<Models />
			{:else if currentRoute.name === 'presets'}
				<Presets />
			{:else if currentRoute.name === 'settings'}
				<Settings onlogout={handleLogout} />
			{:else}
				<div class="wip">
					<h2>{t('nav.cards')}</h2>
					<p class="muted">{currentRoute.name} {JSON.stringify(currentRoute.params)}</p>
					<p class="muted">{t('placeholder.wip')}</p>
				</div>
			{/if}
		</main>
		<BottomNav />
	</div>
{/if}

<Toasts />

<style>
	.shell {
		display: flex;
		/* 100vh ignores the mobile address bar and pushes the bottom nav off screen. */
		height: 100dvh;
		width: 100%;
		overflow: hidden;
	}

	.main {
		flex: 1;
		min-width: 0;
		min-height: 0;
		overflow-y: auto;
		padding: 20px 24px;
	}

	.main.chat-mode {
		padding: 0;
		overflow: hidden;
		display: flex;
		flex-direction: column;
	}

	.wip {
		max-width: 640px;
	}

	@media (max-width: 767px) {
		.shell {
			flex-direction: column;
		}

		.main {
			padding: 14px 14px 20px;
		}

		.main.chat-mode {
			padding: 0;
		}
	}
</style>
