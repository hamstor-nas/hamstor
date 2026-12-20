// SPDX-License-Identifier: AGPL-3.0-only
import { defineConfig } from 'vite';
import { svelte } from '@sveltejs/vite-plugin-svelte';

export default defineConfig({
  plugins: [svelte()],
  build: {
    outDir: 'dist',
    emptyOutDir: true,
  },
  server: {
    // "npm run dev": forward API calls to a locally running backend
    // ("make run"), which uses a self-signed certificate.
    proxy: {
      '/api': { target: 'https://localhost:8443', secure: false },
    },
  },
});
