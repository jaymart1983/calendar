<script lang="ts">
  import { Dialog } from '@mwap/ui';
  import {
    ACCESS_LABELS,
    calendarStore,
    calFetch,
    formatDateHeading,
    formatTimeShort,
    SHARE_VISIBILITY_LABELS,
    SOURCE_LABELS,
    toLocalDateInput,
    type CalendarEvent,
    type CalendarInfo,
    type EventSource,
    type ShareVisibility
  } from '$lib/calendar.svelte';

  type ViewMode = 'month' | 'week' | 'day' | 'agenda';

  let view = $state<ViewMode>('month');
  let anchor = $state(new Date());
  let sourceFilter = $state<string>('');
  let calendars = $state<CalendarInfo[]>([]);
  let enabledCalIds = $state<Record<string, boolean>>({});
  let events = $state<CalendarEvent[]>([]);
  let loading = $state(true);
  let errorMsg = $state('');

  // Create / edit modal state
  let modalOpen = $state(false);
  let editingId = $state('');
  let editingEvent = $state<CalendarEvent | null>(null);
  let formTitle = $state('');
  let formLocation = $state('');
  let formDescription = $state('');
  let formStart = $state('');
  let formEnd = $state('');
  let formAllDay = $state(false);
  let formRRule = $state('');
  let formShareVis = $state<ShareVisibility>('inherit');
  let saving = $state(false);
  let approvingMain = $state(false);

  // Read-only event preview modal state (for collaborator viewing Main Shared Calendar or household viewing collaborator calendar)
  let previewEvent = $state<CalendarEvent | null>(null);

  const tz = $derived(calendarStore.timezone);

  const calendarById = $derived.by(() => {
    const m = new Map<string, CalendarInfo>();
    for (const c of calendars) m.set(c.id, c);
    return m;
  });

  function colorForEvent(ev: CalendarEvent): string {
    const cal = calendarById.get(ev.calendar_id || 'main');
    return cal?.color || '#2563eb';
  }

  function calendarNameForEvent(ev: CalendarEvent): string {
    if (ev.source_calendar_name) return ev.source_calendar_name;
    const cal = calendarById.get(ev.calendar_id || 'main');
    return cal?.name || 'Main Shared Calendar';
  }

  function approvedBadgeText(ev: CalendarEvent): string {
    return `Main Shared · From ${calendarNameForEvent(ev)}`;
  }

  function addedByText(ev: CalendarEvent): string {
    if (ev.created_by_name) return `Added by ${ev.created_by_name}`;
    return '';
  }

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

  async function loadCalendarsAndEvents() {
    if (!calendarStore.authenticated) {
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

      const [calRes, evRes] = await Promise.all([
        calFetch<{ calendars: CalendarInfo[] }>('/api/calendar/calendars'),
        calFetch<{ events: CalendarEvent[] }>(`/api/calendar/events?${params.toString()}`)
      ]);
      calendars = calRes.calendars || [];
      const nextEnabled = { ...enabledCalIds };
      for (const c of calendars) {
        if (nextEnabled[c.id] === undefined) {
          nextEnabled[c.id] = true;
        }
      }
      enabledCalIds = nextEnabled;
      events = evRes.events || [];
    } catch (err) {
      errorMsg = err instanceof Error ? err.message : 'Failed to load calendar';
    } finally {
      loading = false;
    }
  }

  $effect(() => {
    void view;
    void anchor;
    void sourceFilter;
    void calendarStore.authenticated;
    void calendarStore.actAsUserId;
    void loadCalendarsAndEvents();
  });

  function toggleCalendar(id: string) {
    enabledCalIds = { ...enabledCalIds, [id]: !enabledCalIds[id] };
  }

  const visibleEvents = $derived.by(() =>
    events.filter((ev) => {
      const cid = ev.calendar_id || 'main';
      if (enabledCalIds[cid] !== false) return true;
      if (ev.approved_for_main && enabledCalIds['main'] !== false) return true;
      return false;
    })
  );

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
    editingEvent = null;
    formTitle = '';
    formLocation = '';
    formDescription = '';
    formStart = toLocalDateInput(start);
    formEnd = toLocalDateInput(end);
    formAllDay = false;
    formRRule = '';
    formShareVis = 'inherit';
    modalOpen = true;
  }

  function openEvent(ev: CalendarEvent) {
    if (ev.read_only) {
      previewEvent = ev;
      return;
    }
    editingId = ev.id;
    editingEvent = ev;
    formTitle = ev.title;
    formLocation = ev.location || '';
    formDescription = ev.description || '';
    formStart = toLocalDateInput(new Date(ev.start_at));
    formEnd = toLocalDateInput(new Date(ev.end_at));
    formAllDay = ev.all_day;
    formRRule = ev.rrule || '';
    formShareVis = (ev.share_visibility as ShareVisibility) || 'inherit';
    modalOpen = true;
  }

  async function toggleApproveForMain(ev: CalendarEvent, approved: boolean) {
    if (approvingMain) return;
    approvingMain = true;
    errorMsg = '';
    try {
      const res = await calFetch<{ event: CalendarEvent }>(
        `/api/calendar/events/${encodeURIComponent(ev.id)}/approve-main`,
        {
          method: 'POST',
          body: JSON.stringify({ approved })
        }
      );
      if (previewEvent?.id === ev.id) {
        previewEvent = { ...res.event, read_only: ev.read_only };
      }
      if (editingEvent?.id === ev.id) {
        editingEvent = res.event;
      }
      await loadCalendarsAndEvents();
    } catch (err) {
      errorMsg = err instanceof Error ? err.message : 'Failed to update Main Calendar approval';
    } finally {
      approvingMain = false;
    }
  }

  async function saveEvent(e: SubmitEvent) {
    e.preventDefault();
    if (!formTitle.trim() || saving) return;
    saving = true;
    errorMsg = '';
    try {
      const payload: Record<string, unknown> = {
        calendar_id: calendarStore.ownCalendarId,
        title: formTitle.trim(),
        location: formLocation.trim(),
        description: formDescription.trim(),
        start_at: new Date(formStart).toISOString(),
        end_at: new Date(formEnd).toISOString(),
        all_day: formAllDay,
        timezone: tz,
        rrule: formRRule.trim()
      };
      if (calendarStore.isHousehold) {
        payload.share_visibility = formShareVis;
      }
      if (editingId) {
        await calFetch(`/api/calendar/events/${encodeURIComponent(editingId)}`, {
          method: 'PATCH',
          body: JSON.stringify(payload)
        });
      } else {
        await calFetch('/api/calendar/events', {
          method: 'POST',
          body: JSON.stringify(payload)
        });
      }
      modalOpen = false;
      await loadCalendarsAndEvents();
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
      await calFetch(`/api/calendar/events/${encodeURIComponent(editingId)}`, { method: 'DELETE' });
      modalOpen = false;
      await loadCalendarsAndEvents();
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
    for (const ev of visibleEvents) {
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

      {#if calendarStore.isHousehold}
        <select class="mwap-input" style="width:auto;min-height:38px;" bind:value={sourceFilter} aria-label="Filter by source">
          <option value="">All Sources</option>
          {#each Object.entries(SOURCE_LABELS) as [k, label] (k)}
            <option value={k}>{label}</option>
          {/each}
        </select>
      {/if}

      <button type="button" class="mwap-btn mwap-btn-primary" onclick={() => openNewModal()}>
        {calendarStore.isActingAs
          ? `+ Add to ${calendarStore.actingAsName}'s Calendar`
          : calendarStore.isCollaborator
            ? '+ Add to My Calendar'
            : '+ New Event'}
      </button>
    </div>
  </header>

  {#if calendars.length > 0}
    <div class="cal-chips" role="group" aria-label="Shared calendars">
      {#each calendars as cal (cal.id)}
        <label class="cal-chip" class:unchecked={enabledCalIds[cal.id] === false}>
          <input
            type="checkbox"
            checked={enabledCalIds[cal.id] !== false}
            onchange={() => toggleCalendar(cal.id)}
          />
          <span class="chip-swatch" style="background:{cal.color};"></span>
          <span>{cal.name}</span>
          {#if !cal.writable && cal.kind === 'main' && cal.access_level}
            <span class="chip-tag">{ACCESS_LABELS[cal.access_level] || cal.access_level}</span>
          {:else if !cal.writable}
            <span class="chip-tag">Read-only</span>
          {/if}
        </label>
      {/each}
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
              <button
                type="button"
                class="ev-chip"
                class:conflict={ev.has_conflict}
                style="border-left:3px solid {colorForEvent(ev)};"
                title={[
                  ev.title,
                  addedByText(ev),
                  ev.approved_for_main ? approvedBadgeText(ev) : calendarNameForEvent(ev)
                ]
                  .filter(Boolean)
                  .join(' · ')}
                onclick={() => openEvent(ev)}
              >
                <span class="ev-chip-title">
                  {#if ev.approved_for_main}★ {/if}{#if !ev.all_day}{formatTimeShort(ev.start_at, tz)} {/if}{ev.title}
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
              <button
                type="button"
                class="ev-card"
                class:conflict={ev.has_conflict}
                style="border-left:3px solid {colorForEvent(ev)};"
                onclick={() => openEvent(ev)}
              >
                <div class="ev-meta">
                  <span>{ev.all_day ? 'All day' : `${formatTimeShort(ev.start_at, tz)} – ${formatTimeShort(ev.end_at, tz)}`}</span>
                </div>
                <strong>{ev.title}</strong>
                {#if ev.location}
                  <span class="ev-loc">{ev.location}</span>
                {/if}
                <div class="ev-provenance">
                  {#if addedByText(ev)}
                    <span>{addedByText(ev)}</span>
                  {/if}
                  {#if ev.approved_for_main}
                    <span class="cal-badge approved-main">{approvedBadgeText(ev)}</span>
                  {:else}
                    <span class="cal-badge">{calendarNameForEvent(ev)}</span>
                  {/if}
                </div>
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
          <button
            type="button"
            class="agenda-row"
            style="border-left:4px solid {colorForEvent(ev)};"
            onclick={() => openEvent(ev)}
          >
            <div class="agenda-time">
              {ev.all_day ? 'All day' : `${formatTimeShort(ev.start_at, tz)} – ${formatTimeShort(ev.end_at, tz)}`}
            </div>
            <div class="agenda-body">
              <div class="agenda-title">
                <strong>{ev.title}</strong>
                {#if ev.approved_for_main}
                  <span class="cal-badge approved-main">{approvedBadgeText(ev)}</span>
                {:else}
                  <span class="cal-badge">{calendarNameForEvent(ev)}</span>
                {/if}
                {#if calendarStore.isHousehold && ev.share_visibility && ev.share_visibility !== 'inherit'}
                  <span class="cal-badge">{ev.share_visibility}</span>
                {/if}
                {#if ev.has_conflict}
                  <span class="cal-badge conflict">Conflict</span>
                {/if}
              </div>
              <div class="ev-loc">
                {#if addedByText(ev)}{addedByText(ev)}{/if}{#if addedByText(ev) && ev.location} · {/if}{#if ev.location}{ev.location}{/if}
              </div>
            </div>
          </button>
        {/each}
      {/if}
    </div>
  {:else}
    <div class="mwap-card agenda-list">
      {#if visibleEvents.length === 0}
        <p style="color:var(--text-muted);margin:0;">No upcoming events in the next 30 days.</p>
      {:else}
        {#each visibleEvents as ev (ev.occurrence_id || ev.id)}
          <button
            type="button"
            class="agenda-row"
            style="border-left:4px solid {colorForEvent(ev)};"
            onclick={() => openEvent(ev)}
          >
            <div class="agenda-time">
              <div>{formatDateHeading(new Date(ev.start_at), tz)}</div>
              <div class="ev-loc">
                {ev.all_day ? 'All day' : `${formatTimeShort(ev.start_at, tz)} – ${formatTimeShort(ev.end_at, tz)}`}
              </div>
            </div>
            <div class="agenda-body">
              <div class="agenda-title">
                <strong>{ev.title}</strong>
                {#if ev.approved_for_main}
                  <span class="cal-badge approved-main">{approvedBadgeText(ev)}</span>
                {:else}
                  <span class="cal-badge">{calendarNameForEvent(ev)}</span>
                {/if}
                <span class="cal-badge">{SOURCE_LABELS[ev.source as EventSource] || ev.source}</span>
                {#if ev.has_conflict}
                  <span class="cal-badge conflict">Conflict</span>
                {/if}
              </div>
              <div class="ev-loc">
                {#if addedByText(ev)}{addedByText(ev)}{/if}{#if addedByText(ev) && ev.location} · {/if}{#if ev.location}{ev.location}{/if}
              </div>
            </div>
          </button>
        {/each}
      {/if}
    </div>
  {/if}
</section>

<Dialog
  open={modalOpen}
  title={editingId
    ? 'Edit Event'
    : calendarStore.isCollaborator
      ? 'New Event (My Calendar)'
      : 'New Event (Main Shared Calendar)'}
  onClose={() => (modalOpen = false)}
>
  <form class="event-form" onsubmit={saveEvent}>
    {#if editingEvent}
      <div class="provenance-banner">
        <div style="display:flex;gap:0.4rem;flex-wrap:wrap;align-items:center;">
          {#if editingEvent.approved_for_main}
            <span class="cal-badge approved-main">{approvedBadgeText(editingEvent)}</span>
          {:else}
            <span class="cal-badge">{calendarNameForEvent(editingEvent)}</span>
          {/if}
          {#if addedByText(editingEvent)}
            <span style="font-size:0.82rem;color:var(--text-muted);">{addedByText(editingEvent)}</span>
          {/if}
        </div>
        {#if editingEvent.approved_for_main}
          <div style="font-size:0.78rem;color:var(--text-muted);">
            Approved for Main Shared Calendar{#if editingEvent.approved_by_name} by {editingEvent.approved_by_name}{/if} — edits stay synced automatically without re-approval.
          </div>
        {/if}
      </div>
    {/if}

    <label class="field">
      <span>Title</span>
      <input class="mwap-input" required placeholder="Event title…" bind:value={formTitle} />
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

    {#if calendarStore.isHousehold}
      <label class="field">
        <span>Collaborator Visibility</span>
        <select class="mwap-input" bind:value={formShareVis}>
          {#each Object.entries(SHARE_VISIBILITY_LABELS) as [k, label] (k)}
            <option value={k}>{label}</option>
          {/each}
        </select>
      </label>
    {/if}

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

<Dialog
  open={Boolean(previewEvent)}
  title={previewEvent?.title || 'Event Details'}
  onClose={() => (previewEvent = null)}
>
  {#if previewEvent}
    <div style="display:flex;flex-direction:column;gap:0.65rem;">
      <div style="display:flex;gap:0.4rem;flex-wrap:wrap;align-items:center;">
        {#if previewEvent.approved_for_main}
          <span class="cal-badge approved-main">{approvedBadgeText(previewEvent)}</span>
        {:else}
          <span class="cal-badge">{calendarNameForEvent(previewEvent)}</span>
        {/if}
        <span class="cal-badge">Read-only</span>
      </div>
      {#if addedByText(previewEvent)}
        <div style="font-size:0.86rem;color:var(--text-muted);">
          <strong>{addedByText(previewEvent)}</strong>
          {#if previewEvent.approved_for_main && previewEvent.approved_by_name}
            · Approved by {previewEvent.approved_by_name}
          {/if}
        </div>
      {/if}
      <div style="font-size:0.9rem;">
        {formatDateHeading(new Date(previewEvent.start_at), tz)} ·
        {previewEvent.all_day
          ? 'All day'
          : `${formatTimeShort(previewEvent.start_at, tz)} – ${formatTimeShort(previewEvent.end_at, tz)}`}
      </div>
      {#if previewEvent.location}
        <div style="font-size:0.88rem;color:var(--text-muted);">
          <strong>Location:</strong> {previewEvent.location}
        </div>
      {/if}
      {#if previewEvent.description}
        <p style="margin:0;font-size:0.88rem;color:var(--text-muted);white-space:pre-wrap;">
          {previewEvent.description}
        </p>
      {/if}
      <div style="display:flex;justify-content:space-between;align-items:center;gap:0.5rem;flex-wrap:wrap;margin-top:0.25rem;">
        {#if calendarStore.isAdmin && previewEvent.calendar_id && previewEvent.calendar_id !== 'main'}
          {#if previewEvent.approved_for_main}
            <button
              type="button"
              class="mwap-btn"
              style="color:var(--danger);"
              disabled={approvingMain}
              onclick={() => previewEvent && toggleApproveForMain(previewEvent, false)}
            >
              {approvingMain ? 'Updating…' : 'Remove from Main'}
            </button>
          {:else}
            <button
              type="button"
              class="mwap-btn mwap-btn-primary"
              disabled={approvingMain}
              onclick={() => previewEvent && toggleApproveForMain(previewEvent, true)}
            >
              {approvingMain ? 'Approving…' : 'Approve for Main Calendar'}
            </button>
          {/if}
        {/if}
        <button type="button" class="mwap-btn" style="margin-left:auto;" onclick={() => (previewEvent = null)}>Close</button>
      </div>
    </div>
  {/if}
</Dialog>

<style>
  .cal-chips {
    display: flex;
    flex-wrap: wrap;
    gap: 0.5rem;
    align-items: center;
  }
  .cal-chip {
    display: inline-flex;
    align-items: center;
    gap: 0.4rem;
    padding: 0.35rem 0.65rem;
    border-radius: 999px;
    border: 1px solid var(--border);
    background: var(--surface);
    font-size: 0.84rem;
    font-weight: 500;
    cursor: pointer;
    user-select: none;
  }
  .cal-chip.unchecked {
    opacity: 0.5;
  }
  .chip-swatch {
    width: 10px;
    height: 10px;
    border-radius: 999px;
    flex-shrink: 0;
  }
  .chip-tag {
    font-size: 0.72rem;
    color: var(--text-muted);
    background: var(--surface-2);
    padding: 0.1rem 0.4rem;
    border-radius: 999px;
  }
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
  .ev-provenance {
    display: flex;
    flex-direction: column;
    gap: 0.2rem;
    font-size: 0.72rem;
    color: var(--text-muted);
    margin-top: 0.15rem;
  }
  .provenance-banner {
    border: 1px solid var(--border);
    border-radius: var(--r-md);
    background: var(--surface-2);
    padding: 0.6rem 0.75rem;
    display: flex;
    flex-direction: column;
    gap: 0.3rem;
  }
  :global(.cal-badge.approved-main) {
    background: var(--accent-soft);
    color: var(--accent);
    border: 1px solid var(--accent);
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
