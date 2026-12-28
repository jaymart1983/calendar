<script lang="ts">
  import { apiFetch } from '@mwap/ui';
  import { calendarStore, formatDateHeading, formatTimeShort } from '$lib/calendar.svelte';

  interface TriageItem {
    id: string;
    source: string;
    source_subject?: string;
    source_snippet?: string;
    title: string;
    location?: string;
    start_at: string;
    end_at: string;
    confidence: number;
    conflict_warning?: string;
    status: string;
  }

  let items = $state<TriageItem[]>([]);
  let loading = $state(true);
  let busyId = $state('');

  async function loadItems() {
    if (!calendarStore.isHousehold) {
      loading = false;
      return;
    }
    loading = true;
    try {
      const res = await apiFetch<{ items: TriageItem[] }>('/api/calendar/triage?status=pending');
      items = res.items || [];
    } finally {
      loading = false;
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
    void loadItems();
  });
</script>

<section class="cal-page">
  <header class="cal-header">
    <div>
      <h1 style="margin:0;">AI Triage Inbox</h1>
      <p style="margin:0.25rem 0 0;color:var(--text-muted);">
        Review AI-extracted schedule items before adding them to the household calendar.
      </p>
    </div>
  </header>

  {#if loading}
    <div class="mwap-card" style="padding:1.5rem;color:var(--text-muted);">Loading triage items…</div>
  {:else if items.length === 0}
    <div class="mwap-card" style="padding:1.5rem;color:var(--text-muted);">
      No pending AI schedule suggestions right now.
    </div>
  {:else}
    {#each items as item (item.id)}
      <article class="mwap-card" style="padding:1rem;display:flex;flex-direction:column;gap:0.5rem;">
        <div style="display:flex;justify-content:space-between;align-items:center;gap:0.5rem;flex-wrap:wrap;">
          <strong>{item.title}</strong>
          <span class="cal-badge">{Math.round(item.confidence * 100)}% confidence</span>
        </div>
        <div style="font-size:0.88rem;color:var(--text-muted);">
          {formatDateHeading(new Date(item.start_at), calendarStore.timezone)} ·
          {formatTimeShort(item.start_at, calendarStore.timezone)} – {formatTimeShort(item.end_at, calendarStore.timezone)}
          {#if item.location} · {item.location}{/if}
        </div>
        {#if item.conflict_warning}
          <div class="cal-badge conflict">Conflict: {item.conflict_warning}</div>
        {/if}
        {#if item.source_subject}
          <div style="font-size:0.82rem;color:var(--text-muted);">Source: {item.source_subject}</div>
        {/if}
        <div style="display:flex;gap:0.5rem;margin-top:0.25rem;">
          <button type="button" class="mwap-btn mwap-btn-primary" disabled={busyId === item.id} onclick={() => approve(item.id)}>
            Approve &amp; Add
          </button>
          <button type="button" class="mwap-btn" disabled={busyId === item.id} onclick={() => dismiss(item.id)}>
            Dismiss
          </button>
        </div>
      </article>
    {/each}
  {/if}
</section>
