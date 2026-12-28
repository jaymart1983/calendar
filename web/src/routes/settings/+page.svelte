<script lang="ts">
  import { apiFetch, ConnectedAiPanel, ProfileSettingsPanel, ThemePicker } from '@mwap/ui';
  import { ACCESS_LABELS, calendarStore, type MainCalendarAccess } from '$lib/calendar.svelte';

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

  interface BookingLinkItem {
    id: string;
    slug: string;
    title: string;
    duration_minutes: number;
    buffer_minutes: number;
    horizon_days: number;
    requires_approval: boolean;
    active: boolean;
  }

  interface CollaboratorItem {
    user_id: string;
    email: string;
    display_name: string;
    main_calendar_access: MainCalendarAccess;
    color: string;
    timezone: string;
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

  // Booking links state
  let bookingLinks = $state<BookingLinkItem[]>([]);
  let newLinkSlug = $state('');
  let newLinkTitle = $state('');
  let newLinkDuration = $state(30);
  let newLinkBuffer = $state(15);
  let newLinkHorizon = $state(14);
  let newLinkApproval = $state(false);
  let bookingMsg = $state('');

  // Collaborators & Shared Calendars state
  let collaborators = $state<CollaboratorItem[]>([]);
  let inviteEmail = $state('');
  let inviteName = $state('');
  let inviteColor = $state('#9333ea');
  let inviteAccess = $state<MainCalendarAccess>('availability_only');
  let inviteMsg = $state('');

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
    try {
      const b = await apiFetch<{ booking_links: BookingLinkItem[] }>('/api/calendar/booking-links');
      bookingLinks = b.booking_links || [];
    } catch {
      bookingLinks = [];
    }
    try {
      const c = await apiFetch<{ collaborators: CollaboratorItem[] }>('/api/calendar/collaborators');
      collaborators = c.collaborators || [];
    } catch {
      collaborators = [];
    }
  }

  async function createBookingLink(e: SubmitEvent) {
    e.preventDefault();
    if (!newLinkSlug.trim() || !newLinkTitle.trim()) return;
    bookingMsg = '';
    try {
      await apiFetch('/api/calendar/booking-links', {
        method: 'POST',
        body: JSON.stringify({
          slug: newLinkSlug.trim().toLowerCase(),
          title: newLinkTitle.trim(),
          duration_minutes: Number(newLinkDuration),
          buffer_minutes: Number(newLinkBuffer),
          horizon_days: Number(newLinkHorizon),
          timezone: calendarStore.timezone,
          requires_approval: newLinkApproval
        })
      });
      bookingMsg = `Created public booking link /book/${newLinkSlug.trim().toLowerCase()}`;
      newLinkSlug = '';
      newLinkTitle = '';
      await loadIntegrations();
    } catch (err) {
      bookingMsg = err instanceof Error ? err.message : 'Failed to create booking link.';
    }
  }

  async function deleteBookingLink(id: string) {
    await apiFetch(`/api/calendar/booking-links/${encodeURIComponent(id)}`, { method: 'DELETE' });
    await loadIntegrations();
  }

  async function inviteCollaborator(e: SubmitEvent) {
    e.preventDefault();
    if (!inviteEmail.trim()) return;
    inviteMsg = '';
    try {
      await apiFetch('/api/calendar/collaborators/invite', {
        method: 'POST',
        body: JSON.stringify({
          email: inviteEmail.trim(),
          display_name: inviteName.trim(),
          color: inviteColor,
          main_calendar_access: inviteAccess,
          timezone: calendarStore.timezone
        })
      });
      inviteMsg = `Invited ${inviteEmail.trim()} with their own separate calendar (Main Calendar access: ${ACCESS_LABELS[inviteAccess]}).`;
      inviteEmail = '';
      inviteName = '';
      inviteAccess = 'availability_only';
      await loadIntegrations();
    } catch (err) {
      inviteMsg = err instanceof Error ? err.message : 'Failed to invite collaborator.';
    }
  }

  async function updateCollaboratorAccess(userId: string, access: MainCalendarAccess) {
    inviteMsg = '';
    try {
      await apiFetch(`/api/calendar/collaborators/${encodeURIComponent(userId)}`, {
        method: 'PATCH',
        body: JSON.stringify({ main_calendar_access: access })
      });
      inviteMsg = `Updated collaborator access to ${ACCESS_LABELS[access]}.`;
      await loadIntegrations();
    } catch (err) {
      inviteMsg = err instanceof Error ? err.message : 'Failed to update permission.';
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
      googleMsg = 'Sync completed across Google Calendar, Gmail Auto Detection, and ICS feeds.';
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
          Bidirectional sync with your shared Google Calendar plus automatic Gmail event detection. Refresh tokens are AES-256-GCM encrypted in PostgreSQL.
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
                <span>Enable Gmail Auto Detection (populates Auto Detection inbox)</span>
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

    <section id="booking-links" class="mwap-card" style="padding:1.25rem;display:flex;flex-direction:column;gap:0.85rem;">
      <div>
        <h2 style="margin:0 0 0.3rem;font-size:1.15rem;">Public Scheduling / Booking Links</h2>
        <p style="margin:0;color:var(--text-muted);font-size:0.9rem;">
          Share unauthenticated <code>/book/&lt;slug&gt;</code> links protected by Cloudflare Turnstile. Live availability merges Google Calendar, M365 Busy feeds, and local events.
        </p>
      </div>
      {#if bookingMsg}
        <p style="margin:0;font-size:0.88rem;color:var(--accent);">{bookingMsg}</p>
      {/if}
      <form class="ics-form" onsubmit={createBookingLink}>
        <input class="mwap-input" required placeholder="Slug (e.g. 30min)" bind:value={newLinkSlug} />
        <input class="mwap-input" required placeholder="Title (e.g. 30-Min Chat)" bind:value={newLinkTitle} />
        <select class="mwap-input" bind:value={newLinkDuration}>
          <option value={15}>15 minutes</option>
          <option value={30}>30 minutes</option>
          <option value={45}>45 minutes</option>
          <option value={60}>60 minutes</option>
          <option value={90}>90 minutes</option>
        </select>
        <input class="mwap-input" type="number" min="0" max="120" placeholder="Buffer mins" bind:value={newLinkBuffer} />
        <input class="mwap-input" type="number" min="1" max="90" placeholder="Horizon days" bind:value={newLinkHorizon} />
        <label style="display:inline-flex;align-items:center;gap:0.45rem;font-size:0.88rem;">
          <input type="checkbox" bind:checked={newLinkApproval} />
          <span>Require approval</span>
        </label>
        <div>
          <button type="submit" class="mwap-btn mwap-btn-primary">Create Booking Link</button>
        </div>
      </form>
      {#if bookingLinks.length > 0}
        <div style="display:flex;flex-direction:column;gap:0.5rem;">
          {#each bookingLinks as bl (bl.id)}
            <div class="integration-box" style="flex-direction:row;justify-content:space-between;align-items:center;flex-wrap:wrap;">
              <div>
                <strong>{bl.title}</strong>
                <a href="/book/{bl.slug}" style="margin-left:0.5rem;font-size:0.86rem;">/book/{bl.slug}</a>
                <span class="cal-badge" style="margin-left:0.4rem;">{bl.duration_minutes}m</span>
              </div>
              <button type="button" class="mwap-btn" style="color:var(--danger);" onclick={() => deleteBookingLink(bl.id)}>
                Delete
              </button>
            </div>
          {/each}
        </div>
      {/if}
    </section>

    <section id="collaborators" class="mwap-card" style="padding:1.25rem;display:flex;flex-direction:column;gap:0.85rem;">
      <div>
        <h2 style="margin:0 0 0.3rem;font-size:1.15rem;">Collaborators &amp; Shared Calendars</h2>
        <p style="margin:0;color:var(--text-muted);font-size:0.9rem;">
          Each invited collaborator gets their own separate personal calendar (never mixed into the Main Shared Calendar). Control what each collaborator can see on the Main Shared Calendar below (defaults to Availability Only / Free-Busy).
        </p>
      </div>
      {#if inviteMsg}
        <p style="margin:0;font-size:0.88rem;color:var(--accent);">{inviteMsg}</p>
      {/if}
      {#if calendarStore.isAdmin}
        <form class="ics-form" onsubmit={inviteCollaborator}>
          <input class="mwap-input" type="email" required placeholder="Collaborator email" bind:value={inviteEmail} />
          <input class="mwap-input" placeholder="Display name" bind:value={inviteName} />
          <select class="mwap-input" bind:value={inviteAccess} aria-label="Main Shared Calendar access level">
            {#each Object.entries(ACCESS_LABELS) as [k, label] (k)}
              <option value={k}>{label}</option>
            {/each}
          </select>
          <label style="display:inline-flex;align-items:center;gap:0.5rem;font-size:0.88rem;">
            <span>Calendar color</span>
            <input type="color" bind:value={inviteColor} style="height:36px;width:48px;border:0;background:transparent;" />
          </label>
          <div>
            <button type="submit" class="mwap-btn mwap-btn-primary">Invite Collaborator</button>
          </div>
        </form>
      {/if}
      {#if collaborators.length === 0}
        <p style="margin:0;color:var(--text-muted);font-size:0.88rem;">No collaborators invited yet.</p>
      {:else}
        {#each collaborators as c (c.user_id)}
          <div class="integration-box" style="flex-direction:row;justify-content:space-between;align-items:center;flex-wrap:wrap;">
            <div style="display:flex;align-items:center;gap:0.55rem;flex-wrap:wrap;">
              <span style="width:12px;height:12px;border-radius:999px;background:{c.color || '#9333ea'};display:inline-block;"></span>
              <strong>{c.display_name}</strong>
              <span style="color:var(--text-muted);font-size:0.86rem;">{c.email}</span>
            </div>
            <label style="display:inline-flex;align-items:center;gap:0.45rem;font-size:0.84rem;">
              <span style="color:var(--text-muted);">Main Calendar:</span>
              <select
                class="mwap-input"
                style="width:auto;min-height:36px;"
                value={c.main_calendar_access || 'availability_only'}
                onchange={(e) =>
                  updateCollaboratorAccess(c.user_id, (e.currentTarget as HTMLSelectElement).value as MainCalendarAccess)}
              >
                {#each Object.entries(ACCESS_LABELS) as [k, label] (k)}
                  <option value={k}>{label}</option>
                {/each}
              </select>
            </label>
          </div>
        {/each}
      {/if}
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
      Booking confirmations and auto-detected event notifications are delivered via the Calendar notification center and email when configured.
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
