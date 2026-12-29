<script lang="ts">
  import {
    calendarStore,
    calFetch,
    formatDateHeading,
    formatTimeShort,
    type CalendarEvent
  } from '$lib/calendar.svelte';

  export interface PreviewCandidate {
    id?: string;
    selected?: boolean;
    title: string;
    kind?: string;
    start_at: string;
    end_at: string;
    all_day?: boolean;
    location?: string;
    description?: string;
    rrule?: string;
    confidence: number;
    conflict_warning?: string;
    source?: string;
    source_subject?: string;
    source_snippet?: string;
    status?: string;
  }

  let {
    mode = 'screenshot',
    items = $bindable<PreviewCandidate[]>([]),
    busyId = '',
    onApprove,
    onDismiss
  }: {
    mode: 'screenshot' | 'gmail';
    items: PreviewCandidate[];
    busyId?: string;
    onApprove?: (id: string) => void;
    onDismiss?: (id: string) => void;
  } = $props();

  let previewMode = $state<'calendar' | 'list'>('calendar');
  let weekAnchor = $state<Date>(new Date());
  let focusedIndex = $state<number>(0);
  let existingEvents = $state<CalendarEvent[]>([]);
  let loadingExisting = $state(false);
  let lastAutoAnchorKey = $state('');

  const tz = $derived(calendarStore.timezone);

  function safeDate(iso: string): Date {
    const d = new Date(iso);
    return Number.isNaN(d.getTime()) ? new Date() : d;
  }

  function dateKey(d: Date): string {
    return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`;
  }

  function startOfWeek(d: Date): Date {
    return new Date(d.getFullYear(), d.getMonth(), d.getDate() - d.getDay());
  }

  // Jump week grid automatically to the earliest candidate when a fresh batch arrives.
  $effect(() => {
    if (items.length === 0) return;
    const key = items.map((it) => it.id || `${it.title}:${it.start_at}`).join('|');
    if (key === lastAutoAnchorKey) return;
    lastAutoAnchorKey = key;
    const sorted = [...items].sort(
      (a, b) => safeDate(a.start_at).getTime() - safeDate(b.start_at).getTime()
    );
    weekAnchor = safeDate(sorted[0].start_at);
    focusedIndex = 0;
  });

  const weekDays = $derived.by(() => {
    const start = startOfWeek(weekAnchor);
    return Array.from(
      { length: 7 },
      (_, i) => new Date(start.getFullYear(), start.getMonth(), start.getDate() + i)
    );
  });

  const weekLabel = $derived.by(() => {
    const first = weekDays[0];
    const last = weekDays[6];
    return `${first.toLocaleDateString(undefined, { month: 'short', day: 'numeric' })} – ${last.toLocaleDateString(undefined, { month: 'short', day: 'numeric', year: 'numeric' })}`;
  });

  // Load existing calendar events for the visible preview week so overlaps are immediately visible.
  $effect(() => {
    if (previewMode !== 'calendar' || !calendarStore.authenticated) return;
    const start = weekDays[0];
    const end = new Date(weekDays[6].getFullYear(), weekDays[6].getMonth(), weekDays[6].getDate() + 1);
    let cancelled = false;
    loadingExisting = true;
    const params = new URLSearchParams({
      start: start.toISOString(),
      end: end.toISOString()
    });
    void calendarStore.actAsUserId;
    calFetch<{ events: CalendarEvent[] }>(`/api/calendar/events?${params.toString()}`)
      .then((res) => {
        if (!cancelled) existingEvents = res.events || [];
      })
      .catch(() => {
        if (!cancelled) existingEvents = [];
      })
      .finally(() => {
        if (!cancelled) loadingExisting = false;
      });
    return () => {
      cancelled = true;
    };
  });

  const existingByDay = $derived.by(() => {
    const map = new Map<string, CalendarEvent[]>();
    for (const ev of existingEvents) {
      const k = dateKey(safeDate(ev.start_at));
      const list = map.get(k) || [];
      list.push(ev);
      map.set(k, list);
    }
    return map;
  });

  const candidatesByDay = $derived.by(() => {
    const map = new Map<string, { item: PreviewCandidate; index: number }[]>();
    items.forEach((item, index) => {
      const k = dateKey(safeDate(item.start_at));
      const list = map.get(k) || [];
      list.push({ item, index });
      map.set(k, list);
    });
    return map;
  });

  const focusedItem = $derived(items[focusedIndex] ?? items[0] ?? null);

  function shiftWeek(delta: number) {
    weekAnchor = new Date(
      weekAnchor.getFullYear(),
      weekAnchor.getMonth(),
      weekAnchor.getDate() + delta * 7
    );
  }

  function jumpToCandidate(idx: number) {
    focusedIndex = idx;
    const it = items[idx];
    if (it) {
      weekAnchor = safeDate(it.start_at);
    }
  }
</script>

<div class="preview-shell">
  <div class="preview-bar">
    <div class="cal-seg" role="tablist" aria-label="Preview view mode">
      <button
        type="button"
        role="tab"
        aria-selected={previewMode === 'calendar'}
        class:active={previewMode === 'calendar'}
        onclick={() => (previewMode = 'calendar')}
      >
        Calendar View
      </button>
      <button
        type="button"
        role="tab"
        aria-selected={previewMode === 'list'}
        class:active={previewMode === 'list'}
        onclick={() => (previewMode = 'list')}
      >
        List View
      </button>
    </div>

    {#if previewMode === 'calendar'}
      <div class="week-nav">
        <button type="button" class="mwap-btn" aria-label="Previous week" onclick={() => shiftWeek(-1)}>←</button>
        <span class="week-label">{weekLabel}</span>
        <button type="button" class="mwap-btn" aria-label="Next week" onclick={() => shiftWeek(1)}>→</button>
      </div>
    {/if}
  </div>

  {#if previewMode === 'calendar'}
    {#if items.length > 0}
      <div class="jump-strip" aria-label="Candidate events">
        {#each items as item, idx (item.id || idx)}
          <button
            type="button"
            class="jump-pill"
            class:active={idx === focusedIndex}
            class:conflict={Boolean(item.conflict_warning)}
            class:unselected={mode === 'screenshot' && item.selected === false}
            onclick={() => jumpToCandidate(idx)}
          >
            <span>{safeDate(item.start_at).toLocaleDateString(undefined, { month: 'short', day: 'numeric' })}</span>
            <strong>{item.title}</strong>
          </button>
        {/each}
      </div>
    {/if}

    <div class="legend">
      <span class="legend-item"><span class="swatch existing"></span> Existing calendar events</span>
      <span class="legend-item"><span class="swatch candidate"></span> Candidate to import / approve</span>
      {#if loadingExisting}
        <span style="color:var(--text-muted);font-size:0.78rem;">Checking schedule overlaps…</span>
      {/if}
    </div>

    <div class="preview-week-grid">
      {#each weekDays as day (dateKey(day))}
        {@const k = dateKey(day)}
        {@const dayExisting = existingByDay.get(k) || []}
        {@const dayCands = candidatesByDay.get(k) || []}
        <div class="preview-day">
          <div class="preview-day-head">
            <strong>{day.toLocaleDateString(undefined, { weekday: 'short', month: 'short', day: 'numeric' })}</strong>
          </div>
          <div class="preview-day-body">
            {#each dayExisting as ev (ev.occurrence_id || ev.id)}
              <div class="existing-chip" title="{ev.title} ({ev.source_calendar_name || 'Calendar'})">
                <span class="chip-time">
                  {ev.all_day ? 'All day' : `${formatTimeShort(ev.start_at, tz)}–${formatTimeShort(ev.end_at, tz)}`}
                </span>
                <span class="chip-title">{ev.title}</span>
              </div>
            {/each}

            {#each dayCands as entry (entry.item.id || entry.index)}
              <button
                type="button"
                class="cand-chip"
                class:focused={entry.index === focusedIndex}
                class:conflict={Boolean(entry.item.conflict_warning)}
                class:unselected={mode === 'screenshot' && entry.item.selected === false}
                onclick={() => (focusedIndex = entry.index)}
              >
                <span class="chip-time">
                  {entry.item.all_day
                    ? 'All day'
                    : `${formatTimeShort(entry.item.start_at, tz)}–${formatTimeShort(entry.item.end_at, tz)}`}
                </span>
                <strong class="chip-title">{entry.item.title}</strong>
                {#if entry.item.conflict_warning}
                  <span class="conflict-tag">⚠ Overlap</span>
                {/if}
              </button>
            {/each}

            {#if dayExisting.length === 0 && dayCands.length === 0}
              <span class="empty-day">Open</span>
            {/if}
          </div>
        </div>
      {/each}
    </div>

    {#if focusedItem}
      <article class="review-item focused-card">
        {#if mode === 'screenshot'}
          <div style="display:flex;align-items:center;gap:0.5rem;flex-wrap:wrap;">
            <input
              type="checkbox"
              bind:checked={items[focusedIndex].selected}
              aria-label="Include in import"
            />
            <input
              class="mwap-input"
              style="flex:1;min-width:200px;"
              bind:value={items[focusedIndex].title}
              aria-label="Event title"
            />
            <span class="cal-badge">{Math.round((focusedItem.confidence || 0.85) * 100)}% confidence</span>
          </div>
          <div class="review-grid">
            <label class="field">
              <span>Start (RFC3339)</span>
              <input class="mwap-input" bind:value={items[focusedIndex].start_at} />
            </label>
            <label class="field">
              <span>End (RFC3339)</span>
              <input class="mwap-input" bind:value={items[focusedIndex].end_at} />
            </label>
            <label class="field">
              <span>Location</span>
              <input class="mwap-input" bind:value={items[focusedIndex].location} placeholder="Optional" />
            </label>
          </div>
          {#if focusedItem.conflict_warning}
            <div><span class="cal-badge conflict">⚠ {focusedItem.conflict_warning}</span></div>
          {/if}
        {:else}
          <div style="display:flex;justify-content:space-between;align-items:center;gap:0.5rem;flex-wrap:wrap;">
            <div style="display:flex;align-items:center;gap:0.5rem;flex-wrap:wrap;">
              <strong>{focusedItem.title}</strong>
              <span class="cal-badge">{focusedItem.source === 'gmail' ? 'Gmail Scrape' : 'AI Extract'}</span>
            </div>
            <span class="cal-badge">{Math.round((focusedItem.confidence || 0.85) * 100)}% confidence</span>
          </div>
          <div style="font-size:0.86rem;color:var(--text-muted);">
            {formatDateHeading(safeDate(focusedItem.start_at), tz)} ·
            {focusedItem.all_day
              ? 'All day'
              : `${formatTimeShort(focusedItem.start_at, tz)} – ${formatTimeShort(focusedItem.end_at, tz)}`}
            {#if focusedItem.location} · {focusedItem.location}{/if}
          </div>
          {#if focusedItem.conflict_warning}
            <div><span class="cal-badge conflict">⚠ {focusedItem.conflict_warning}</span></div>
          {/if}
          {#if focusedItem.source_subject}
            <div style="font-size:0.82rem;color:var(--text-muted);">
              <strong>Email:</strong> {focusedItem.source_subject}
            </div>
          {/if}
          {#if focusedItem.source_snippet}
            <p style="margin:0;font-size:0.82rem;color:var(--text-muted);">{focusedItem.source_snippet}</p>
          {/if}
          {#if focusedItem.status === 'pending' && focusedItem.id}
            <div style="display:flex;gap:0.5rem;flex-wrap:wrap;margin-top:0.25rem;">
              <button
                type="button"
                class="mwap-btn mwap-btn-primary"
                disabled={busyId === focusedItem.id}
                onclick={() => onApprove?.(focusedItem.id!)}
              >
                Approve (Main + Google Calendar)
              </button>
              <button
                type="button"
                class="mwap-btn"
                disabled={busyId === focusedItem.id}
                onclick={() => onDismiss?.(focusedItem.id!)}
              >
                Dismiss
              </button>
            </div>
          {/if}
        {/if}
      </article>
    {/if}
  {:else}
    <div style="display:flex;flex-direction:column;gap:0.75rem;">
      {#each items as item, idx (item.id || idx)}
        <article class="review-item">
          {#if mode === 'screenshot'}
            <div style="display:flex;align-items:center;gap:0.5rem;flex-wrap:wrap;">
              <input type="checkbox" bind:checked={item.selected} aria-label="Select event" />
              <input class="mwap-input" style="flex:1;min-width:200px;" bind:value={item.title} />
              <span class="cal-badge">{Math.round((item.confidence || 0.85) * 100)}%</span>
            </div>
            <div class="review-grid">
              <label class="field">
                <span>Start (RFC3339)</span>
                <input class="mwap-input" bind:value={item.start_at} />
              </label>
              <label class="field">
                <span>End (RFC3339)</span>
                <input class="mwap-input" bind:value={item.end_at} />
              </label>
              <label class="field">
                <span>Location</span>
                <input class="mwap-input" bind:value={item.location} placeholder="Optional" />
              </label>
            </div>
            {#if item.conflict_warning}
              <div><span class="cal-badge conflict">⚠ {item.conflict_warning}</span></div>
            {/if}
          {:else}
            <div style="display:flex;justify-content:space-between;align-items:center;gap:0.5rem;flex-wrap:wrap;">
              <div style="display:flex;align-items:center;gap:0.5rem;flex-wrap:wrap;">
                <strong>{item.title}</strong>
                <span class="cal-badge">{item.source === 'gmail' ? 'Gmail Scrape' : 'AI Extract'}</span>
              </div>
              <span class="cal-badge">{Math.round((item.confidence || 0.85) * 100)}% confidence</span>
            </div>
            <div style="font-size:0.86rem;color:var(--text-muted);">
              {formatDateHeading(safeDate(item.start_at), tz)} ·
              {item.all_day
                ? 'All day'
                : `${formatTimeShort(item.start_at, tz)} – ${formatTimeShort(item.end_at, tz)}`}
              {#if item.location} · {item.location}{/if}
            </div>
            {#if item.conflict_warning}
              <div><span class="cal-badge conflict">⚠ {item.conflict_warning}</span></div>
            {/if}
            {#if item.source_subject}
              <div style="font-size:0.82rem;color:var(--text-muted);">
                <strong>Email:</strong> {item.source_subject}
              </div>
            {/if}
            {#if item.source_snippet}
              <p style="margin:0;font-size:0.82rem;color:var(--text-muted);">{item.source_snippet}</p>
            {/if}
            {#if item.status === 'pending' && item.id}
              <div style="display:flex;gap:0.5rem;flex-wrap:wrap;margin-top:0.25rem;">
                <button
                  type="button"
                  class="mwap-btn mwap-btn-primary"
                  disabled={busyId === item.id}
                  onclick={() => onApprove?.(item.id!)}
                >
                  Approve (Main + Google Calendar)
                </button>
                <button
                  type="button"
                  class="mwap-btn"
                  disabled={busyId === item.id}
                  onclick={() => onDismiss?.(item.id!)}
                >
                  Dismiss
                </button>
              </div>
            {/if}
          {/if}
        </article>
      {/each}
    </div>
  {/if}
</div>

<style>
  .preview-shell {
    display: flex;
    flex-direction: column;
    gap: 0.75rem;
  }
  .preview-bar {
    display: flex;
    justify-content: space-between;
    align-items: center;
    gap: 0.65rem;
    flex-wrap: wrap;
  }
  .week-nav {
    display: inline-flex;
    align-items: center;
    gap: 0.45rem;
  }
  .week-label {
    font-size: 0.88rem;
    font-weight: 600;
  }
  .jump-strip {
    display: flex;
    flex-wrap: wrap;
    gap: 0.4rem;
  }
  .jump-pill {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    padding: 0.28rem 0.6rem;
    border-radius: 999px;
    border: 1px solid var(--border);
    background: var(--surface);
    color: var(--text);
    font-size: 0.78rem;
    cursor: pointer;
  }
  .jump-pill.active {
    border-color: var(--accent);
    background: var(--accent-soft);
  }
  .jump-pill.conflict {
    border-color: var(--danger, #dc2626);
  }
  .jump-pill.unselected {
    opacity: 0.5;
  }
  .legend {
    display: flex;
    flex-wrap: wrap;
    gap: 0.9rem;
    align-items: center;
    font-size: 0.78rem;
    color: var(--text-muted);
  }
  .legend-item {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
  }
  .swatch {
    width: 12px;
    height: 12px;
    border-radius: 3px;
    display: inline-block;
  }
  .swatch.existing {
    background: var(--surface-2);
    border: 1px solid var(--border);
  }
  .swatch.candidate {
    background: var(--accent-soft);
    border: 1.5px dashed var(--accent);
  }
  .preview-week-grid {
    display: grid;
    grid-template-columns: repeat(7, minmax(0, 1fr));
    gap: 0.45rem;
  }
  .preview-day {
    border: 1px solid var(--border);
    border-radius: var(--r-md);
    background: var(--surface);
    padding: 0.5rem;
    min-height: 145px;
    display: flex;
    flex-direction: column;
    gap: 0.35rem;
    min-width: 0;
  }
  .preview-day-head {
    font-size: 0.78rem;
    padding-bottom: 0.25rem;
    border-bottom: 1px solid var(--border-subtle, var(--border));
  }
  .preview-day-body {
    display: flex;
    flex-direction: column;
    gap: 0.3rem;
    min-width: 0;
  }
  .existing-chip {
    display: flex;
    flex-direction: column;
    padding: 0.25rem 0.35rem;
    border-radius: 6px;
    border: 1px solid var(--border);
    background: var(--surface-2);
    opacity: 0.78;
    font-size: 0.72rem;
    min-width: 0;
  }
  .cand-chip {
    display: flex;
    flex-direction: column;
    gap: 0.1rem;
    text-align: left;
    padding: 0.32rem 0.4rem;
    border-radius: 6px;
    border: 1.5px dashed var(--accent);
    background: var(--accent-soft);
    color: var(--text);
    font-size: 0.74rem;
    cursor: pointer;
    min-width: 0;
  }
  .cand-chip.focused {
    outline: 2px solid var(--accent);
    outline-offset: 1px;
  }
  .cand-chip.conflict {
    border-color: var(--danger, #dc2626);
  }
  .cand-chip.unselected {
    opacity: 0.45;
  }
  .chip-time {
    font-size: 0.68rem;
    color: var(--text-muted);
  }
  .chip-title {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .conflict-tag {
    font-size: 0.68rem;
    color: var(--danger, #dc2626);
    font-weight: 600;
  }
  .empty-day {
    font-size: 0.74rem;
    color: var(--text-muted);
    opacity: 0.65;
  }
  .review-item {
    border: 1px solid var(--border);
    border-radius: var(--r-md);
    padding: 0.85rem;
    background: var(--surface-2);
    display: flex;
    flex-direction: column;
    gap: 0.6rem;
  }
  .focused-card {
    border-color: var(--accent);
  }
  .review-grid {
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
    gap: 0.5rem;
  }
  .field {
    display: flex;
    flex-direction: column;
    gap: 0.25rem;
    font-size: 0.8rem;
    color: var(--text-muted);
  }
  @media (max-width: 960px) {
    .preview-week-grid {
      grid-template-columns: repeat(2, minmax(0, 1fr));
    }
  }
  @media (max-width: 640px) {
    .preview-week-grid,
    .review-grid {
      grid-template-columns: 1fr;
    }
  }
</style>
