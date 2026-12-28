<script lang="ts">
  import { apiFetch } from '@mwap/ui';
  import { calendarStore, formatDateHeading, formatTimeShort } from '$lib/calendar.svelte';

  interface TriageItem {
    id: string;
    source: string;
    source_subject?: string;
    source_snippet?: string;
    title: string;
    description?: string;
    location?: string;
    start_at: string;
    end_at: string;
    confidence: number;
    conflict_warning?: string;
    status: string;
  }

  let statusFilter = $state<'pending' | 'approved' | 'dismissed'>('pending');
  let items = $state<TriageItem[]>([]);
  let loading = $state(true);
  let scanning = $state(false);
  let scanNote = $state('');
  let busyId = $state('');

  async function loadItems() {
    if (!calendarStore.isHousehold) {
      loading = false;
      return;
    }
    loading = true;
    try {
      const res = await apiFetch<{ items: TriageItem[] }>(
        `/api/calendar/triage?status=${encodeURIComponent(statusFilter)}`
      );
      items = res.items || [];
    } finally {
      loading = false;
    }
  }

  async function scanGmail() {
    if (scanning) return;
    scanning = true;
    scanNote = '';
    try {
      const res = await apiFetch<{ new_triage_items: number }>('/api/calendar/triage/scan', {
        method: 'POST'
      });
      scanNote = `Gmail scan finished: ${res.new_triage_items || 0} new suggestion(s) found.`;
      statusFilter = 'pending';
      await loadItems();
      await calendarStore.refresh();
    } catch (err) {
      scanNote = err instanceof Error ? err.message : 'Gmail scan failed (connect Google in Settings first).';
    } finally {
      scanning = false;
    }
  }

  async function approve(id: string) {
    busyId = id;
    try {
      await apiFetch(`/api/calendar/triage/${encodeURIComponent(id)}/approve`, { method: 'POST' });
      await loadItems();
      await calendarStore.refresh();
    } finally {
      busyId = '';
    }
  }

  async function dismiss(id: string) {
    busyId = id;
    try {
      await apiFetch(`/api/calendar/triage/${encodeURIComponent(id)}/dismiss`, { method: 'POST' });
      await loadItems();
      await calendarStore.refresh();
    } finally {
      busyId = '';
    }
  }

  $effect(() => {
    void statusFilter;
    void calendarStore.isHousehold;
    void loadItems();
  });
</script>

<section class="cal-page">
  <header class="cal-header">
    <div>
      <h1 style="margin:0;">AI Triage Inbox</h1>
      <p style="margin:0.25rem 0 0;color:var(--text-muted);">
        Review schedule items detected from Gmail and screenshots before committing to the household &amp; Google Calendar.
      </p>
    </div>

    {#if calendarStore.isHousehold}
      <div class="cal-toolbar">
        <div class="cal-seg" role="tablist" aria-label="Triage status filter">
          {#each ['pending', 'approved', 'dismissed'] as st (st)}
            <button
              type="button"
              role="tab"
              aria-selected={statusFilter === st}
              class:active={statusFilter === st}
              onclick={() => (statusFilter = st as 'pending' | 'approved' | 'dismissed')}
            >
              {st[0].toUpperCase() + st.slice(1)}
            </button>
          {/each}
        </div>
        <button type="button" class="mwap-btn mwap-btn-primary" disabled={scanning} onclick={scanGmail}>
          {scanning ? 'Scanning Gmail…' : 'Scan Gmail Now'}
        </button>
      </div>
    {/if}
  </header>

  {#if scanNote}
    <div class="mwap-card" style="padding:0.75rem 1rem;color:var(--text-muted);">{scanNote}</div>
  {/if}

  {#if !calendarStore.isHousehold}
    <div class="mwap-card" style="padding:1.25rem;color:var(--text-muted);">
      AI Triage Inbox is restricted to household members.
    </div>
  {:else if loading}
    <div class="mwap-card" style="padding:1.5rem;color:var(--text-muted);">Loading triage items…</div>
  {:else if items.length === 0}
    <div class="mwap-card" style="padding:1.5rem;color:var(--text-muted);">
      No {statusFilter} AI schedule suggestions.
    </div>
  {:else}
    {#each items as item (item.id)}
      <article class="mwap-card" style="padding:1rem;display:flex;flex-direction:column;gap:0.5rem;">
        <div style="display:flex;justify-content:space-between;align-items:center;gap:0.5rem;flex-wrap:wrap;">
          <div style="display:flex;align-items:center;gap:0.5rem;flex-wrap:wrap;">
            <strong>{item.title}</strong>
            <span class="cal-badge">{item.source === 'gmail' ? 'Gmail AI' : 'Screenshot AI'}</span>
          </div>
          <span class="cal-badge">{Math.round(item.confidence * 100)}% confidence</span>
        </div>
        <div style="font-size:0.88rem;color:var(--text-muted);">
          {formatDateHeading(new Date(item.start_at), calendarStore.timezone)} ·
          {formatTimeShort(item.start_at, calendarStore.timezone)} – {formatTimeShort(item.end_at, calendarStore.timezone)}
          {#if item.location} · {item.location}{/if}
        </div>
        {#if item.conflict_warning}
          <div>
            <span class="cal-badge conflict">⚠ {item.conflict_warning}</span>
          </div>
        {/if}
        {#if item.source_subject}
          <div style="font-size:0.82rem;color:var(--text-muted);">
            <strong>Email:</strong> {item.source_subject}
          </div>
        {/if}
        {#if item.source_snippet}
          <p style="margin:0;font-size:0.82rem;color:var(--text-muted);">{item.source_snippet}</p>
        {/if}
        {#if item.status === 'pending'}
          <div style="display:flex;gap:0.5rem;margin-top:0.25rem;">
            <button type="button" class="mwap-btn mwap-btn-primary" disabled={busyId === item.id} onclick={() => approve(item.id)}>
              Approve &amp; Add to Calendar
            </button>
            <button type="button" class="mwap-btn" disabled={busyId === item.id} onclick={() => dismiss(item.id)}>
              Dismiss
            </button>
          </div>
        {/if}
      </article>
    {/each}
  {/if}
</section>
