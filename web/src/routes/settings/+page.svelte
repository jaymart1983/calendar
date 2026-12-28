<script lang="ts">
  import { apiFetch, ConnectedAiPanel, ProfileSettingsPanel, ThemePicker } from '@mwap/ui';
  import { calendarStore } from '$lib/calendar.svelte';

  interface GoogleStatus {
    connected: boolean;
    redirect_uri?: string;
    integration?: {
      google_email: string;
      selected_calendar_id: string;
      selected_calendar_name: string;
      gmail_enabled: boolean;
      last_sync_at?: string;
      gmail_last_checked_at?: string;
      last_error?: string;
    };
  }

  interface GoogleCalOption {
    id: string;
    summary: string;
    primary: boolean;
    access_role: string;
  }

  interface ICSFeedItem {
    id: string;
    name: string;
    label: string;
    privacy_mode: 'busy_only' | 'full_title';
    push_to_google: boolean;
    enabled: boolean;
    last_fetched_at?: string;
    last_error?: string;
  }

  let googleStatus = $state<GoogleStatus | null>(null);
  let googleCalendars = $state<GoogleCalOption[]>([]);
  let selectedCalId = $state('');
  let gmailEnabled = $state(true);
  let googleMsg = $state('');
  let syncingAll = $state(false);

  let icsFeeds = $state<ICSFeedItem[]>([]);
  let newFeedName = $state('');
  let newFeedURL = $state('');
  let newFeedLabel = $state('Busy — Work');
  let newFeedPrivacy = $state<'busy_only' | 'full_title'>('busy_only');
  let newFeedPush = $state(true);
  let icsMsg = $state('');
  let busyFeedId = $state('');

  async function loadIntegrations() {
    if (!calendarStore.isHousehold) return;
    try {
      const gs = await apiFetch<GoogleStatus>('/api/integrations/google/status');
      googleStatus = gs;
      if (gs.connected && gs.integration) {
        selectedCalId = gs.integration.selected_calendar_id || 'primary';
        gmailEnabled = gs.integration.gmail_enabled;
        if (calendarStore.isAdmin) {
          try {
            const cals = await apiFetch<{ calendars: GoogleCalOption[] }>('/api/integrations/google/calendars');
            googleCalendars = cals.calendars || [];
          } catch {
            googleCalendars = [];
          }
        }
      }
    } catch {
      googleStatus = null;
    }
    try {
      const f = await apiFetch<{ feeds: ICSFeedItem[] }>('/api/integrations/ics-feeds');
      icsFeeds = f.feeds || [];
    } catch {
      icsFeeds = [];
    }
  }

  async function saveGoogleSelection() {
    googleMsg = '';
    const match = googleCalendars.find((c) => c.id === selectedCalId);
    try {
      await apiFetch('/api/integrations/google/select', {
        method: 'POST',
        body: JSON.stringify({
          calendar_id: selectedCalId,
          calendar_name: match?.summary || selectedCalId,
          gmail_enabled: gmailEnabled
        })
      });
      googleMsg = 'Saved Google Calendar & Gmail AI settings.';
      await loadIntegrations();
    } catch (err) {
      googleMsg = err instanceof Error ? err.message : 'Failed to save Google settings.';
    }
  }

  async function triggerFullSync() {
    if (syncingAll) return;
    syncingAll = true;
    googleMsg = '';
    try {
      await apiFetch('/api/integrations/google/sync', { method: 'POST' });
      googleMsg = 'Sync completed across Google Calendar, Gmail AI triage, and ICS feeds.';
      await loadIntegrations();
      await calendarStore.refresh();
    } catch (err) {
      googleMsg = err instanceof Error ? err.message : 'Sync failed.';
    } finally {
      syncingAll = false;
    }
  }

  async function disconnectGoogle() {
    await apiFetch('/api/integrations/google', { method: 'DELETE' });
    googleCalendars = [];
    googleMsg = 'Disconnected Google integration.';
    await loadIntegrations();
  }

  async function addICSFeed(e: SubmitEvent) {
    e.preventDefault();
    if (!newFeedName.trim() || !newFeedURL.trim()) return;
    icsMsg = '';
    try {
      const res = await apiFetch<{ feed: ICSFeedItem }>('/api/integrations/ics-feeds', {
        method: 'POST',
        body: JSON.stringify({
          name: newFeedName.trim(),
          url: newFeedURL.trim(),
          label: newFeedLabel.trim() || 'Busy — Work',
          privacy_mode: newFeedPrivacy,
          push_to_google: newFeedPush
        })
      });
      newFeedName = '';
      newFeedURL = '';
      icsMsg = `Added feed "${res.feed.name}" (URL encrypted at rest).`;
      await loadIntegrations();
    } catch (err) {
      icsMsg = err instanceof Error ? err.message : 'Failed to add ICS feed.';
    }
  }

  async function syncFeed(id: string) {
    busyFeedId = id;
    icsMsg = '';
    try {
      const res = await apiFetch<{ mirrored_events: number }>(`/api/integrations/ics-feeds/${encodeURIComponent(id)}/sync`, {
        method: 'POST'
      });
      icsMsg = `Synced feed: ${res.mirrored_events} busy block(s) mirrored.`;
      await loadIntegrations();
    } catch (err) {
      icsMsg = err instanceof Error ? err.message : 'ICS sync failed.';
    } finally {
      busyFeedId = '';
    }
  }

  async function toggleFeedPrivacy(feed: ICSFeedItem) {
    busyFeedId = feed.id;
    try {
      await apiFetch(`/api/integrations/ics-feeds/${encodeURIComponent(feed.id)}`, {
        method: 'PATCH',
        body: JSON.stringify({
          privacy_mode: feed.privacy_mode === 'busy_only' ? 'full_title' : 'busy_only'
        })
      });
      await loadIntegrations();
    } finally {
      busyFeedId = '';
    }
  }

  async function deleteFeed(id: string) {
    busyFeedId = id;
    try {
      await apiFetch(`/api/integrations/ics-feeds/${encodeURIComponent(id)}`, { method: 'DELETE' });
      await loadIntegrations();
    } finally {
      busyFeedId = '';
    }
  }

  $effect(() => {
    if (calendarStore.isHousehold) {
      void loadIntegrations();
    }
  });
