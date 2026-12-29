<script lang="ts">
  import { page } from '$app/state';
  import { goto } from '$app/navigation';
  import { apiFetch } from '@mwap/ui';
  import { calendarStore, type GoogleAccountInfo } from '$lib/calendar.svelte';
  import ImportPreview, { type PreviewCandidate } from '$lib/components/ImportPreview.svelte';

  type ImportTab = 'screenshot' | 'gmail' | 'external';

  interface GoogleStatus {
    connected: boolean;
    redirect_uri?: string;
    accounts?: GoogleAccountInfo[];
    integration?: GoogleAccountInfo;
    calendar_sync_account?: GoogleAccountInfo | null;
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

  const SHARE_CACHE = 'calendar-share-target-v1';
  const SHARE_CACHE_KEY = '/__shared-image__';

  let activeTab = $state<ImportTab>('screenshot');

  // --- Tab 1: Screenshot AI Import ---
  let parsing = $state(false);
  let committing = $state(false);
  let statusMsg = $state('');
  let errorMsg = $state('');
  let previewUrl = $state('');
  let candidates = $state<PreviewCandidate[]>([]);

  // --- Tab 2: Gmail Scraping & Multi-Account Google ---
  let googleStatus = $state<GoogleStatus | null>(null);
  let googleAccounts = $state<GoogleAccountInfo[]>([]);
  let triageStatus = $state<'pending' | 'approved' | 'dismissed'>('pending');
  let triageItems = $state<PreviewCandidate[]>([]);
  let loadingTriage = $state(false);
  let scanningGmail = $state(false);
  let gmailMsg = $state('');
  let busyTriageId = $state('');
  let busyAccountId = $state('');

  // --- Tab 3: External Calendars (Shared Google Calendar + ICS Feeds) ---
  let syncAccountId = $state('');
  let googleCalendars = $state<GoogleCalOption[]>([]);
  let selectedCalId = $state('');
  let loadingCals = $state(false);
  let externalMsg = $state('');
  let syncingAll = $state(false);

  let icsFeeds = $state<ICSFeedItem[]>([]);
  let newFeedName = $state('');
  let newFeedURL = $state('');
  let newFeedLabel = $state('Busy — Work');
  let newFeedPrivacy = $state<'busy_only' | 'full_title'>('busy_only');
  let newFeedPush = $state(true);
  let editingFeedId = $state('');
  let editFeedName = $state('');
  let editFeedLabel = $state('');
  let editFeedURL = $state('');
  let editFeedPrivacy = $state<'busy_only' | 'full_title'>('busy_only');
  let editFeedPush = $state(true);
  let icsMsg = $state('');
  let busyFeedId = $state('');

  // Sync tab with ?tab= query param (enforcing collaborator scoping to screenshot tab).
  $effect(() => {
    const raw = page.url.searchParams.get('tab');
    if (!calendarStore.isHousehold) {
      activeTab = 'screenshot';
      return;
    }
    if (raw === 'gmail' || raw === 'external' || raw === 'screenshot') {
      activeTab = raw;
    }
    const gState = page.url.searchParams.get('google');
    const gErr = page.url.searchParams.get('google_error');
    if (gState === 'connected') {
      gmailMsg = 'Google account connected successfully.';
    } else if (gErr) {
      gmailMsg = `Google connection error: ${gErr}`;
    }
  });

  function switchTab(tab: ImportTab) {
    if (!calendarStore.isHousehold && tab !== 'screenshot') return;
    activeTab = tab;
    void goto(`/import?tab=${tab}`, { replaceState: true, noScroll: true });
  }

  // --- Screenshot Import Functions ---
  async function parseFile(file: File | Blob, filename = 'screenshot.png') {
    parsing = true;
    errorMsg = '';
    statusMsg = '';
    if (previewUrl) URL.revokeObjectURL(previewUrl);
    previewUrl = URL.createObjectURL(file);
    try {
      const fd = new FormData();
      fd.append('image', file, filename);
      const tz = encodeURIComponent(calendarStore.timezone);
      const resp = await fetch(`/api/calendar/import/parse?timezone=${tz}`, {
        method: 'POST',
        body: fd,
        credentials: 'same-origin'
      });
      const data = await resp.json();
      if (!resp.ok) throw new Error(data.error || 'Screenshot parse failed');
      candidates = (data.items || []).map((it: PreviewCandidate) => ({
        selected: true,
        title: it.title || 'Untitled Event',
        kind: it.kind,
        start_at: it.start_at,
        end_at: it.end_at,
        all_day: Boolean(it.all_day),
        location: it.location || '',
        description: it.description || '',
        rrule: it.rrule || '',
        confidence: typeof it.confidence === 'number' ? it.confidence : 0.85,
        conflict_warning: it.conflict_warning || ''
      }));
      if (candidates.length === 0) {
        statusMsg = 'No calendar events were detected in this image.';
      }
    } catch (err) {
      errorMsg = err instanceof Error ? err.message : 'Unable to parse screenshot.';
    } finally {
      parsing = false;
    }
  }

  async function handleFileInput(e: Event) {
    const input = e.currentTarget as HTMLInputElement;
    const file = input.files?.[0];
    if (!file) return;
    await parseFile(file, file.name);
    input.value = '';
  }

  async function loadSharedFromCache() {
    if (typeof caches === 'undefined') return;
    try {
      const cache = await caches.open(SHARE_CACHE);
      const match = await cache.match(SHARE_CACHE_KEY);
      if (!match) return;
      const blob = await match.blob();
      const name = decodeURIComponent(match.headers.get('X-Shared-Filename') || 'shared-screenshot.png');
      await cache.delete(SHARE_CACHE_KEY);
      await parseFile(blob, name);
    } catch {
      // User can upload manually if cache unavailable.
    }
  }

  async function commitSelected() {
    const chosen = candidates.filter((c) => c.selected !== false);
    if (chosen.length === 0 || committing) return;
    committing = true;
    errorMsg = '';
    statusMsg = '';
    try {
      const res = await apiFetch<{ count: number; target: string }>('/api/calendar/import/commit', {
        method: 'POST',
        body: JSON.stringify({ items: chosen })
      });
      candidates = [];
      statusMsg =
        res.target === 'collaborator_calendar'
          ? `Added ${res.count} event(s) exclusively to your personal calendar!`
          : `Added ${res.count} event(s) to Main Shared Calendar & synced to Google Calendar!`;
    } catch (err) {
      errorMsg = err instanceof Error ? err.message : 'Failed to commit events.';
    } finally {
      committing = false;
    }
  }

  // --- Google Accounts, Gmail Scraping & External Calendars ---
  async function loadGoogleCalendars(accountId: string) {
    if (!calendarStore.isAdmin || !accountId) {
      googleCalendars = [];
      return;
    }
    loadingCals = true;
    try {
      const res = await apiFetch<{ calendars: GoogleCalOption[] }>(
        `/api/integrations/google/calendars?account_id=${encodeURIComponent(accountId)}`
      );
      googleCalendars = res.calendars || [];
      const acct = googleAccounts.find((a) => a.id === accountId);
      if (acct?.selected_calendar_id) {
        selectedCalId = acct.selected_calendar_id;
      } else if (googleCalendars.length > 0) {
        selectedCalId = googleCalendars[0].id;
      }
    } catch {
      googleCalendars = [];
    } finally {
      loadingCals = false;
    }
  }

  async function loadSources() {
    if (!calendarStore.isHousehold) return;
    try {
      const gs = await apiFetch<GoogleStatus>('/api/integrations/google/status');
      googleStatus = gs;
      googleAccounts = gs.accounts || (gs.integration ? [gs.integration] : []);
      const syncAcct =
        gs.calendar_sync_account ||
        googleAccounts.find((a) => a.sync_calendar) ||
        googleAccounts[0];
      if (syncAcct) {
        syncAccountId = syncAcct.id;
        selectedCalId = syncAcct.selected_calendar_id || 'primary';
        if (calendarStore.isAdmin) {
          void loadGoogleCalendars(syncAcct.id);
        }
      } else {
        syncAccountId = '';
        googleCalendars = [];
      }
    } catch {
      googleStatus = null;
      googleAccounts = [];
    }
    try {
      const f = await apiFetch<{ feeds: ICSFeedItem[] }>('/api/integrations/ics-feeds');
      icsFeeds = f.feeds || [];
    } catch {
      icsFeeds = [];
    }
  }

  async function loadTriageItems() {
    if (!calendarStore.isHousehold) return;
    loadingTriage = true;
    try {
      const res = await apiFetch<{ items: PreviewCandidate[] }>(
        `/api/calendar/triage?status=${encodeURIComponent(triageStatus)}`
      );
      triageItems = res.items || [];
    } finally {
      loadingTriage = false;
    }
  }

  async function toggleGoogleAccountFlag(
    acct: GoogleAccountInfo,
    patch: { scrape_gmail?: boolean; sync_calendar?: boolean }
  ) {
    busyAccountId = acct.id;
    gmailMsg = '';
    try {
      await apiFetch(`/api/integrations/google/accounts/${encodeURIComponent(acct.id)}`, {
        method: 'PATCH',
        body: JSON.stringify(patch)
      });
      await loadSources();
    } catch (err) {
      gmailMsg = err instanceof Error ? err.message : 'Failed to update Google account.';
    } finally {
      busyAccountId = '';
    }
  }

  async function disconnectGoogleAccount(id: string) {
    busyAccountId = id;
    gmailMsg = '';
    try {
      await apiFetch(`/api/integrations/google/accounts/${encodeURIComponent(id)}`, {
        method: 'DELETE'
      });
      gmailMsg = 'Disconnected Google account.';
      await loadSources();
    } catch (err) {
      gmailMsg = err instanceof Error ? err.message : 'Failed to disconnect account.';
    } finally {
      busyAccountId = '';
    }
  }

  async function scanGmailNow() {
    if (scanningGmail) return;
    scanningGmail = true;
    gmailMsg = '';
    try {
      const res = await apiFetch<{ new_triage_items: number }>('/api/calendar/triage/scan', {
        method: 'POST'
      });
      gmailMsg = `Gmail scan finished: ${res.new_triage_items || 0} new candidate event(s) found.`;
      triageStatus = 'pending';
      await Promise.all([loadTriageItems(), loadSources(), calendarStore.refresh()]);
    } catch (err) {
      gmailMsg = err instanceof Error ? err.message : 'Gmail scan failed (check account connection).';
      await loadSources();
    } finally {
      scanningGmail = false;
    }
  }

  async function approveTriage(id: string) {
    busyTriageId = id;
    try {
      await apiFetch(`/api/calendar/triage/${encodeURIComponent(id)}/approve`, { method: 'POST' });
      await Promise.all([loadTriageItems(), calendarStore.refresh()]);
    } finally {
      busyTriageId = '';
    }
  }

  async function dismissTriage(id: string) {
    busyTriageId = id;
    try {
      await apiFetch(`/api/calendar/triage/${encodeURIComponent(id)}/dismiss`, { method: 'POST' });
      await Promise.all([loadTriageItems(), calendarStore.refresh()]);
    } finally {
      busyTriageId = '';
    }
  }

  async function saveGoogleCalendarLink() {
    if (!syncAccountId || !selectedCalId) return;
    externalMsg = '';
    const match = googleCalendars.find((c) => c.id === selectedCalId);
    try {
      await apiFetch(`/api/integrations/google/accounts/${encodeURIComponent(syncAccountId)}`, {
        method: 'PATCH',
        body: JSON.stringify({
          calendar_id: selectedCalId,
          calendar_name: match?.summary || selectedCalId,
          sync_calendar: true
        })
      });
      externalMsg = 'Saved bidirectional Shared Google Calendar link.';
      await loadSources();
    } catch (err) {
      externalMsg = err instanceof Error ? err.message : 'Failed to save Google Calendar link.';
    }
  }

  async function triggerFullSync() {
    if (syncingAll) return;
    syncingAll = true;
    externalMsg = '';
    try {
      await apiFetch('/api/integrations/google/sync', { method: 'POST' });
      externalMsg = 'Sync completed across Shared Google Calendar, Gmail Scraping, and ICS feeds.';
      await Promise.all([loadSources(), loadTriageItems(), calendarStore.refresh()]);
    } catch (err) {
      externalMsg = err instanceof Error ? err.message : 'Sync failed.';
    } finally {
      syncingAll = false;
    }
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
      icsMsg = `Added ICS feed "${res.feed.name}" (URL encrypted at rest).`;
      await loadSources();
    } catch (err) {
      icsMsg = err instanceof Error ? err.message : 'Failed to add ICS feed.';
    }
  }

  function startEditFeed(feed: ICSFeedItem) {
    editingFeedId = feed.id;
    editFeedName = feed.name;
    editFeedLabel = feed.label;
    editFeedURL = '';
    editFeedPrivacy = feed.privacy_mode;
    editFeedPush = feed.push_to_google;
  }

  async function saveEditFeed(e: SubmitEvent) {
    e.preventDefault();
    if (!editingFeedId) return;
    busyFeedId = editingFeedId;
    icsMsg = '';
    try {
      const body: Record<string, unknown> = {
        name: editFeedName.trim(),
        label: editFeedLabel.trim(),
        privacy_mode: editFeedPrivacy,
        push_to_google: editFeedPush
      };
      if (editFeedURL.trim()) {
        body.url = editFeedURL.trim();
      }
      await apiFetch(`/api/integrations/ics-feeds/${encodeURIComponent(editingFeedId)}`, {
        method: 'PATCH',
        body: JSON.stringify(body)
      });
      editingFeedId = '';
      icsMsg = 'Updated ICS feed settings.';
      await loadSources();
    } catch (err) {
      icsMsg = err instanceof Error ? err.message : 'Failed to update ICS feed.';
    } finally {
      busyFeedId = '';
    }
  }

  async function syncFeed(id: string) {
    busyFeedId = id;
    icsMsg = '';
    try {
      const res = await apiFetch<{ mirrored_events: number }>(
        `/api/integrations/ics-feeds/${encodeURIComponent(id)}/sync`,
        { method: 'POST' }
      );
      icsMsg = `Synced feed: ${res.mirrored_events} event(s) mirrored.`;
      await loadSources();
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
      await loadSources();
    } finally {
      busyFeedId = '';
    }
  }

  async function deleteFeed(id: string) {
    busyFeedId = id;
    try {
      await apiFetch(`/api/integrations/ics-feeds/${encodeURIComponent(id)}`, { method: 'DELETE' });
      if (editingFeedId === id) editingFeedId = '';
      await loadSources();
    } finally {
      busyFeedId = '';
    }
  }

  $effect(() => {
    if (page.url.searchParams.get('shared') === '1') {
      void loadSharedFromCache();
    }
  });

  $effect(() => {
    if (calendarStore.isHousehold) {
      void loadSources();
    }
  });

  $effect(() => {
    void triageStatus;
    if (calendarStore.isHousehold) {
      void loadTriageItems();
    }
  });
