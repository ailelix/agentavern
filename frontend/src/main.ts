import { mount } from 'svelte';
import './app.css';
import App from './App.svelte';
import { applyTheme } from './theme.ts';
import { installLinkInterceptor } from './router.svelte.ts';
import { initSafeMode } from './stores/safeMode.svelte.ts';

applyTheme('#D9A25B', 14);
initSafeMode();
installLinkInterceptor();

const app = mount(App, {
	target: document.getElementById('app')!
});

export default app;
