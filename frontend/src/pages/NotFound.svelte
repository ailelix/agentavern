<script lang="ts">
	import EmptyState from '../components/EmptyState.svelte';
	import { t } from '../i18n/index.ts';
</script>

<div class="not-found">
	<EmptyState
		title={t('notFound.title')}
		description={t('notFound.desc')}
		actionLabel={t('notFound.backHome')}
		actionHref="/"
	/>
</div>

<style>
	.not-found {
		max-width: 480px;
		margin: 48px auto;
		padding: 0 16px;
	}
</style>