</script>

<svelte:head>
  <title>Import &amp; Sources — Calendar</title>
</svelte:head>

<section class="cal-page">
  <header class="cal-header">
    <div>
      <h1 style="margin:0;">Import &amp; Sources</h1>
      <p style="margin:0.25rem 0 0;color:var(--text-muted);">
        {#if calendarStore.isCollaborator}
          Import schedules from screenshots or photos directly into your personal calendar with visual Calendar/List preview.
        {:else}
          Import schedules from screenshots, scrape events from multiple Gmail accounts, and manage Shared Google Calendar &amp; M365 ICS feeds.
        {/if}
      </p>
    </div>

    {#if calendarStore.isHousehold}
      <div class="cal-seg" role="tablist" aria-label="Import source tabs">
        <button
          type="button"
          role="tab"
          aria-selected={activeTab === 'screenshot'}
          class:active={activeTab === 'screenshot'}
          onclick={() => switchTab('screenshot')}
        >
          Screenshot AI
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={activeTab === 'gmail'}
          class:active={activeTab === 'gmail'}
          onclick={() => switchTab('gmail')}
        >
          Gmail Scraping{#if calendarStore.calMe?.pending_triage} ({calendarStore.calMe.pending_triage}){/if}
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={activeTab === 'external'}
          class:active={activeTab === 'external'}
          onclick={() => switchTab('external')}
        >
          External Calendars
        </button>
      </div>
    {/if}
  </header>

  {#if activeTab === 'screenshot' || !calendarStore.isHousehold}
    <div class="mwap-card" style="padding:1.25rem;display:flex;flex-direction:column;gap:0.85rem;">
      <div>
        <h2 style="margin:0 0 0.25rem;font-size:1.1rem;">Screenshot / Photo AI Import</h2>
        <p style="margin:0;font-size:0.9rem;color:var(--text-muted);">
          {#if calendarStore.isCollaborator}
            Upload or snap a photo of your schedule. Extracted events save exclusively to your personal calendar.
          {:else}
            Share any flyer, schedule, or text screenshot from your phone’s Share Sheet, or upload/snap a photo directly. Preview visual overlaps before committing to Main Shared Calendar.
          {/if}
        </p>
      </div>

      <div style="display:flex;gap:0.6rem;flex-wrap:wrap;align-items:center;">
        <label class="mwap-btn mwap-btn-primary" style="display:inline-flex;cursor:pointer;">
          {parsing ? 'Analyzing Image with Gemini…' : 'Upload Screenshot / Take Photo'}
          <input type="file" accept="image/*" capture="environment" style="display:none;" onchange={handleFileInput} />
        </label>
        <span style="font-size:0.84rem;color:var(--text-muted);">
          Timezone: <strong>{calendarStore.timezone}</strong>
        </span>
      </div>

      {#if errorMsg}
        <p role="alert" style="margin:0;color:var(--danger);">{errorMsg}</p>
      {/if}
      {#if statusMsg}
        <p style="margin:0;color:var(--accent);font-weight:600;">{statusMsg}</p>
      {/if}

      {#if previewUrl}
        <img
          src={previewUrl}
          alt="Uploaded schedule preview"
          style="max-width:340px;max-height:220px;object-fit:contain;border-radius:var(--r-md);border:1px solid var(--border);"
        />
      {/if}
    </div>

    {#if candidates.length > 0}
      <section class="mwap-card" style="padding:1.25rem;display:flex;flex-direction:column;gap:0.85rem;">
        <div style="display:flex;justify-content:space-between;align-items:center;gap:0.5rem;flex-wrap:wrap;">
          <h2 style="margin:0;font-size:1.1rem;">Preview Extracted Events ({candidates.length})</h2>
          <button type="button" class="mwap-btn mwap-btn-primary" disabled={committing} onclick={commitSelected}>
            {committing
              ? 'Saving…'
              : calendarStore.isCollaborator
                ? 'Save Selected to My Calendar'
                : 'Add Selected to Main Calendar'}
          </button>
        </div>

        <ImportPreview mode="screenshot" bind:items={candidates} />
      </section>
    {/if}
  {:else if activeTab === 'gmail'}
    <section class="mwap-card" style="padding:1.25rem;display:flex;flex-direction:column;gap:0.95rem;">
      <div style="display:flex;justify-content:space-between;align-items:flex-start;gap:0.75rem;flex-wrap:wrap;">
        <div>
          <h2 style="margin:0 0 0.25rem;font-size:1.15rem;">Connected Google Accounts (Gmail Scraping)</h2>
          <p style="margin:0;color:var(--text-muted);font-size:0.9rem;">
            Connect one or more Google accounts under the shared OAuth client and toggle Gmail scraping or Calendar sync independently.
          </p>
        </div>
        <div style="display:flex;gap:0.5rem;flex-wrap:wrap;">
          {#if calendarStore.isAdmin}
            <a
              href="/api/integrations/google/start?return_to=%2Fimport%3Ftab%3Dgmail"
              class="mwap-btn mwap-btn-primary"
            >
              {googleAccounts.length > 0 ? '+ Add Another Google Account' : 'Connect Google Account'}
            </a>
          {/if}
          <button
            type="button"
            class="mwap-btn"
            disabled={scanningGmail || googleAccounts.length === 0}
            onclick={scanGmailNow}
          >
            {scanningGmail ? 'Scanning Gmail…' : 'Scan Gmail Now'}
          </button>
        </div>
      </div>

      {#if gmailMsg}
        <p style="margin:0;font-size:0.88rem;color:var(--accent);font-weight:500;">{gmailMsg}</p>
      {/if}

      {#if googleAccounts.length === 0}
        <div class="sub-box" style="color:var(--text-muted);font-size:0.9rem;">
          {#if calendarStore.isAdmin}
            No Google accounts connected yet. Click <strong>Connect Google Account</strong> above to enable Gmail schedule scraping.
            {#if googleStatus?.redirect_uri}
              <div style="margin-top:0.35rem;font-size:0.8rem;">
                Authorized redirect URI: <code>{googleStatus.redirect_uri}</code>
              </div>
            {/if}
          {:else}
            Ask a household admin to connect a Google account for Gmail scraping.
          {/if}
        </div>
      {:else}
        <div style="display:flex;flex-direction:column;gap:0.6rem;">
          {#each googleAccounts as acct (acct.id)}
            <div class="sub-box account-row">
              <div style="display:flex;flex-direction:column;gap:0.2rem;">
                <div style="display:flex;align-items:center;gap:0.45rem;flex-wrap:wrap;">
                  <strong>{acct.google_email}</strong>
                  {#if acct.needs_reconnect || acct.last_error}
                    <span class="cal-badge conflict">Needs Reconnect</span>
                  {:else}
                    <span class="cal-badge">Connected</span>
                  {/if}
                  {#if acct.sync_calendar}
                    <span class="cal-badge">Calendar Sync: {acct.selected_calendar_name || acct.selected_calendar_id || 'Primary'}</span>
                  {/if}
                </div>
                <div style="font-size:0.78rem;color:var(--text-muted);">
                  {#if acct.gmail_last_checked_at}
                    Last Gmail scan: {new Date(acct.gmail_last_checked_at).toLocaleString()}
                  {:else}
                    Not scanned yet
                  {/if}
                </div>
                {#if acct.last_error}
                  <div style="font-size:0.78rem;color:var(--danger);">{acct.last_error}</div>
                {/if}
              </div>

              <div class="account-actions">
                <label class="toggle-chip">
                  <input
                    type="checkbox"
                    checked={acct.scrape_gmail}
                    disabled={!calendarStore.isAdmin || busyAccountId === acct.id}
                    onchange={(e) =>
                      toggleGoogleAccountFlag(acct, {
                        scrape_gmail: (e.currentTarget as HTMLInputElement).checked
                      })}
                  />
                  <span>Scrape Gmail</span>
                </label>

                <label class="toggle-chip">
                  <input
                    type="checkbox"
                    checked={acct.sync_calendar}
                    disabled={!calendarStore.isAdmin || busyAccountId === acct.id}
                    onchange={(e) =>
                      toggleGoogleAccountFlag(acct, {
                        sync_calendar: (e.currentTarget as HTMLInputElement).checked
                      })}
                  />
                  <span>Sync Calendar</span>
                </label>

                {#if calendarStore.isAdmin && (acct.needs_reconnect || acct.last_error)}
                  <a
                    href="/api/integrations/google/start?return_to=%2Fimport%3Ftab%3Dgmail"
                    class="mwap-btn mwap-btn-primary"
                  >
                    Reconnect
                  </a>
                {/if}

                {#if calendarStore.isAdmin}
                  <button
                    type="button"
                    class="mwap-btn"
                    style="color:var(--danger);"
                    disabled={busyAccountId === acct.id}
                    onclick={() => disconnectGoogleAccount(acct.id)}
                  >
                    Disconnect
                  </button>
                {/if}
              </div>
            </div>
          {/each}
        </div>
      {/if}
    </section>

    <section class="mwap-card" style="padding:1.25rem;display:flex;flex-direction:column;gap:0.85rem;">
      <div style="display:flex;justify-content:space-between;align-items:center;gap:0.6rem;flex-wrap:wrap;">
        <h2 style="margin:0;font-size:1.1rem;">Gmail Auto-Detected Review Queue</h2>
        <div class="cal-seg" role="tablist" aria-label="Review queue filter">
          {#each ['pending', 'approved', 'dismissed'] as st (st)}
            <button
              type="button"
              role="tab"
              aria-selected={triageStatus === st}
              class:active={triageStatus === st}
              onclick={() => (triageStatus = st as 'pending' | 'approved' | 'dismissed')}
            >
              {st[0].toUpperCase() + st.slice(1)}
            </button>
          {/each}
        </div>
      </div>

      {#if loadingTriage}
        <p style="margin:0;color:var(--text-muted);">Loading Gmail review queue…</p>
      {:else if triageItems.length === 0}
        <p style="margin:0;color:var(--text-muted);">
          No {triageStatus} Gmail-detected events right now.
        </p>
      {:else}
        <ImportPreview
          mode="gmail"
          bind:items={triageItems}
          busyId={busyTriageId}
          onApprove={approveTriage}
          onDismiss={dismissTriage}
        />
      {/if}
    </section>
  {:else if activeTab === 'external'}
    <section class="mwap-card" style="padding:1.25rem;display:flex;flex-direction:column;gap:1rem;">
      <div style="display:flex;justify-content:space-between;align-items:flex-start;gap:0.75rem;flex-wrap:wrap;">
        <div>
          <h2 style="margin:0 0 0.25rem;font-size:1.15rem;">Shared Google Calendar Bidirectional Link</h2>
          <p style="margin:0;color:var(--text-muted);font-size:0.9rem;">
            Choose any connected Google account and target Google Calendar to sync bidirectionally with Main Shared Calendar (including admin-approved collaborator events).
          </p>
        </div>
        <div style="display:flex;gap:0.5rem;flex-wrap:wrap;">
          <button
            type="button"
            class="mwap-btn mwap-btn-primary"
            disabled={syncingAll}
            onclick={triggerFullSync}
          >
            {syncingAll ? 'Syncing…' : 'Sync Now'}
          </button>
          {#if calendarStore.isAdmin}
            <a
              href="/api/integrations/google/start?return_to=%2Fimport%3Ftab%3Dexternal"
              class="mwap-btn"
            >
              + Connect Google Account
            </a>
          {/if}
        </div>
      </div>

      {#if externalMsg}
        <p style="margin:0;font-size:0.88rem;color:var(--accent);">{externalMsg}</p>
      {/if}

      {#if googleAccounts.length === 0}
        <div class="sub-box" style="color:var(--text-muted);font-size:0.9rem;">
          No Google account connected yet. Connect a Google account to enable bidirectional calendar sync.
        </div>
      {:else}
        {@const activeSyncAcct = googleAccounts.find((a) => a.id === syncAccountId) || googleAccounts[0]}
        <div class="sub-box">
          <div class="form-grid">
            <label class="field">
              <span>Connected Google Account</span>
              <select
                class="mwap-input"
                value={syncAccountId}
                disabled={!calendarStore.isAdmin}
                onchange={(e) => {
                  syncAccountId = (e.currentTarget as HTMLSelectElement).value;
                  void loadGoogleCalendars(syncAccountId);
                }}
              >
                {#each googleAccounts as acct (acct.id)}
                  <option value={acct.id}>
                    {acct.google_email}{acct.sync_calendar ? ' (Active Sync)' : ''}
                  </option>
                {/each}
              </select>
            </label>

            <label class="field">
              <span>Target Shared Google Calendar</span>
              <select
                class="mwap-input"
                bind:value={selectedCalId}
                disabled={!calendarStore.isAdmin || loadingCals}
              >
                {#if googleCalendars.length === 0}
                  <option value={selectedCalId}>
                    {activeSyncAcct?.selected_calendar_name || selectedCalId || 'Primary Calendar'}
                  </option>
                {:else}
                  {#each googleCalendars as cal (cal.id)}
                    <option value={cal.id}>{cal.summary}{cal.primary ? ' (Primary)' : ''}</option>
                  {/each}
                {/if}
              </select>
            </label>
          </div>

          <div style="display:flex;justify-content:space-between;align-items:center;gap:0.5rem;flex-wrap:wrap;">
            <div style="font-size:0.8rem;color:var(--text-muted);">
              {#if activeSyncAcct?.last_sync_at}
                Last calendar sync: {new Date(activeSyncAcct.last_sync_at).toLocaleString()}
              {:else}
                Not synced yet
              {/if}
              {#if activeSyncAcct?.needs_reconnect}
                <span class="cal-badge conflict" style="margin-left:0.4rem;">Needs Reconnect</span>
              {/if}
            </div>
            {#if calendarStore.isAdmin}
              <div style="display:flex;gap:0.5rem;flex-wrap:wrap;">
                {#if activeSyncAcct?.needs_reconnect}
                  <a
                    href="/api/integrations/google/start?return_to=%2Fimport%3Ftab%3Dexternal"
                    class="mwap-btn mwap-btn-primary"
                  >
                    Reconnect Account
                  </a>
                {/if}
                <button type="button" class="mwap-btn" onclick={saveGoogleCalendarLink}>
                  Save Shared Calendar Link
                </button>
              </div>
            {/if}
          </div>
        </div>
      {/if}
    </section>

    <section class="mwap-card" style="padding:1.25rem;display:flex;flex-direction:column;gap:0.9rem;">
      <div>
        <h2 style="margin:0 0 0.25rem;font-size:1.15rem;">M365 / External Published ICS Feeds</h2>
        <p style="margin:0;color:var(--text-muted);font-size:0.9rem;">
          Mirror work or external calendars onto Main Shared Calendar as Busy-Only blocks or Full-Title events, optionally pushing to Google Calendar. Feed URLs are AES-256-GCM encrypted at rest.
        </p>
      </div>

      {#if icsMsg}
        <p style="margin:0;font-size:0.88rem;color:var(--accent);">{icsMsg}</p>
      {/if}

      <form class="form-grid" onsubmit={addICSFeed}>
        <input class="mwap-input" required placeholder="Feed name (e.g. Work M365)" bind:value={newFeedName} />
        <input class="mwap-input" type="url" required placeholder="Published ICS URL (https://...)" bind:value={newFeedURL} />
        <input class="mwap-input" placeholder="Busy label (default: Busy — Work)" bind:value={newFeedLabel} />
        <select class="mwap-input" bind:value={newFeedPrivacy}>
          <option value="busy_only">Privacy: Busy Only (hide titles)</option>
          <option value="full_title">Privacy: Full Event Titles</option>
        </select>
        <label class="toggle-chip">
          <input type="checkbox" bind:checked={newFeedPush} />
          <span>Push blocks to Shared Google Calendar</span>
        </label>
        <div>
          <button type="submit" class="mwap-btn mwap-btn-primary">Add ICS Feed</button>
        </div>
      </form>

      {#if icsFeeds.length > 0}
        <div style="display:flex;flex-direction:column;gap:0.6rem;">
          {#each icsFeeds as feed (feed.id)}
            <div class="sub-box">
              {#if editingFeedId === feed.id}
                <form class="form-grid" onsubmit={saveEditFeed}>
                  <input class="mwap-input" required placeholder="Feed name" bind:value={editFeedName} />
                  <input class="mwap-input" type="url" placeholder="New ICS URL (leave blank to keep current)" bind:value={editFeedURL} />
                  <input class="mwap-input" placeholder="Busy label" bind:value={editFeedLabel} />
                  <select class="mwap-input" bind:value={editFeedPrivacy}>
                    <option value="busy_only">Busy Only</option>
                    <option value="full_title">Full Title</option>
                  </select>
                  <label class="toggle-chip">
                    <input type="checkbox" bind:checked={editFeedPush} />
                    <span>Push to Shared Google Calendar</span>
                  </label>
                  <div style="display:flex;gap:0.45rem;flex-wrap:wrap;">
                    <button type="submit" class="mwap-btn mwap-btn-primary" disabled={busyFeedId === feed.id}>Save</button>
                    <button type="button" class="mwap-btn" onclick={() => (editingFeedId = '')}>Cancel</button>
                  </div>
                </form>
              {:else}
                <div class="account-row">
                  <div>
                    <div style="display:flex;align-items:center;gap:0.4rem;flex-wrap:wrap;">
                      <strong>{feed.name}</strong>
                      <span class="cal-badge">{feed.privacy_mode === 'busy_only' ? 'Busy Only' : 'Full Title'}</span>
                      <span class="cal-badge">Label: {feed.label}</span>
                      {#if feed.push_to_google}
                        <span class="cal-badge">Push → Google</span>
                      {/if}
                    </div>
                    {#if feed.last_fetched_at}
                      <div style="font-size:0.78rem;color:var(--text-muted);margin-top:0.2rem;">
                        Last fetched: {new Date(feed.last_fetched_at).toLocaleString()}
                      </div>
                    {/if}
                    {#if feed.last_error}
                      <div style="font-size:0.78rem;color:var(--danger);">Error: {feed.last_error}</div>
                    {/if}
                  </div>
                  <div style="display:flex;gap:0.4rem;flex-wrap:wrap;">
                    <button type="button" class="mwap-btn" disabled={busyFeedId === feed.id} onclick={() => syncFeed(feed.id)}>
                      Sync Now
                    </button>
                    <button type="button" class="mwap-btn" disabled={busyFeedId === feed.id} onclick={() => toggleFeedPrivacy(feed)}>
                      {feed.privacy_mode === 'busy_only' ? 'Switch to Full Title' : 'Switch to Busy Only'}
                    </button>
                    <button type="button" class="mwap-btn" disabled={busyFeedId === feed.id} onclick={() => startEditFeed(feed)}>
                      Edit
                    </button>
                    <button type="button" class="mwap-btn" style="color:var(--danger);" disabled={busyFeedId === feed.id} onclick={() => deleteFeed(feed.id)}>
                      Delete
                    </button>
                  </div>
                </div>
              {/if}
            </div>
          {/each}
        </div>
      {/if}
    </section>
  {/if}
</section>

<style>
  .sub-box {
    border: 1px solid var(--border);
    border-radius: var(--r-md);
    padding: 0.9rem;
    background: var(--surface-2);
    display: flex;
    flex-direction: column;
    gap: 0.7rem;
  }
  .account-row {
    display: flex;
    justify-content: space-between;
    align-items: center;
    gap: 0.75rem;
    flex-wrap: wrap;
  }
  .account-actions {
    display: flex;
    align-items: center;
    gap: 0.55rem;
    flex-wrap: wrap;
  }
  .toggle-chip {
    display: inline-flex;
    align-items: center;
    gap: 0.4rem;
    font-size: 0.85rem;
    cursor: pointer;
    user-select: none;
  }
  .form-grid {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 0.65rem;
    align-items: end;
  }
  .field {
    display: flex;
    flex-direction: column;
    gap: 0.25rem;
    font-size: 0.84rem;
    font-weight: 500;
  }
  @media (max-width: 760px) {
    .form-grid {
      grid-template-columns: 1fr;
    }
  }
</style>
