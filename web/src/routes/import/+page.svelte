<script lang="ts">
  import { page } from '$app/state';
  import { goto } from '$app/navigation';
  import {
    calAuthHeaders,
    calendarStore,
    calFetch,
    type CalendarInfo,
    type GoogleAccountInfo,
    type PrivacyMode
  } from '$lib/calendar.svelte';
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
    owner_profile_id?: string;
    target_calendar_id: string;
    sync_mode?: string;
    privacy_mode: PrivacyMode;
    push_to_google: boolean;
    mirror_to_google: boolean;
    blocks_booking: boolean;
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

  // --- Tab 3: Sync Calendar(s) vs. Import Calendars + Per-User Google Sub-Calendars ---
  let allCalendars = $state<CalendarInfo[]>([]);
  let syncAccountId = $state('');
  let googleCalendars = $state<GoogleCalOption[]>([]);
  let selectedCalId = $state('');
  let loadingCals = $state(false);
  let externalMsg = $state('');
  let syncingAll = $state(false);
  let busyCalId = $state('');

  let icsFeeds = $state<ICSFeedItem[]>([]);
  let newFeedName = $state('');
  let newFeedURL = $state('');
  let newFeedLabel = $state('Busy — Work');
  let newFeedTargetCal = $state('main');
  let newFeedPrivacy = $state<PrivacyMode>('busy_only');
  let newFeedMirror = $state(true);
  let newFeedBlocksBooking = $state(true);

  let editingFeedId = $state('');
  let editFeedName = $state('');
  let editFeedLabel = $state('');
  let editFeedURL = $state('');
  let editFeedTargetCal = $state('main');
  let editFeedPrivacy = $state<PrivacyMode>('busy_only');
  let editFeedMirror = $state(true);
  let editFeedBlocksBooking = $state(true);
  let icsMsg = $state('');
  let busyFeedId = $state('');

  const canManageSources = $derived(calendarStore.isHousehold || calendarStore.realIsAdmin);
  const canAdmin = $derived(calendarStore.realIsAdmin);

  // Sync tab with ?tab= query param (enforcing collaborator scoping to screenshot tab).
  $effect(() => {
    const raw = page.url.searchParams.get('tab');
    if (!canManageSources) {
      activeTab = 'screenshot';
      return;
    }
    if (raw === 'gmail' || raw === 'external' || raw === 'screenshot') {
      activeTab = raw;
    }
    const gState = page.url.searchParams.get('google');
    const gErr = page.url.searchParams.get('google_error');
    if (gState === 'connected') {
      gmailMsg = 'Google account connected successfully (Gmail scraping is off by default — toggle on if desired).';
      externalMsg = 'Google account connected successfully.';
    } else if (gErr) {
      gmailMsg = `Google connection error: ${gErr}`;
    }
  });

  // Auto-select acted-as user's calendar when adding an Import Calendar while in Switch-To-User mode.
  $effect(() => {
    if (calendarStore.isActingAs && calendarStore.ownCalendarId) {
      newFeedTargetCal = calendarStore.ownCalendarId;
    } else if (!calendarStore.isActingAs && newFeedTargetCal === '') {
      newFeedTargetCal = 'main';
    }
  });

  function switchTab(tab: ImportTab) {
    if (!canManageSources && tab !== 'screenshot') return;
    activeTab = tab;
    void goto(`/import?tab=${tab}`, { replaceState: true, noScroll: true });
  }

  function calendarLabelById(id: string): string {
    if (!id || id === 'main') return 'Main Shared Calendar';
    const match = allCalendars.find((c) => c.id === id);
    return match ? match.name : id;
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
        headers: calAuthHeaders(),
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
      const res = await calFetch<{ count: number; target: string }>('/api/calendar/import/commit', {
        method: 'POST',
        body: JSON.stringify({ items: chosen })
      });
      candidates = [];
      statusMsg =
        res.target === 'collaborator_calendar'
          ? calendarStore.isActingAs
            ? `Added ${res.count} event(s) to ${calendarStore.actingAsName}'s calendar!`
            : `Added ${res.count} event(s) exclusively to your personal calendar!`
          : `Added ${res.count} event(s) to Main Shared Calendar & synced to Google Calendar!`;
    } catch (err) {
      errorMsg = err instanceof Error ? err.message : 'Failed to commit events.';
    } finally {
      committing = false;
    }
  }

  // --- Google Accounts, Gmail Scraping & Sync vs. Import Calendars ---
  async function loadGoogleCalendars(accountId: string) {
    if (!canAdmin || !accountId) {
      googleCalendars = [];
      return;
    }
    loadingCals = true;
    try {
      const res = await calFetch<{ calendars: GoogleCalOption[] }>(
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
    if (!canManageSources) return;
    try {
      const calRes = await calFetch<{ calendars: CalendarInfo[] }>('/api/calendar/calendars');
      allCalendars = calRes.calendars || [];
    } catch {
      allCalendars = [];
    }
    try {
      const gs = await calFetch<GoogleStatus>('/api/integrations/google/status');
      googleStatus = gs;
      googleAccounts = gs.accounts || (gs.integration ? [gs.integration] : []);
      const syncAcct =
        gs.calendar_sync_account ||
        googleAccounts.find((a) => a.sync_calendar && (a.sync_mode || 'bidirectional_sync') === 'bidirectional_sync') ||
        googleAccounts[0];
      if (syncAcct) {
        syncAccountId = syncAcct.id;
        selectedCalId = syncAcct.selected_calendar_id || 'primary';
        if (canAdmin) {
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
      const f = await calFetch<{ feeds: ICSFeedItem[] }>('/api/integrations/ics-feeds');
      icsFeeds = f.feeds || [];
    } catch {
      icsFeeds = [];
    }
  }

  async function loadTriageItems() {
    if (!canManageSources) return;
    loadingTriage = true;
    try {
      const res = await calFetch<{ items: PreviewCandidate[] }>(
        `/api/calendar/triage?status=${encodeURIComponent(triageStatus)}`
      );
      triageItems = res.items || [];
    } finally {
      loadingTriage = false;
    }
  }

  async function updateGoogleAccount(
    acct: GoogleAccountInfo,
    patch: {
      scrape_gmail?: boolean;
      sync_calendar?: boolean;
      sync_mode?: 'bidirectional_sync' | 'one_way_import';
      target_calendar_id?: string;
    }
  ) {
    busyAccountId = acct.id;
    gmailMsg = '';
    externalMsg = '';
    try {
      await calFetch(`/api/integrations/google/accounts/${encodeURIComponent(acct.id)}`, {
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
      await calFetch(`/api/integrations/google/accounts/${encodeURIComponent(id)}`, {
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
      const res = await calFetch<{ new_triage_items: number }>('/api/calendar/triage/scan', {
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
      await calFetch(`/api/calendar/triage/${encodeURIComponent(id)}/approve`, { method: 'POST' });
      await Promise.all([loadTriageItems(), calendarStore.refresh()]);
    } finally {
      busyTriageId = '';
    }
  }

  async function dismissTriage(id: string) {
    busyTriageId = id;
    try {
      await calFetch(`/api/calendar/triage/${encodeURIComponent(id)}/dismiss`, { method: 'POST' });
      await Promise.all([loadTriageItems(), calendarStore.refresh()]);
    } finally {
      busyTriageId = '';
    }
  }

  async function saveGoogleSyncLink() {
    if (!syncAccountId || !selectedCalId) return;
    externalMsg = '';
    const match = googleCalendars.find((c) => c.id === selectedCalId);
    try {
      await calFetch(`/api/integrations/google/accounts/${encodeURIComponent(syncAccountId)}`, {
        method: 'PATCH',
        body: JSON.stringify({
          calendar_id: selectedCalId,
          calendar_name: match?.summary || selectedCalId,
          sync_mode: 'bidirectional_sync',
          sync_calendar: true
        })
      });
      externalMsg = 'Saved bidirectional Sync Calendar link (Main Shared Calendar ↔ Google Calendar).';
      await loadSources();
    } catch (err) {
      externalMsg = err instanceof Error ? err.message : 'Failed to save Sync Calendar link.';
    }
  }

  async function triggerFullSync() {
    if (syncingAll) return;
    syncingAll = true;
    externalMsg = '';
    try {
      await calFetch('/api/integrations/google/sync', { method: 'POST' });
      externalMsg = 'Sync completed across Sync Calendar, Import Calendars, and Gmail Scraping.';
      await Promise.all([loadSources(), loadTriageItems(), calendarStore.refresh()]);
    } catch (err) {
      externalMsg = err instanceof Error ? err.message : 'Sync failed.';
    } finally {
      syncingAll = false;
    }
  }

  async function updateUserCalendarConfig(
    cal: CalendarInfo,
    patch: {
      mirror_to_google?: boolean;
      blocks_booking?: boolean;
      privacy_mode?: PrivacyMode;
      google_mirror_calendar_id?: string;
      google_mirror_calendar_name?: string;
    }
  ) {
    busyCalId = cal.id;
    externalMsg = '';
    try {
      await calFetch(`/api/calendar/calendars/${encodeURIComponent(cal.id)}`, {
        method: 'PATCH',
        body: JSON.stringify(patch)
      });
      externalMsg = `Updated settings for ${cal.name}.`;
      await loadSources();
    } catch (err) {
      externalMsg = err instanceof Error ? err.message : 'Failed to update calendar settings.';
    } finally {
      busyCalId = '';
    }
  }

  async function provisionSubCalendar(cal: CalendarInfo) {
    busyCalId = cal.id;
    externalMsg = '';
    try {
      const res = await calFetch<{ calendar: CalendarInfo }>(
        `/api/calendar/calendars/${encodeURIComponent(cal.id)}/provision-google-subcalendar`,
        { method: 'POST' }
      );
      externalMsg = `Provisioned Google sub-calendar "${res.calendar.google_mirror_calendar_name || cal.name}" inside the Sync Google Account.`;
      await loadSources();
    } catch (err) {
      externalMsg = err instanceof Error ? err.message : 'Failed to provision Google sub-calendar.';
    } finally {
      busyCalId = '';
    }
  }

  async function addICSFeed(e: SubmitEvent) {
    e.preventDefault();
    if (!newFeedName.trim() || !newFeedURL.trim()) return;
    icsMsg = '';
    try {
      const targetCal = allCalendars.find((c) => c.id === newFeedTargetCal);
      const res = await calFetch<{ feed: ICSFeedItem }>('/api/integrations/ics-feeds', {
        method: 'POST',
        body: JSON.stringify({
          name: newFeedName.trim(),
          url: newFeedURL.trim(),
          label: newFeedLabel.trim() || 'Busy — Work',
          target_calendar_id: newFeedTargetCal || 'main',
          owner_profile_id: targetCal?.owner_user_id || '',
          privacy_mode: newFeedPrivacy,
          mirror_to_google: newFeedMirror,
          push_to_google: newFeedMirror,
          blocks_booking: newFeedBlocksBooking
        })
      });
      newFeedName = '';
      newFeedURL = '';
      icsMsg = `Added one-way Import Calendar "${res.feed.name}" → ${calendarLabelById(res.feed.target_calendar_id)} (URL encrypted at rest).`;
      await loadSources();
    } catch (err) {
      icsMsg = err instanceof Error ? err.message : 'Failed to add Import Calendar feed.';
    }
  }

  function startEditFeed(feed: ICSFeedItem) {
    editingFeedId = feed.id;
    editFeedName = feed.name;
    editFeedLabel = feed.label;
    editFeedURL = '';
    editFeedTargetCal = feed.target_calendar_id || 'main';
    editFeedPrivacy = feed.privacy_mode;
    editFeedMirror = feed.mirror_to_google ?? feed.push_to_google;
    editFeedBlocksBooking = feed.blocks_booking ?? true;
  }

  async function saveEditFeed(e: SubmitEvent) {
    e.preventDefault();
    if (!editingFeedId) return;
    busyFeedId = editingFeedId;
    icsMsg = '';
    try {
      const targetCal = allCalendars.find((c) => c.id === editFeedTargetCal);
      const body: Record<string, unknown> = {
        name: editFeedName.trim(),
        label: editFeedLabel.trim(),
        target_calendar_id: editFeedTargetCal || 'main',
        owner_profile_id: targetCal?.owner_user_id || '',
        privacy_mode: editFeedPrivacy,
        mirror_to_google: editFeedMirror,
        push_to_google: editFeedMirror,
        blocks_booking: editFeedBlocksBooking
      };
      if (editFeedURL.trim()) {
        body.url = editFeedURL.trim();
      }
      await calFetch(`/api/integrations/ics-feeds/${encodeURIComponent(editingFeedId)}`, {
        method: 'PATCH',
        body: JSON.stringify(body)
      });
      editingFeedId = '';
      icsMsg = 'Updated Import Calendar settings.';
      await loadSources();
    } catch (err) {
      icsMsg = err instanceof Error ? err.message : 'Failed to update Import Calendar.';
    } finally {
      busyFeedId = '';
    }
  }

  async function syncFeed(id: string) {
    busyFeedId = id;
    icsMsg = '';
    try {
      const res = await calFetch<{ mirrored_events: number }>(
        `/api/integrations/ics-feeds/${encodeURIComponent(id)}/sync`,
        { method: 'POST' }
      );
      icsMsg = `One-way pull complete: ${res.mirrored_events} event(s) imported.`;
      await loadSources();
    } catch (err) {
      icsMsg = err instanceof Error ? err.message : 'Import sync failed.';
    } finally {
      busyFeedId = '';
    }
  }

  async function toggleFeedPrivacy(feed: ICSFeedItem) {
    busyFeedId = feed.id;
    try {
      await calFetch(`/api/integrations/ics-feeds/${encodeURIComponent(feed.id)}`, {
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
      await calFetch(`/api/integrations/ics-feeds/${encodeURIComponent(id)}`, { method: 'DELETE' });
      if (editingFeedId === id) editingFeedId = '';
      await loadSources();
    } finally {
      busyFeedId = '';
    }
  }

  const userPersonalCalendars = $derived(
    allCalendars.filter((c) => c.kind === 'collaborator')
  );

  $effect(() => {
    if (page.url.searchParams.get('shared') === '1') {
      void loadSharedFromCache();
    }
  });

  $effect(() => {
    void calendarStore.actAsUserId;
    if (canManageSources) {
      void loadSources();
    }
  });

  $effect(() => {
    void triageStatus;
    void calendarStore.actAsUserId;
    if (canManageSources) {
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
        {#if !canManageSources}
          Import schedules from screenshots or photos directly into your personal calendar with visual Calendar/List preview.
        {:else if calendarStore.isActingAs}
          Acting as <strong>{calendarStore.actingAsName}</strong> — screenshot imports and new Import Calendars scope automatically to {calendarStore.actingAsName}’s calendar.
        {:else}
          Configure bidirectional Sync Calendar(s), one-way Import Calendars (per-user Google sub-calendars &amp; M365 ICS), Gmail scraping, and Screenshot AI import.
        {/if}
      </p>
    </div>

    {#if canManageSources}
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
          Sync &amp; Import Calendars
        </button>
      </div>
    {/if}
  </header>

  {#if activeTab === 'screenshot' || !canManageSources}
    <div class="mwap-card" style="padding:1.25rem;display:flex;flex-direction:column;gap:0.85rem;">
      <div>
        <h2 style="margin:0 0 0.25rem;font-size:1.1rem;">Screenshot / Photo AI Import</h2>
        <p style="margin:0;font-size:0.9rem;color:var(--text-muted);">
          {#if calendarStore.isActingAs}
            Upload or snap a schedule photo — extracted events save to <strong>{calendarStore.actingAsName}’s Calendar</strong> (and mirror to their dedicated Google sub-calendar if enabled).
          {:else if calendarStore.isCollaborator}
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
              : calendarStore.isActingAs
                ? `Save Selected to ${calendarStore.actingAsName}'s Calendar`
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
          <h2 style="margin:0 0 0.25rem;font-size:1.15rem;">Connected Google Accounts (Optional Gmail Scraping)</h2>
          <p style="margin:0;color:var(--text-muted);font-size:0.9rem;">
            Gmail scraping is <strong>strictly optional</strong> (defaults to off when connecting a Sync Calendar account). Toggle Gmail scraping independently per connected Google account.
          </p>
        </div>
        <div style="display:flex;gap:0.5rem;flex-wrap:wrap;">
          {#if canAdmin}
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
          {#if canAdmin}
            No Google accounts connected yet. Click <strong>Connect Google Account</strong> above to get started.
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
                    <span class="cal-badge">
                      {acct.sync_mode === 'one_way_import' ? 'Import Calendar (One-Way)' : 'Sync Calendar (Bidirectional)'}: {acct.selected_calendar_name || acct.selected_calendar_id || 'Primary'}
                    </span>
                  {/if}
                </div>
                <div style="font-size:0.78rem;color:var(--text-muted);">
                  {#if acct.gmail_last_checked_at}
                    Last Gmail scan: {new Date(acct.gmail_last_checked_at).toLocaleString()}
                  {:else if acct.scrape_gmail}
                    Gmail scraping enabled — not scanned yet
                  {:else}
                    Gmail scraping disabled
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
                    disabled={!canAdmin || busyAccountId === acct.id}
                    onchange={(e) =>
                      updateGoogleAccount(acct, {
                        scrape_gmail: (e.currentTarget as HTMLInputElement).checked
                      })}
                  />
                  <span>Scrape Gmail</span>
                </label>

                <label class="toggle-chip">
                  <input
                    type="checkbox"
                    checked={acct.sync_calendar}
                    disabled={!canAdmin || busyAccountId === acct.id}
                    onchange={(e) =>
                      updateGoogleAccount(acct, {
                        sync_calendar: (e.currentTarget as HTMLInputElement).checked
                      })}
                  />
                  <span>Sync Calendar</span>
                </label>

                {#if canAdmin && (acct.needs_reconnect || acct.last_error)}
                  <a
                    href="/api/integrations/google/start?return_to=%2Fimport%3Ftab%3Dgmail"
                    class="mwap-btn mwap-btn-primary"
                  >
                    Reconnect
                  </a>
                {/if}

                {#if canAdmin}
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
    <!-- SECTION 1: SYNC CALENDAR(S) — FULL BIDIRECTIONAL SYNC -->
    <section class="mwap-card" style="padding:1.25rem;display:flex;flex-direction:column;gap:1rem;">
      <div style="display:flex;justify-content:space-between;align-items:flex-start;gap:0.75rem;flex-wrap:wrap;">
        <div>
          <div style="display:flex;align-items:center;gap:0.5rem;flex-wrap:wrap;">
            <h2 style="margin:0;font-size:1.15rem;">Sync Calendar (Full Bidirectional Sync)</h2>
            <span class="cal-badge sync-badge">Bidirectional Sync</span>
          </div>
          <p style="margin:0.3rem 0 0;color:var(--text-muted);font-size:0.9rem;">
            Connect your primary shared Google account &amp; select the Google Calendar kept in full bidirectional sync with <strong>Main Shared Calendar</strong> (pulls Google → App and pushes App events, bookings &amp; approved entries → Google). Gmail scraping stays off unless you opt in.
          </p>
        </div>
        <div style="display:flex;gap:0.5rem;flex-wrap:wrap;">
          <button
            type="button"
            class="mwap-btn mwap-btn-primary"
            disabled={syncingAll}
            onclick={triggerFullSync}
          >
            {syncingAll ? 'Syncing…' : 'Sync All Now'}
          </button>
          {#if canAdmin}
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
        <p style="margin:0;font-size:0.88rem;color:var(--accent);font-weight:500;">{externalMsg}</p>
      {/if}

      {#if googleAccounts.length === 0}
        <div class="sub-box" style="color:var(--text-muted);font-size:0.9rem;">
          No Google account connected yet. Connect your shared Google account to enable bidirectional Sync Calendar and per-user Google sub-calendars.
        </div>
      {:else}
        {@const activeSyncAcct = googleAccounts.find((a) => a.id === syncAccountId) || googleAccounts[0]}
        <div class="sub-box">
          <div class="form-grid">
            <label class="field">
              <span>Primary Sync Google Account</span>
              <select
                class="mwap-input"
                value={syncAccountId}
                disabled={!canAdmin}
                onchange={(e) => {
                  syncAccountId = (e.currentTarget as HTMLSelectElement).value;
                  void loadGoogleCalendars(syncAccountId);
                }}
              >
                {#each googleAccounts as acct (acct.id)}
                  <option value={acct.id}>
                    {acct.google_email}{acct.sync_calendar && acct.sync_mode !== 'one_way_import' ? ' (Active Sync)' : ''}
                  </option>
                {/each}
              </select>
            </label>

            <label class="field">
              <span>Shared Bidirectional Google Calendar</span>
              <select
                class="mwap-input"
                bind:value={selectedCalId}
                disabled={!canAdmin || loadingCals}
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
            {#if canAdmin}
              <div style="display:flex;gap:0.5rem;flex-wrap:wrap;">
                {#if activeSyncAcct?.needs_reconnect}
                  <a
                    href="/api/integrations/google/start?return_to=%2Fimport%3Ftab%3Dexternal"
                    class="mwap-btn mwap-btn-primary"
                  >
                    Reconnect Account
                  </a>
                {/if}
                <button type="button" class="mwap-btn" onclick={saveGoogleSyncLink}>
                  Save Sync Calendar
                </button>
              </div>
            {/if}
          </div>
        </div>
      {/if}
    </section>

    <!-- SECTION 2: PER-USER DEDICATED GOOGLE SUB-CALENDARS -->
    {#if userPersonalCalendars.length > 0}
      <section class="mwap-card" style="padding:1.25rem;display:flex;flex-direction:column;gap:0.85rem;">
        <div>
          <div style="display:flex;align-items:center;gap:0.5rem;flex-wrap:wrap;">
            <h2 style="margin:0;font-size:1.15rem;">Per-User Dedicated Google Sub-Calendars</h2>
            <span class="cal-badge">Separate Sub-Calendars</span>
          </div>
          <p style="margin:0.3rem 0 0;color:var(--text-muted);font-size:0.9rem;">
            Each managed user’s personal calendar (and any Import Calendars scoped to them) mirrors into its own separate secondary Google Calendar inside your Sync Google Account — 100% separate from Main Shared Calendar in Google Calendar.
          </p>
        </div>

        <div style="display:flex;flex-direction:column;gap:0.65rem;">
          {#each userPersonalCalendars as cal (cal.id)}
            <div class="sub-box">
              <div class="account-row">
                <div style="display:flex;align-items:center;gap:0.5rem;flex-wrap:wrap;">
                  <span style="width:12px;height:12px;border-radius:999px;background:{cal.color};display:inline-block;"></span>
                  <strong>{cal.name}</strong>
                  {#if cal.google_mirror_calendar_id}
                    <span class="cal-badge">
                      Sub-Calendar: {cal.google_mirror_calendar_name || cal.google_mirror_calendar_id}
                    </span>
                  {:else}
                    <span class="cal-badge">Auto-creates on first event</span>
                  {/if}
                </div>

                {#if canAdmin && !cal.google_mirror_calendar_id && googleAccounts.length > 0}
                  <button
                    type="button"
                    class="mwap-btn"
                    disabled={busyCalId === cal.id}
                    onclick={() => provisionSubCalendar(cal)}
                  >
                    Create Google Sub-Calendar
                  </button>
                {/if}
              </div>

              <div class="account-actions">
                <label class="toggle-chip">
                  <input
                    type="checkbox"
                    checked={cal.mirror_to_google !== false}
                    disabled={busyCalId === cal.id}
                    onchange={(e) =>
                      updateUserCalendarConfig(cal, {
                        mirror_to_google: (e.currentTarget as HTMLInputElement).checked
                      })}
                  />
                  <span>Mirror to dedicated Google sub-calendar</span>
                </label>

                <label class="toggle-chip">
                  <input
                    type="checkbox"
                    checked={cal.blocks_booking !== false}
                    disabled={!canAdmin || busyCalId === cal.id}
                    onchange={(e) =>
                      updateUserCalendarConfig(cal, {
                        blocks_booking: (e.currentTarget as HTMLInputElement).checked
                      })}
                  />
                  <span>Block public booking availability</span>
                </label>

                <label style="display:inline-flex;align-items:center;gap:0.4rem;font-size:0.84rem;">
                  <span style="color:var(--text-muted);">Privacy:</span>
                  <select
                    class="mwap-input"
                    style="width:auto;min-height:34px;"
                    value={cal.privacy_mode || 'full_title'}
                    disabled={busyCalId === cal.id}
                    onchange={(e) =>
                      updateUserCalendarConfig(cal, {
                        privacy_mode: (e.currentTarget as HTMLSelectElement).value as PrivacyMode
                      })}
                  >
                    <option value="full_title">Full Title</option>
                    <option value="busy_only">Busy Only</option>
                  </select>
                </label>

                {#if canAdmin && googleCalendars.length > 0}
                  <label style="display:inline-flex;align-items:center;gap:0.4rem;font-size:0.84rem;">
                    <span style="color:var(--text-muted);">Bind Existing:</span>
                    <select
                      class="mwap-input"
                      style="width:auto;min-height:34px;max-width:210px;"
                      value={cal.google_mirror_calendar_id || ''}
                      disabled={busyCalId === cal.id}
                      onchange={(e) => {
                        const gid = (e.currentTarget as HTMLSelectElement).value;
                        const found = googleCalendars.find((g) => g.id === gid);
                        if (gid) {
                          void updateUserCalendarConfig(cal, {
                            google_mirror_calendar_id: gid,
                            google_mirror_calendar_name: found?.summary || gid
                          });
                        }
                      }}
                    >
                      <option value="">Auto-provision new…</option>
                      {#each googleCalendars as gcal (gcal.id)}
                        <option value={gcal.id}>{gcal.summary}</option>
                      {/each}
                    </select>
                  </label>
                {/if}
              </div>
            </div>
          {/each}
        </div>
      </section>
    {/if}

    <!-- SECTION 3: IMPORT CALENDARS — STRICT ONE-WAY PULL (M365 / ICS FEEDS + READ-ONLY GOOGLE) -->
    <section class="mwap-card" style="padding:1.25rem;display:flex;flex-direction:column;gap:0.9rem;">
      <div>
        <div style="display:flex;align-items:center;gap:0.5rem;flex-wrap:wrap;">
          <h2 style="margin:0;font-size:1.15rem;">Import Calendars (Strict One-Way Pull)</h2>
          <span class="cal-badge import-badge">One-Way Import Only</span>
        </div>
        <p style="margin:0.3rem 0 0;color:var(--text-muted);font-size:0.9rem;">
          Pull external work calendars (M365 published ICS URLs or read-only calendars) strictly one-way — never writing back to the source. Scope each feed to Main Shared Calendar or any user’s dedicated personal calendar &amp; Google sub-calendar.
        </p>
      </div>

      {#if icsMsg}
        <p style="margin:0;font-size:0.88rem;color:var(--accent);font-weight:500;">{icsMsg}</p>
      {/if}

      <form class="form-grid" onsubmit={addICSFeed}>
        <input class="mwap-input" required placeholder="Import name (e.g. Work M365)" bind:value={newFeedName} />
        <input class="mwap-input" type="url" required placeholder="Published ICS URL (https://...)" bind:value={newFeedURL} />

        <label class="field">
          <span>Target User / Calendar</span>
          <select class="mwap-input" bind:value={newFeedTargetCal}>
            <option value="main">Main Shared Calendar</option>
            {#each userPersonalCalendars as cal (cal.id)}
              <option value={cal.id}>{cal.name}</option>
            {/each}
          </select>
        </label>

        <label class="field">
          <span>Privacy Mode</span>
          <select class="mwap-input" bind:value={newFeedPrivacy}>
            <option value="busy_only">Busy Only (mask titles)</option>
            <option value="full_title">Full Event Titles</option>
          </select>
        </label>

        <input class="mwap-input" placeholder="Busy label (default: Busy — Work)" bind:value={newFeedLabel} />

        <div style="display:flex;flex-direction:column;gap:0.4rem;">
          <label class="toggle-chip">
            <input type="checkbox" bind:checked={newFeedMirror} />
            <span>Mirror to dedicated Google sub-calendar</span>
          </label>
          <label class="toggle-chip">
            <input type="checkbox" bind:checked={newFeedBlocksBooking} />
            <span>Block public booking availability</span>
          </label>
        </div>

        <div>
          <button type="submit" class="mwap-btn mwap-btn-primary">Add Import Calendar</button>
        </div>
      </form>

      {#if icsFeeds.length > 0}
        <div style="display:flex;flex-direction:column;gap:0.6rem;">
          {#each icsFeeds as feed (feed.id)}
            <div class="sub-box">
              {#if editingFeedId === feed.id}
                <form class="form-grid" onsubmit={saveEditFeed}>
                  <input class="mwap-input" required placeholder="Import name" bind:value={editFeedName} />
                  <input class="mwap-input" type="url" placeholder="New ICS URL (leave blank to keep current)" bind:value={editFeedURL} />
                  <label class="field">
                    <span>Target User / Calendar</span>
                    <select class="mwap-input" bind:value={editFeedTargetCal}>
                      <option value="main">Main Shared Calendar</option>
                      {#each userPersonalCalendars as cal (cal.id)}
                        <option value={cal.id}>{cal.name}</option>
                      {/each}
                    </select>
                  </label>
                  <label class="field">
                    <span>Privacy Mode</span>
                    <select class="mwap-input" bind:value={editFeedPrivacy}>
                      <option value="busy_only">Busy Only</option>
                      <option value="full_title">Full Title</option>
                    </select>
                  </label>
                  <input class="mwap-input" placeholder="Busy label" bind:value={editFeedLabel} />
                  <div style="display:flex;flex-direction:column;gap:0.4rem;">
                    <label class="toggle-chip">
                      <input type="checkbox" bind:checked={editFeedMirror} />
                      <span>Mirror to dedicated Google sub-calendar</span>
                    </label>
                    <label class="toggle-chip">
                      <input type="checkbox" bind:checked={editFeedBlocksBooking} />
                      <span>Block public booking availability</span>
                    </label>
                  </div>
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
                      <span class="cal-badge import-badge">One-Way Import</span>
                      <span class="cal-badge">→ {calendarLabelById(feed.target_calendar_id)}</span>
                      <span class="cal-badge">{feed.privacy_mode === 'busy_only' ? 'Busy Only' : 'Full Title'}</span>
                      {#if feed.mirror_to_google || feed.push_to_google}
                        <span class="cal-badge">Mirrors → Google</span>
                      {/if}
                      {#if feed.blocks_booking !== false}
                        <span class="cal-badge">Blocks Bookings</span>
                      {/if}
                    </div>
                    {#if feed.last_fetched_at}
                      <div style="font-size:0.78rem;color:var(--text-muted);margin-top:0.2rem;">
                        Last pulled: {new Date(feed.last_fetched_at).toLocaleString()}
                      </div>
                    {/if}
                    {#if feed.last_error}
                      <div style="font-size:0.78rem;color:var(--danger);">Error: {feed.last_error}</div>
                    {/if}
                  </div>
                  <div style="display:flex;gap:0.4rem;flex-wrap:wrap;">
                    <button type="button" class="mwap-btn" disabled={busyFeedId === feed.id} onclick={() => syncFeed(feed.id)}>
                      Pull Now
                    </button>
                    <button type="button" class="mwap-btn" disabled={busyFeedId === feed.id} onclick={() => toggleFeedPrivacy(feed)}>
                      {feed.privacy_mode === 'busy_only' ? 'Full Title' : 'Busy Only'}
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

      {#if googleAccounts.length > 1 && canAdmin}
        <hr style="border:0;border-top:1px solid var(--border);margin:0.25rem 0;" />
        <div>
          <h3 style="margin:0 0 0.25rem;font-size:1rem;">Read-Only Google Import Accounts</h3>
          <p style="margin:0;font-size:0.84rem;color:var(--text-muted);">
            Secondary connected Google accounts can pull one-way into any user’s calendar without ever writing back to that work Google account.
          </p>
        </div>
        <div style="display:flex;flex-direction:column;gap:0.5rem;">
          {#each googleAccounts.filter((a) => a.id !== syncAccountId) as acct (acct.id)}
            <div class="sub-box account-row">
              <div>
                <strong>{acct.google_email}</strong>
                <span class="cal-badge import-badge" style="margin-left:0.4rem;">One-Way Google Import</span>
              </div>
              <div class="account-actions">
                <select
                  class="mwap-input"
                  style="width:auto;min-height:34px;"
                  value={acct.target_calendar_id || 'main'}
                  disabled={busyAccountId === acct.id}
                  onchange={(e) =>
                    updateGoogleAccount(acct, {
                      sync_mode: 'one_way_import',
                      target_calendar_id: (e.currentTarget as HTMLSelectElement).value
                    })}
                >
                  <option value="main">→ Main Shared Calendar</option>
                  {#each userPersonalCalendars as cal (cal.id)}
                    <option value={cal.id}>→ {cal.name}</option>
                  {/each}
                </select>
                <label class="toggle-chip">
                  <input
                    type="checkbox"
                    checked={acct.sync_calendar}
                    disabled={busyAccountId === acct.id}
                    onchange={(e) =>
                      updateGoogleAccount(acct, {
                        sync_mode: 'one_way_import',
                        sync_calendar: (e.currentTarget as HTMLInputElement).checked
                      })}
                  />
                  <span>Enable One-Way Pull</span>
                </label>
              </div>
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
  :global(.cal-badge.sync-badge) {
    background: var(--accent-soft);
    color: var(--accent);
    border: 1px solid var(--accent);
  }
  :global(.cal-badge.import-badge) {
    background: var(--surface);
    border: 1px solid var(--border);
  }
  @media (max-width: 760px) {
    .form-grid {
      grid-template-columns: 1fr;
    }
  }
</style>