</script>

<section class="cal-page">
  <header class="cal-header">
    <div>
      <h1 style="margin:0;">Settings</h1>
      <p style="margin:0.25rem 0 0;color:var(--text-muted);">
        Manage your profile, timezone, appearance, calendar sync integrations, and connected AI / MCP clients.
      </p>
    </div>
  </header>

  <section id="profile" class="mwap-card" style="padding:1.25rem;">
    <ProfileSettingsPanel
      user={calendarStore.me?.user ?? null}
      me={calendarStore.me}
      enabledFields={{ timezone: true, phone: true }}
      onUpdated={() => void calendarStore.refresh()}
    />
  </section>

  {#if calendarStore.isHousehold}
    <section id="integrations" class="mwap-card" style="padding:1.25rem;display:flex;flex-direction:column;gap:1.25rem;">
      <div>
        <h2 style="margin:0 0 0.35rem;font-size:1.15rem;">Google Calendar &amp; Gmail AI Schedule Monitor</h2>
        <p style="margin:0;color:var(--text-muted);font-size:0.9rem;">
          Bidirectional sync with your shared Google Calendar plus Gemini-powered Gmail schedule triage. Refresh tokens are AES-256-GCM encrypted in PostgreSQL.
        </p>
      </div>

      {#if googleMsg}
        <p style="margin:0;font-size:0.88rem;color:var(--accent);">{googleMsg}</p>
      {/if}

      {#if googleStatus?.connected && googleStatus.integration}
        <div class="integration-box">
          <div style="display:flex;justify-content:space-between;align-items:center;gap:0.75rem;flex-wrap:wrap;">
            <div>
              <strong>Connected:</strong> {googleStatus.integration.google_email}
              {#if googleStatus.integration.last_sync_at}
                <div style="font-size:0.8rem;color:var(--text-muted);">
                  Last sync: {new Date(googleStatus.integration.last_sync_at).toLocaleString()}
                </div>
              {/if}
            </div>
            <div style="display:flex;gap:0.5rem;flex-wrap:wrap;">
              <button type="button" class="mwap-btn mwap-btn-primary" disabled={syncingAll} onclick={triggerFullSync}>
                {syncingAll ? 'Syncing…' : 'Sync Now'}
              </button>
              {#if calendarStore.isAdmin}
                <button type="button" class="mwap-btn" style="color:var(--danger);" onclick={disconnectGoogle}>
                  Disconnect
                </button>
              {/if}
            </div>
          </div>

          {#if calendarStore.isAdmin}
            <div class="integration-controls">
              <label class="field">
                <span>Shared Google Calendar</span>
                <select class="mwap-input" bind:value={selectedCalId}>
                  {#if googleCalendars.length === 0}
                    <option value={selectedCalId}>{googleStatus.integration.selected_calendar_name || selectedCalId}</option>
                  {:else}
                    {#each googleCalendars as cal (cal.id)}
                      <option value={cal.id}>{cal.summary}{cal.primary ? ' (Primary)' : ''}</option>
                    {/each}
                  {/if}
                </select>
              </label>

              <label style="display:inline-flex;align-items:center;gap:0.5rem;font-size:0.9rem;">
                <input type="checkbox" bind:checked={gmailEnabled} />
                <span>Enable Gmail AI Schedule Monitor (populates AI Triage Inbox)</span>
              </label>

              <div>
                <button type="button" class="mwap-btn" onclick={saveGoogleSelection}>Save Google Sync Settings</button>
              </div>
            </div>
          {/if}
        </div>
      {:else if calendarStore.isAdmin}
        <div style="display:flex;flex-direction:column;gap:0.5rem;align-items:flex-start;">
          <a href="/api/integrations/google/start" class="mwap-btn mwap-btn-primary">
            Connect Google Calendar &amp; Gmail
          </a>
          {#if googleStatus?.redirect_uri}
            <span style="font-size:0.8rem;color:var(--text-muted);">
              Authorized redirect URI: <code>{googleStatus.redirect_uri}</code>
            </span>
          {/if}
        </div>
      {:else}
        <p style="margin:0;color:var(--text-muted);font-size:0.9rem;">
          Ask a household admin to connect the shared Google Calendar integration.
        </p>
      {/if}

      <hr style="border:0;border-top:1px solid var(--border);margin:0;" />

      <div style="display:flex;flex-direction:column;gap:0.75rem;">
        <div>
          <h2 style="margin:0 0 0.35rem;font-size:1.15rem;">M365 / External Published ICS Feeds</h2>
          <p style="margin:0;color:var(--text-muted);font-size:0.9rem;">
            Mirror work Busy/Free availability onto the household calendar, push busy-only blocks to Google Calendar, and block public booking slots. Feed URLs are encrypted at rest.
          </p>
        </div>

        {#if icsMsg}
          <p style="margin:0;font-size:0.88rem;color:var(--accent);">{icsMsg}</p>
        {/if}

        <form class="ics-form" onsubmit={addICSFeed}>
          <input class="mwap-input" required placeholder="Feed name (e.g. Work M365)" bind:value={newFeedName} />
          <input class="mwap-input" type="url" required placeholder="Published ICS URL (https://...)" bind:value={newFeedURL} />
          <input class="mwap-input" placeholder="Busy label (default: Busy — Work)" bind:value={newFeedLabel} />
          <select class="mwap-input" bind:value={newFeedPrivacy}>
            <option value="busy_only">Privacy: Busy Only (hide titles)</option>
            <option value="full_title">Privacy: Full Event Titles</option>
          </select>
          <label style="display:inline-flex;align-items:center;gap:0.45rem;font-size:0.88rem;">
            <input type="checkbox" bind:checked={newFeedPush} />
            <span>Push Busy blocks to shared Google Calendar</span>
          </label>
          <div>
            <button type="submit" class="mwap-btn mwap-btn-primary">Add ICS Feed</button>
          </div>
        </form>

        {#if icsFeeds.length > 0}
          <div style="display:flex;flex-direction:column;gap:0.5rem;">
            {#each icsFeeds as feed (feed.id)}
              <div class="integration-box" style="display:flex;justify-content:space-between;align-items:center;gap:0.75rem;flex-wrap:wrap;">
                <div>
                  <strong>{feed.name}</strong>
                  <span class="cal-badge" style="margin-left:0.4rem;">{feed.privacy_mode}</span>
                  <span class="cal-badge" style="margin-left:0.25rem;">Label: {feed.label}</span>
                  {#if feed.last_fetched_at}
                    <div style="font-size:0.78rem;color:var(--text-muted);">
                      Last fetched: {new Date(feed.last_fetched_at).toLocaleString()}
                    </div>
                  {/if}
                  {#if feed.last_error}
                    <div style="font-size:0.78rem;color:var(--danger);">Error: {feed.last_error}</div>
                  {/if}
                </div>
                <div style="display:flex;gap:0.4rem;flex-wrap:wrap;">
                  <button type="button" class="mwap-btn" disabled={busyFeedId === feed.id} onclick={() => syncFeed(feed.id)}>
                    Sync
                  </button>
                  <button type="button" class="mwap-btn" disabled={busyFeedId === feed.id} onclick={() => toggleFeedPrivacy(feed)}>
                    Switch to {feed.privacy_mode === 'busy_only' ? 'Full Title' : 'Busy Only'}
                  </button>
                  <button type="button" class="mwap-btn" style="color:var(--danger);" disabled={busyFeedId === feed.id} onclick={() => deleteFeed(feed.id)}>
                    Remove
                  </button>
                </div>
              </div>
            {/each}
          </div>
        {/if}
      </div>
    </section>
  {/if}

  <section id="account" class="mwap-card" style="padding:1.25rem;">
    <h2 style="margin:0 0 0.75rem;font-size:1.1rem;">Appearance</h2>
    <ThemePicker />
  </section>

  {#if calendarStore.isHousehold}
    <section id="mcp" class="mwap-card" style="padding:1.25rem;">
      <ConnectedAiPanel />
    </section>
  {/if}

  <section id="notifications" class="mwap-card" style="padding:1.25rem;">
    <h2 style="margin:0 0 0.5rem;font-size:1.1rem;">Notifications</h2>
    <p style="margin:0;color:var(--text-muted);">
      Booking confirmations, shift request updates, and AI triage notifications are delivered via the Calendar notification center and email when configured.
    </p>
  </section>
</section>

<style>
  .integration-box {
    border: 1px solid var(--border);
    border-radius: var(--r-md);
    padding: 0.9rem;
    background: var(--surface-2);
    display: flex;
    flex-direction: column;
    gap: 0.75rem;
  }
  .integration-controls,
  .ics-form {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 0.65rem;
    align-items: end;
  }
  .field {
    display: flex;
    flex-direction: column;
    gap: 0.3rem;
    font-size: 0.875rem;
    font-weight: 500;
  }
  @media (max-width: 720px) {
    .integration-controls,
    .ics-form {
      grid-template-columns: 1fr;
    }
  }
</style>
