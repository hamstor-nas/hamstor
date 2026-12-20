// SPDX-License-Identifier: AGPL-3.0-only
import { mount } from 'svelte';
import './app.css';
// Applies the stored color scheme before the first render.
import './lib/theme.svelte';
import App from './App.svelte';

const target = document.getElementById('app');
if (!target) {
  throw new Error('mount point #app missing in index.html');
}

export default mount(App, { target });
