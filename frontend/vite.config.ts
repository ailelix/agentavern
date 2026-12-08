import { svelte } from '@sveltejs/vite-plugin-svelte';
import { defineConfig } from 'vite';

export default defineConfig({
	publicDir: 'public',
	plugins: [
		svelte({
			compilerOptions: {
				runes: true
			}
		})
	],
	build: {
		outDir: '../web/dist',
		emptyOutDir: true
	},
	server: {
		proxy: {
			'/api': 'http://127.0.0.1:28080'
		}
	}
});
