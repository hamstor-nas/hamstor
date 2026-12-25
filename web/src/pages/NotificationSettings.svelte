<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script lang="ts">
  import { onMount } from 'svelte';
  import StatusIcon from '../components/StatusIcon.svelte';
  import { ApiError } from '../lib/api';
  import { messages, supportedLocales, t, type MessageKey } from '../lib/i18n.svelte';
  import { fetchSettings, saveSettings, sendTestMail, type NotificationSettings } from '../lib/notifications';
  import type { Level } from '../lib/pools';

  let form = $state<NotificationSettings | null>(null);
  let recipients = $state('');
  let password = $state('');
  let saved = $state(''); // the form as it is stored, to detect changes
  let loadFailed = $state(false);
  let busy = $state<'' | 'save' | 'test'>('');
  let problems = $state<Record<string, string>>({});
  let result = $state<{ level: Level; text: string; detail?: string } | null>(null);

  const snapshot = $derived(JSON.stringify([form, recipients, password]));
  const dirty = $derived(form !== null && snapshot !== saved);

  // The server the stored password belongs to; with another one it has to
  // be entered again.
  const server = (s: NotificationSettings) => JSON.stringify([s.host.toLowerCase(), s.port, s.security]);
  let savedServer = $state('');
  const passwordHint = $derived.by(() => {
    if (!form?.password_set) return '';
    return server(form) === savedServer ? t('notify.passwordSet') : t('notify.passwordAgain');
  });

  // The usual port of each kind of encryption; the port follows only while
  // it is one of them.
  const ports = { starttls: 587, smtps: 465, none: 25 };

  function show(s: NotificationSettings): void {
    form = s;
    recipients = s.recipients.join('\n');
    password = '';
    savedServer = server(s);
    saved = JSON.stringify([s, recipients, '']);
  }

  onMount(async () => {
    try {
      show(await fetchSettings());
    } catch {
      loadFailed = true;
    }
  });

  function securityChanged(): void {
    if (form && Object.values(ports).includes(form.port)) form.port = ports[form.security];
  }

  function problem(field: string): string | null {
    const code = problems[field];
    return code ? t(`notify.problem.${code}` as MessageKey) : null;
  }

  function failure(err: unknown): void {
    if (!(err instanceof ApiError)) {
      result = { level: 'critical', text: t('login.error.network') };
      return;
    }
    problems = err.fields ?? {};
    let text = t('notify.saveFailed');
    if (err.code === 'invalid_settings' || err.code === 'bad_request') text = t('notify.invalid');
    else if (err.code === 'settings_incomplete') text = t('notify.incomplete');
    else if (err.code === 'rate_limited') text = t('notify.rateLimited', { seconds: err.retryAfterSeconds ?? 10 });
    else if (err.code === 'test_failed') text = `${t('notify.testFailed')} ${t(`mail.error.${err.reason}` as MessageKey)}`;
    result = { level: 'critical', text, detail: err.detail };
  }

  async function save(event: SubmitEvent): Promise<void> {
    event.preventDefault();
    if (!form || busy) return;
    busy = 'save';
    problems = {};
    result = null;
    const next = { ...$state.snapshot(form), recipients: recipients.split(/[\s,;]+/).filter((r) => r !== '') };
    if (next.security === 'none') next.user = '';
    // Without a user there is no password: the server then removes it.
    const pw = next.user === '' ? '' : password === '' ? undefined : password;
    try {
      show(await saveSettings(next, pw));
      result = { level: 'good', text: t('notify.saved') };
    } catch (err) {
      failure(err);
    } finally {
      busy = '';
    }
  }

  async function test(): Promise<void> {
    if (busy) return;
    busy = 'test';
    problems = {};
    result = null;
    try {
      const r = await sendTestMail();
      result =
        r.rejected > 0
          ? { level: 'warning', text: t('notify.testPartly', { count: r.recipients, rejected: r.rejected }) }
          : { level: 'good', text: t('notify.testSent', { count: r.recipients }) };
    } catch (err) {
      failure(err);
    } finally {
      busy = '';
    }
  }
