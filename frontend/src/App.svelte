<script lang="ts">
	import { currentRoute, navigate } from './router.svelte.ts';
	import { t } from './i18n/index.ts';
</script>

<main class="placeholder">
	<h1>{t('app.name')}</h1>
	<p class="muted">{currentRoute.name} {JSON.stringify(currentRoute.params)}</p>
	{#if currentRoute.name === 'notFound'}
		<p>{t('notFound.title')}</p>
		<button type="button" onclick={() => navigate('/')}>{t('notFound.backHome')}</button>
	{/if}
</main>

<style>
	.placeholder {
		padding: 24px;
	}
</style>
