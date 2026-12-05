<script lang="ts">
	let status = $state('checking…');

	$effect(() => {
		fetch('/api/health')
			.then((r) => r.json())
			.then((d: { status: string; version: string }) => (status = `${d.status} (${d.version})`))
			.catch(() => (status = 'backend unreachable'));
	});
</script>

<h1>AgenTavern</h1>
<p>Backend: {status}</p>