</script>

{#snippet note(field: string)}
  {#if problem(field)}<span class="problem" id="problem-{field}">{problem(field)}</span>{/if}
{/snippet}

<h1>{t('nav.settings')}</h1>
<h2>{t('notify.title')}</h2>
<p class="muted">{t('notify.intro')}</p>

{#if loadFailed}
  <p role="alert"><StatusIcon level="critical" /> {t('notify.loadFailed')}</p>
{:else if form === null}
  <p class="muted" aria-busy="true">{t('app.loading')}</p>
{:else}
  <form onsubmit={save} novalidate autocomplete="off">
    <label class="check">
      <input type="checkbox" bind:checked={form.enabled} />
      <span>{t('notify.enabled')}</span>
    </label>

    <fieldset>
      <legend>{t('notify.server')}</legend>
      <label>
        <span>{t('notify.host')}</span>
        <input bind:value={form.host} spellcheck="false" autocapitalize="none" aria-invalid={!!problem('host')} />
        {@render note('host')}
      </label>
      <label>
        <span>{t('notify.security')}</span>
        <select bind:value={form.security} onchange={securityChanged} aria-invalid={!!problem('security')}>
          <option value="starttls">{t('notify.security.starttls')}</option>
          <option value="smtps">{t('notify.security.smtps')}</option>
          <option value="none">{t('notify.security.none')}</option>
        </select>
        {@render note('security')}
      </label>
      <label>
        <span>{t('notify.port')}</span>
        <input type="number" min="1" max="65535" bind:value={form.port} aria-invalid={!!problem('port')} />
        {@render note('port')}
      </label>
      {#if form.security === 'none'}
        <p class="wide warn"><StatusIcon level="warning" /> {t('notify.noneWarning')}</p>
      {:else}
        <label>
          <span>{t('notify.user')}</span>
          <input
            bind:value={form.user}
            autocomplete="off"
            spellcheck="false"
            autocapitalize="none"
            aria-invalid={!!problem('user')}
          />
          {@render note('user')}
        </label>
        <label>
          <span>{t('notify.password')}</span>
          <input
            type="password"
            bind:value={password}
            autocomplete="new-password"
            placeholder={passwordHint}
            aria-invalid={!!problem('password')}
          />
          {@render note('password')}
        </label>
        <p class="wide muted">{t('notify.loginHint')}</p>
      {/if}
    </fieldset>

    <fieldset>
      <legend>{t('notify.mail')}</legend>
      <label>
        <span>{t('notify.from')}</span>
        <input type="email" bind:value={form.from} aria-invalid={!!problem('from')} />
        {@render note('from')}
      </label>
      <label>
        <span>{t('notify.language')}</span>
        <select bind:value={form.language}>
          {#each supportedLocales as code (code)}
            <option value={code}>{messages[code]['locale.name']}</option>
          {/each}
        </select>
      </label>
      <label class="wide">
        <span>{t('notify.recipients')}</span>
        <textarea rows="3" bind:value={recipients} spellcheck="false" aria-invalid={!!problem('recipients')}></textarea>
        {@render note('recipients')}
      </label>
    </fieldset>

    <fieldset>
      <legend>{t('notify.what')}</legend>
      <label class="check wide">
        <input type="checkbox" bind:checked={form.groups.pools} />
        <span>{t('notify.group.pools')}</span>
      </label>
      <label class="check wide">
        <input type="checkbox" bind:checked={form.groups.drives} />
        <span>{t('notify.group.drives')}</span>
      </label>
      <label class="check wide">
        <input type="checkbox" bind:checked={form.groups.smart_unreadable} />
        <span>{t('notify.group.smart_unreadable')}</span>
      </label>
      <label class="check wide">
        <input type="checkbox" bind:checked={form.groups.snapshots} />
        <span>{t('notify.group.snapshots')}</span>
      </label>
      <label class="check wide">
        <input type="checkbox" bind:checked={form.groups.memory} />
        <span>{t('notify.group.memory')}</span>
      </label>
      <label class="check wide">
        <input type="checkbox" bind:checked={form.include_usb} />
        <span>{t('notify.usb')}</span>
      </label>
      <p class="wide muted">{t('notify.whatHint')}</p>
      <label>
        <span>{t('notify.reminder')}</span>
        <input type="number" min="1" max="720" bind:value={form.reminder_hours} aria-invalid={!!problem('reminder_hours')} />
        {@render note('reminder_hours')}
      </label>
      <label>
        <span>{t('notify.interval')}</span>
        <input
          type="number"
          min="60"
          max="86400"
          bind:value={form.drive_check_interval_seconds}
          aria-invalid={!!problem('drive_check_interval_seconds')}
        />
        {@render note('drive_check_interval_seconds')}
      </label>
    </fieldset>

    {#if result}
      <div class="result {result.level}" role={result.level === 'good' ? 'status' : 'alert'}>
        <StatusIcon level={result.level} />
        <div>
          {result.text}
          {#if result.detail}<div class="detail">{result.detail}</div>{/if}
        </div>
      </div>
    {/if}

    <div class="buttons">
      <button type="submit" class="primary" disabled={busy !== ''}>
        {busy === 'save' ? t('notify.saving') : t('notify.save')}
      </button>
      <button type="button" class="secondary" onclick={test} disabled={busy !== '' || dirty}>
        {busy === 'test' ? t('notify.testing') : t('notify.test')}
      </button>
      {#if dirty}<span class="muted">{t('notify.saveFirst')}</span>{/if}
    </div>
  </form>
{/if}

<style>
  h2 {
    margin: 0 0 0.5rem;
    font-size: 1.1rem;
  }

  form {
    display: flex;
    flex-direction: column;
    gap: 1.25rem;
    max-width: 44rem;
  }

  fieldset {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(16rem, 1fr));
    align-items: start;
    gap: 0.9rem 1.25rem;
    margin: 0;
    padding: 1rem 1.25rem 1.25rem;
    border: 1px solid var(--border);
    border-radius: 8px;
    background: var(--surface);
  }

  legend {
    padding: 0 0.4rem;
    font-weight: 600;
  }

  label {
    display: flex;
    flex-direction: column;
    gap: 0.25rem;
  }

  .check {
    flex-direction: row;
    align-items: baseline;
    gap: 0.5rem;
  }

  .wide {
    grid-column: 1 / -1;
    margin: 0;
  }

  textarea {
    padding: 0.3rem 0.5rem;
    border: 1px solid var(--border);
    border-radius: 6px;
    background: var(--surface);
    color: var(--text);
    font: inherit;
    resize: vertical;
  }

  textarea:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 2px;
  }

  [aria-invalid='true'] {
    border-color: var(--status-critical);
  }

  .problem {
    color: var(--status-critical-text);
    font-size: 0.875rem;
  }

  .muted {
    color: var(--muted);
    font-size: 0.875rem;
  }

  .result {
    display: flex;
    gap: 0.6rem;
    align-items: flex-start;
    padding: 0.75rem 1rem;
    border: 1px solid var(--border);
    border-left: 4px solid var(--status-good);
    border-radius: 8px;
    background: var(--surface);
  }

  .result.warning {
    border-left-color: var(--status-warning);
  }

  .result.critical {
    border-left-color: var(--status-critical);
  }

  .detail {
    color: var(--muted);
    font-family: ui-monospace, monospace;
    font-size: 0.85em;
    overflow-wrap: anywhere;
  }

  .buttons {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.75rem;
  }

  .secondary {
    padding: 0.5rem 1rem;
    border: 1px solid var(--border);
    background: var(--surface);
    color: var(--text);
  }

  .secondary:disabled {
    cursor: not-allowed;
  }
</style>
