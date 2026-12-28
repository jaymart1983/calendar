<script lang="ts">
  import { apiFetch, Dialog } from '@mwap/ui';
  import {
    calendarStore,
    formatDateHeading,
    formatTimeShort,
    SOURCE_LABELS,
    toLocalDateInput,
    type CalendarEvent,
    type EventSource
  } from '$lib/calendar.svelte';

  type ViewMode = 'month' | 'week' | 'day' | 'agenda';

  let view = $state<ViewMode>('month');
  let anchor = $state(new Date());
  let sourceFilter = $state<string>('');
  let showContributorOverlay = $state(false);
  let events = $state<CalendarEvent[]>([]);
  let contribBlocks = $state<
    Array<{
      id: string;
      contributor_user_id: string;
      contributor_name?: string;
      title: string;
      kind: string;
      start_at: string;
      end_at: string;
    }>
  >([]);
  let contributors = $state<Array<{ user_id: string; display_name: string; email: string }>>([]);
  let loading = $state(true);
  let errorMsg = $state('');

  // Shift request modal state
  let shiftModalOpen = $state(false);
  let shiftContribId = $state('');
  let shiftTitle = $state('Babysitting Shift');
  let shiftLocation = $state('');
  let shiftNotes = $state('');
  let shiftStart = $state('');
  let shiftEnd = $state('');
  let shiftSaving = $state(false);

  // Create / edit modal state
  let modalOpen = $state(false);
  let editingId = $state('');
  let formTitle = $state('');
  let formLocation = $state('');
  let formDescription = $state('');
  let formStart = $state('');
  let formEnd = $state('');
  let formAllDay = $state(false);
  let formRRule = $state('');
  let saving = $state(false);

  const tz = $derived(calendarStore.timezone);

  function rangeForView(mode: ViewMode, d: Date): { start: Date; end: Date } {
    const y = d.getFullYear();
    const m = d.getMonth();
    const day = d.getDate();
    if (mode === 'month') {
      const first = new Date(y, m, 1);
      const start = new Date(y, m, 1 - first.getDay());
      const end = new Date(start.getFullYear(), start.getMonth(), start.getDate() + 42);
      return { start, end };
    }
    if (mode === 'week') {
      const start = new Date(y, m, day - d.getDay());
      const end = new Date(start.getFullYear(), start.getMonth(), start.getDate() + 7);
      return { start, end };
    }
    if (mode === 'day') {
      const start = new Date(y, m, day);
      const end = new Date(y, m, day + 1);
      return { start, end };
    }
    const start = new Date(y, m, day);
    const end = new Date(y, m, day + 30);
    return { start, end };
  }

  async function loadEvents() {
    if (!calendarStore.isHousehold) {
      loading = false;
      return;
    }
    loading = true;
    errorMsg = '';
    const { start, end } = rangeForView(view, anchor);
    try {
      const params = new URLSearchParams({
        start: start.toISOString(),
        end: end.toISOString()
      });
      if (sourceFilter) params.set('source', sourceFilter);
      const res = await apiFetch<{ events: CalendarEvent[] }>(`/api/calendar/events?${params.toString()}`);
      events = res.events || [];
      if (showContributorOverlay) {
        try {
          const [ov, cl] = await Promise.all([
            apiFetch<{ availability: typeof contribBlocks }>(
              `/api/calendar/contributors/availability?start=${encodeURIComponent(start.toISOString())}&end=${encodeURIComponent(end.toISOString())}`
            ),
            apiFetch<{ contributors: typeof contributors }>('/api/calendar/contributors')
          ]);
          contribBlocks = ov.availability || [];
          contributors = cl.contributors || [];
        } catch {
          contribBlocks = [];
        }
      } else {
        contribBlocks = [];
      }
    } catch (err) {
      errorMsg = err instanceof Error ? err.message : 'Failed to load events';
    } finally {
      loading = false;
    }
  }

  $effect(() => {
    void view;
    void anchor;
    void sourceFilter;
    void showContributorOverlay;
    void calendarStore.isHousehold;
    void loadEvents();
  });

  async function openShiftModal() {
    if (contributors.length === 0) {
      try {
        const cl = await apiFetch<{ contributors: typeof contributors }>('/api/calendar/contributors');
        contributors = cl.contributors || [];
      } catch {
        contributors = [];
      }
    }
    const start = new Date(anchor);
    start.setHours(18, 0, 0, 0);
    const end = new Date(start.getTime() + 3 * 3600 * 1000);
    shiftContribId = contributors[0]?.user_id || '';
    shiftTitle = 'Babysitting Shift';
    shiftLocation = '';
    shiftNotes = '';
    shiftStart = toLocalDateInput(start);
    shiftEnd = toLocalDateInput(end);
    shiftModalOpen = true;
  }

  async function sendShiftRequest(e: SubmitEvent) {
    e.preventDefault();
    if (!shiftContribId || shiftSaving) return;
    shiftSaving = true;
    errorMsg = '';
    try {
      await apiFetch('/api/calendar/shift-requests', {
        method: 'POST',
        body: JSON.stringify({
          contributor_user_id: shiftContribId,
          title: shiftTitle.trim() || 'Babysitting Shift',
          location: shiftLocation.trim(),
          notes: shiftNotes.trim(),
          start_at: new Date(shiftStart).toISOString(),
          end_at: new Date(shiftEnd).toISOString()
        })
      });
      shiftModalOpen = false;
    } catch (err) {
      errorMsg = err instanceof Error ? err.message : 'Failed to send shift request';
    } finally {
      shiftSaving = false;
    }
  }

  function shiftPeriod(delta: number) {
    const d = new Date(anchor);
    if (view === 'month') d.setMonth(d.getMonth() + delta);
    else if (view === 'week') d.setDate(d.getDate() + delta * 7);
    else if (view === 'day') d.setDate(d.getDate() + delta);
    else d.setDate(d.getDate() + delta * 14);
    anchor = d;
  }

  function goToday() {
    anchor = new Date();
  }

  function openNewModal(defaultDay?: Date) {
    const start = defaultDay ? new Date(defaultDay) : new Date(anchor);
    start.setHours(9, 0, 0, 0);
    const end = new Date(start.getTime() + 60 * 60 * 1000);
    editingId = '';
    formTitle = '';
    formLocation = '';
    formDescription = '';
    formStart = toLocalDateInput(start);
    formEnd = toLocalDateInput(end);
    formAllDay = false;
    formRRule = '';
    modalOpen = true;
  }

  function openEditModal(ev: CalendarEvent) {
    editingId = ev.id;
    formTitle = ev.title;
    formLocation = ev.location || '';
    formDescription = ev.description || '';
    formStart = toLocalDateInput(new Date(ev.start_at));
    formEnd = toLocalDateInput(new Date(ev.end_at));
    formAllDay = ev.all_day;
    formRRule = ev.rrule || '';
    modalOpen = true;
  }

  async function saveEvent(e: SubmitEvent) {
    e.preventDefault();
    if (!formTitle.trim() || saving) return;
    saving = true;
    errorMsg = '';
    try {
      const payload = {
        title: formTitle.trim(),
        location: formLocation.trim(),
        description: formDescription.trim(),
        start_at: new Date(formStart).toISOString(),
        end_at: new Date(formEnd).toISOString(),
        all_day: formAllDay,
        timezone: tz,
        rrule: formRRule.trim()
      };
      if (editingId) {
        await apiFetch(`/api/calendar/events/${encodeURIComponent(editingId)}`, {
          method: 'PATCH',
          body: JSON.stringify(payload)
        });
      } else {
        await apiFetch('/api/calendar/events', {
          method: 'POST',
          body: JSON.stringify(payload)
        });
      }
      modalOpen = false;
      await loadEvents();
    } catch (err) {
      errorMsg = err instanceof Error ? err.message : 'Failed to save event';
    } finally {
      saving = false;
    }
  }

  async function deleteEvent() {
    if (!editingId || saving) return;
    saving = true;
    try {
      await apiFetch(`/api/calendar/events/${encodeURIComponent(editingId)}`, { method: 'DELETE' });
      modalOpen = false;
      await loadEvents();
    } catch (err) {
      errorMsg = err instanceof Error ? err.message : 'Failed to delete event';
    } finally {
      saving = false;
    }
  }

  function dateKey(d: Date): string {
    return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`;
  }

  const eventsByDay = $derived.by(() => {
    const map = new Map<string, CalendarEvent[]>();
    for (const ev of events) {
      const k = dateKey(new Date(ev.start_at));
      const list = map.get(k) || [];
      list.push(ev);
      map.set(k, list);
    }
    return map;
  });

  const monthDays = $derived.by(() => {
    const { start } = rangeForView('month', anchor);
    return Array.from({ length: 42 }, (_, i) => new Date(start.getFullYear(), start.getMonth(), start.getDate() + i));
  });

  const weekDays = $derived.by(() => {
    const { start } = rangeForView('week', anchor);
    return Array.from({ length: 7 }, (_, i) => new Date(start.getFullYear(), start.getMonth(), start.getDate() + i));
  });

  const todayKey = $derived(dateKey(new Date()));

  const headingLabel = $derived.by(() => {
    if (view === 'month') {
      return anchor.toLocaleDateString(undefined, { month: 'long', year: 'numeric' });
    }
    if (view === 'week') {
      const first = weekDays[0];
      const last = weekDays[6];
      return `${first.toLocaleDateString(undefined, { month: 'short', day: 'numeric' })} – ${last.toLocaleDateString(undefined, { month: 'short', day: 'numeric', year: 'numeric' })}`;
    }
    if (view === 'day') return formatDateHeading(anchor, tz);
    return 'Upcoming 30 Days';
  });
</script>

<section class="cal-page">
  {#if calendarStore.isContributor}
    <div class="mwap-card" style="padding:1.5rem;">
      <h1 style="margin:0 0 0.5rem;">Contributor Schedule Portal</h1>
      <p style="color:var(--text-muted);margin:0 0 1rem;">
        Your account is scoped to your own availability and assigned babysitting shift requests.
      </p>
      <a href="/contributor" class="mwap-btn mwap-btn-primary">Open My Schedule &amp; Shifts</a>
    </div>
  {:else}
    <header class="cal-header">
      <div class="cal-toolbar">
        <button type="button" class="mwap-btn" onclick={goToday}>Today</button>
        <button type="button" class="mwap-btn" aria-label="Previous period" onclick={() => shiftPeriod(-1)}>←</button>
        <button type="button" class="mwap-btn" aria-label="Next period" onclick={() => shiftPeriod(1)}>→</button>
        <h1 style="margin:0;font-size:1.25rem;">{headingLabel}</h1>
      </div>

      <div class="cal-toolbar">
        <div class="cal-seg" role="tablist" aria-label="Calendar view">
          {#each ['month', 'week', 'day', 'agenda'] as m (m)}
            <button
              type="button"
              role="tab"
              aria-selected={view === m}
              class:active={view === m}
              onclick={() => (view = m as ViewMode)}
            >
              {m[0].toUpperCase() + m.slice(1)}
            </button>
          {/each}
        </div>

        <select class="mwap-input" style="width:auto;min-height:38px;" bind:value={sourceFilter} aria-label="Filter by source">
          <option value="">All Sources</option>
          {#each Object.entries(SOURCE_LABELS) as [k, label] (k)}
            <option value={k}>{label}</option>
          {/each}
        </select>

        <label style="display:inline-flex;align-items:center;gap:0.35rem;font-size:0.85rem;">
          <input type="checkbox" bind:checked={showContributorOverlay} />
          <span>Sitter Overlay</span>
        </label>

        <button type="button" class="mwap-btn" onclick={openShiftModal}>Request Shift</button>
        <button type="button" class="mwap-btn mwap-btn-primary" onclick={() => openNewModal()}>+ New Event</button>
      </div>
    </header>

    {#if showContributorOverlay}
      <div class="mwap-card" style="padding:0.85rem 1rem;display:flex;flex-direction:column;gap:0.4rem;">
        <strong style="font-size:0.9rem;">Contributor Availability Overlay ({contribBlocks.length})</strong>
        {#if contribBlocks.length === 0}
          <span style="font-size:0.84rem;color:var(--text-muted);">
            No contributor availability blocks in this view range. Invite babysitters in Settings.
          </span>
        {:else}
          <div style="display:flex;flex-wrap:wrap;gap:0.45rem;">
            {#each contribBlocks as blk (blk.id)}
              <span class="cal-badge">
                <span class="cal-src-dot src-babysitter"></span>
                {blk.contributor_name || 'Contributor'}: {blk.title} ({blk.kind}) ·
                {formatTimeShort(blk.start_at, tz)}–{formatTimeShort(blk.end_at, tz)}
              </span>
            {/each}
          </div>
        {/if}
      </div>
    {/if}

    {#if errorMsg}
      <div class="mwap-card" role="alert" style="border-color:var(--danger);color:var(--danger);padding:0.75rem 1rem;">
        {errorMsg}
      </div>
    {/if}

    {#if loading}
      <div class="mwap-card" style="padding:2rem;text-align:center;color:var(--text-muted);">
        Loading events…
      </div>
    {:else if view === 'month'}
      <div class="month-grid mwap-card">
        {#each ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'] as dow (dow)}
          <div class="dow-cell">{dow}</div>
        {/each}
        {#each monthDays as day (dateKey(day))}
          {@const key = dateKey(day)}
          {@const dayEvents = eventsByDay.get(key) || []}
          <div
            class="day-cell"
            class:other-month={day.getMonth() !== anchor.getMonth()}
            class:today={key === todayKey}
          >
            <div class="day-top">
              <span class="day-num">{day.getDate()}</span>
              <button
                type="button"
                class="add-mini"
                aria-label="Add event on {key}"
                onclick={() => openNewModal(day)}
              >
                +
              </button>
            </div>
            <div class="day-events">
              {#each dayEvents.slice(0, 3) as ev (ev.occurrence_id || ev.id)}
                <button type="button" class="ev-chip" class:conflict={ev.has_conflict} onclick={() => openEditModal(ev)}>
                  <span class="cal-src-dot src-{ev.source}"></span>
                  <span class="ev-chip-title">
                    {#if !ev.all_day}{formatTimeShort(ev.start_at, tz)} {/if}{ev.title}
                  </span>
                </button>
              {/each}
              {#if dayEvents.length > 3}
                <button
                  type="button"
                  class="more-link"
                  onclick={() => {
                    anchor = day;
                    view = 'day';
                  }}
                >
                  +{dayEvents.length - 3} more
                </button>
              {/if}
            </div>
          </div>
        {/each}
      </div>
    {:else if view === 'week'}
      <div class="week-grid">
        {#each weekDays as day (dateKey(day))}
          {@const key = dateKey(day)}
          {@const dayEvents = eventsByDay.get(key) || []}
          <div class="mwap-card week-col" class:today={key === todayKey}>
            <div class="week-head">
              <strong>{day.toLocaleDateString(undefined, { weekday: 'short', month: 'short', day: 'numeric' })}</strong>
              <button type="button" class="add-mini" onclick={() => openNewModal(day)}>+</button>
            </div>
            {#if dayEvents.length === 0}
              <p class="empty-note">Open</p>
            {:else}
              {#each dayEvents as ev (ev.occurrence_id || ev.id)}
                <button type="button" class="ev-card" class:conflict={ev.has_conflict} onclick={() => openEditModal(ev)}>
                  <div class="ev-meta">
                    <span class="cal-src-dot src-{ev.source}"></span>
                    <span>{ev.all_day ? 'All day' : `${formatTimeShort(ev.start_at, tz)} – ${formatTimeShort(ev.end_at, tz)}`}</span>
                  </div>
                  <strong>{ev.title}</strong>
                  {#if ev.location}
                    <span class="ev-loc">{ev.location}</span>
                  {/if}
                  {#if ev.has_conflict}
                    <span class="cal-badge conflict">Conflict</span>
                  {/if}
                </button>
              {/each}
            {/if}
          </div>
        {/each}
      </div>
    {:else if view === 'day'}
      {@const dayEvents = eventsByDay.get(dateKey(anchor)) || []}
      <div class="mwap-card agenda-list">
        {#if dayEvents.length === 0}
          <p style="color:var(--text-muted);margin:0;">No events scheduled for this day.</p>
        {:else}
          {#each dayEvents as ev (ev.occurrence_id || ev.id)}
            <button type="button" class="agenda-row" onclick={() => openEditModal(ev)}>
              <div class="agenda-time">
                {ev.all_day ? 'All day' : `${formatTimeShort(ev.start_at, tz)} – ${formatTimeShort(ev.end_at, tz)}`}
              </div>
              <div class="agenda-body">
                <div class="agenda-title">
                  <span class="cal-src-dot src-{ev.source}"></span>
                  <strong>{ev.title}</strong>
                  <span class="cal-badge">{SOURCE_LABELS[ev.source as EventSource] || ev.source}</span>
                  {#if ev.has_conflict}
                    <span class="cal-badge conflict">Conflict</span>
                  {/if}
                </div>
                {#if ev.location}
                  <div class="ev-loc">{ev.location}</div>
                {/if}
              </div>
            </button>
          {/each}
        {/if}
      </div>
    {:else}
      <div class="mwap-card agenda-list">
        {#if events.length === 0}
          <p style="color:var(--text-muted);margin:0;">No upcoming events in the next 30 days.</p>
        {:else}
          {#each events as ev (ev.occurrence_id || ev.id)}
            <button type="button" class="agenda-row" onclick={() => openEditModal(ev)}>
              <div class="agenda-time">
                <div>{formatDateHeading(new Date(ev.start_at), tz)}</div>
                <div class="ev-loc">
                  {ev.all_day ? 'All day' : `${formatTimeShort(ev.start_at, tz)} – ${formatTimeShort(ev.end_at, tz)}`}
                </div>
              </div>
              <div class="agenda-body">
                <div class="agenda-title">
                  <span class="cal-src-dot src-{ev.source}"></span>
                  <strong>{ev.title}</strong>
                  <span class="cal-badge">{SOURCE_LABELS[ev.source as EventSource] || ev.source}</span>
                  {#if ev.has_conflict}
                    <span class="cal-badge conflict">Conflict</span>
                  {/if}
                </div>
                {#if ev.location}
                  <div class="ev-loc">{ev.location}</div>
                {/if}
              </div>
            </button>
          {/each}
        {/if}
      </div>
    {/if}
  {/if}
</section>

<Dialog open={modalOpen} title={editingId ? 'Edit Event' : 'New Household Event'} onClose={() => (modalOpen = false)}>
  <form class="event-form" onsubmit={saveEvent}>
    <label class="field">
      <span>Title</span>
      <input class="mwap-input" required placeholder="Family dinner, soccer practice…" bind:value={formTitle} />
    </label>

    <div class="field-row">
      <label class="field">
        <span>Start</span>
        <input class="mwap-input" type="datetime-local" required bind:value={formStart} />
      </label>
      <label class="field">
        <span>End</span>
        <input class="mwap-input" type="datetime-local" required bind:value={formEnd} />
      </label>
    </div>

    <label class="check-line">
      <input type="checkbox" bind:checked={formAllDay} />
      <span>All-day event</span>
    </label>

    <label class="field">
      <span>Location</span>
      <input class="mwap-input" placeholder="Address or room (optional)" bind:value={formLocation} />
    </label>

    <label class="field">
      <span>Recurrence (optional RRULE)</span>
      <select class="mwap-input" bind:value={formRRule}>
        <option value="">Does not repeat</option>
        <option value="FREQ=DAILY">Daily</option>
        <option value="FREQ=WEEKLY">Weekly</option>
        <option value="FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR">Weekdays (Mon–Fri)</option>
        <option value="FREQ=MONTHLY">Monthly</option>
        <option value="FREQ=YEARLY">Yearly</option>
      </select>
    </label>

    <label class="field">
      <span>Notes</span>
      <textarea class="mwap-input" rows="3" bind:value={formDescription}></textarea>
    </label>

    <div class="modal-actions">
      {#if editingId}
        <button type="button" class="mwap-btn" style="color:var(--danger);" onclick={deleteEvent} disabled={saving}>
          Delete
        </button>
      {/if}
      <div style="margin-left:auto;display:flex;gap:0.5rem;">
        <button type="button" class="mwap-btn" onclick={() => (modalOpen = false)}>Cancel</button>
        <button type="submit" class="mwap-btn mwap-btn-primary" disabled={saving}>
          {saving ? 'Saving…' : editingId ? 'Save Changes' : 'Create Event'}
        </button>
      </div>
    </div>
  </form>
</Dialog>

<Dialog open={shiftModalOpen} title="Request Babysitting Shift" onClose={() => (shiftModalOpen = false)}>
  {#if contributors.length === 0}
    <p style="margin:0;color:var(--text-muted);">
      No contributors invited yet. Invite a babysitter in <a href="/settings#contributors">Settings</a> first.
    </p>
  {:else}
    <form class="event-form" onsubmit={sendShiftRequest}>
      <label class="field">
        <span>Contributor / Babysitter</span>
        <select class="mwap-input" required bind:value={shiftContribId}>
          {#each contributors as c (c.user_id)}
            <option value={c.user_id}>{c.display_name} ({c.email})</option>
          {/each}
        </select>
      </label>
      <label class="field">
        <span>Shift Title</span>
        <input class="mwap-input" required bind:value={shiftTitle} />
      </label>
      <div class="field-row">
        <label class="field">
          <span>Start</span>
          <input class="mwap-input" type="datetime-local" required bind:value={shiftStart} />
        </label>
        <label class="field">
          <span>End</span>
          <input class="mwap-input" type="datetime-local" required bind:value={shiftEnd} />
        </label>
      </div>
      <label class="field">
        <span>Location (optional)</span>
        <input class="mwap-input" bind:value={shiftLocation} />
      </label>
      <label class="field">
        <span>Notes</span>
        <textarea class="mwap-input" rows="2" bind:value={shiftNotes}></textarea>
      </label>
      <div class="modal-actions">
        <div style="margin-left:auto;display:flex;gap:0.5rem;">
          <button type="button" class="mwap-btn" onclick={() => (shiftModalOpen = false)}>Cancel</button>
          <button type="submit" class="mwap-btn mwap-btn-primary" disabled={shiftSaving}>
            {shiftSaving ? 'Sending…' : 'Send Shift Request'}
          </button>
        </div>
      </div>
    </form>
  {/if}
</Dialog>

<style>
  .month-grid {
    display: grid;
    grid-template-columns: repeat(7, minmax(0, 1fr));
    overflow: hidden;
    padding: 0;
  }
  .dow-cell {
    padding: 0.5rem;
    font-size: 0.78rem;
    font-weight: 700;
    color: var(--text-muted);
    text-align: center;
    border-bottom: 1px solid var(--border);
    background: var(--surface-2);
  }
  .day-cell {
    min-height: 108px;
    padding: 0.4rem;
    border-right: 1px solid var(--border-subtle, var(--border));
    border-bottom: 1px solid var(--border-subtle, var(--border));
    display: flex;
    flex-direction: column;
    gap: 0.25rem;
    min-width: 0;
  }
  .day-cell.other-month {
    opacity: 0.52;
  }
  .day-cell.today {
    background: var(--accent-soft);
  }
  .day-top {
    display: flex;
    justify-content: space-between;
    align-items: center;
  }
  .day-num {
    font-size: 0.85rem;
    font-weight: 600;
  }
  .add-mini {
    border: 0;
    background: transparent;
    color: var(--text-muted);
    cursor: pointer;
    width: 24px;
    height: 24px;
    border-radius: 6px;
    font-weight: 700;
  }
  .add-mini:hover {
    background: var(--surface-2);
    color: var(--text);
  }
  .day-events {
    display: flex;
    flex-direction: column;
    gap: 0.2rem;
    min-width: 0;
  }
  .ev-chip {
    display: flex;
    align-items: center;
    gap: 0.3rem;
    width: 100%;
    text-align: left;
    border: 1px solid var(--border);
    background: var(--surface);
    color: var(--text);
    border-radius: 6px;
    padding: 0.2rem 0.35rem;
    font-size: 0.75rem;
    cursor: pointer;
    min-width: 0;
  }
  .ev-chip.conflict {
    border-color: var(--danger, #dc2626);
  }
  .ev-chip-title {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .more-link {
    border: 0;
    background: transparent;
    color: var(--accent);
    font-size: 0.75rem;
    text-align: left;
    cursor: pointer;
    padding: 0.1rem 0.25rem;
  }
  .week-grid {
    display: grid;
    grid-template-columns: repeat(7, minmax(0, 1fr));
    gap: 0.65rem;
  }
  .week-col {
    display: flex;
    flex-direction: column;
    gap: 0.5rem;
    padding: 0.75rem;
    min-height: 220px;
  }
  .week-col.today {
    border-color: var(--accent);
  }
  .week-head {
    display: flex;
    justify-content: space-between;
    align-items: center;
    font-size: 0.85rem;
  }
  .ev-card {
    display: flex;
    flex-direction: column;
    gap: 0.2rem;
    text-align: left;
    padding: 0.5rem;
    border-radius: var(--r-md);
    border: 1px solid var(--border);
    background: var(--surface-2);
    color: var(--text);
    cursor: pointer;
  }
  .ev-card.conflict {
    border-color: var(--danger, #dc2626);
  }
  .ev-meta {
    display: flex;
    align-items: center;
    gap: 0.35rem;
    font-size: 0.75rem;
    color: var(--text-muted);
  }
  .ev-loc,
  .empty-note {
    font-size: 0.78rem;
    color: var(--text-muted);
    margin: 0;
  }
  .agenda-list {
    display: flex;
    flex-direction: column;
    gap: 0.5rem;
    padding: 1rem;
  }
  .agenda-row {
    display: grid;
    grid-template-columns: 180px minmax(0, 1fr);
    gap: 0.75rem;
    align-items: center;
    text-align: left;
    border: 1px solid var(--border);
    background: var(--surface);
    color: var(--text);
    padding: 0.75rem;
    border-radius: var(--r-md);
    cursor: pointer;
  }
  .agenda-time {
    font-size: 0.85rem;
    font-weight: 600;
  }
  .agenda-title {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.4rem;
  }
  .event-form {
    display: flex;
    flex-direction: column;
    gap: 0.75rem;
  }
  .field {
    display: flex;
    flex-direction: column;
    gap: 0.3rem;
    font-size: 0.875rem;
    font-weight: 500;
  }
  .field-row {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 0.75rem;
  }
  .check-line {
    display: inline-flex;
    align-items: center;
    gap: 0.5rem;
    font-size: 0.9rem;
  }
  .modal-actions {
    display: flex;
    align-items: center;
    gap: 0.5rem;
    margin-top: 0.25rem;
  }

  @media (max-width: 900px) {
    .week-grid {
      grid-template-columns: 1fr;
    }
    .day-cell {
      min-height: 76px;
      padding: 0.25rem;
    }
    .agenda-row {
      grid-template-columns: 1fr;
    }
    .field-row {
      grid-template-columns: 1fr;
    }
  }
</style>
