<script lang="ts">
  import { apiFetch } from '@mwap/ui';
  import { calendarStore, formatDateHeading, formatTimeShort, toLocalDateInput } from '$lib/calendar.svelte';

  interface AvailabilityBlock {
    id: string;
    title: string;
    kind: 'available' | 'unavailable' | 'class';
    start_at: string;
    end_at: string;
    rrule?: string;
    source: string;
    notes?: string;
  }

  interface ShiftRequest {
    id: string;
    title: string;
    notes?: string;
    location?: string;
    start_at: string;
    end_at: string;
    status: 'pending' | 'accepted' | 'declined' | 'cancelled';
  }

  interface ParsedBlock {
    selected: boolean;
    title: string;
    kind: 'available' | 'unavailable' | 'class';
    start_at: string;
    end_at: string;
    rrule: string;
    description: string;
  }

  let blocks = $state<AvailabilityBlock[]>([]);
  let shifts = $state<ShiftRequest[]>([]);
  let loading = $state(true);
  let statusMsg = $state('');

  // Manual block form
  const defaultStart = new Date();
  defaultStart.setHours(17, 0, 0, 0);
  const defaultEnd = new Date(defaultStart.getTime() + 4 * 3600 * 1000);
  let newTitle = $state('Available for Babysitting');
  let newKind = $state<'available' | 'unavailable' | 'class'>('available');
  let newStart = $state(toLocalDateInput(defaultStart));
  let newEnd = $state(toLocalDateInput(defaultEnd));
  let newRRule = $state('');
  let savingBlock = $state(false);

  // School schedule AI upload state
  let parsingPhoto = $state(false);
  let parsedBlocks = $state<ParsedBlock[]>([]);
  let committingParsed = $state(false);

  async function loadPortal() {
    loading = true;
    try {
      const [aRes, sRes] = await Promise.all([
        apiFetch<{ availability: AvailabilityBlock[] }>('/api/contributor/availability'),
        apiFetch<{ shifts: ShiftRequest[] }>('/api/contributor/shifts')
      ]);
      blocks = aRes.availability || [];
      shifts = sRes.shifts || [];
    } finally {
      loading = false;
    }
  }

  async function addBlock(e: SubmitEvent) {
    e.preventDefault();
    if (savingBlock) return;
    savingBlock = true;
    statusMsg = '';
    try {
      await apiFetch('/api/contributor/availability', {
        method: 'POST',
        body: JSON.stringify({
          title: newTitle.trim(),
          kind: newKind,
          start_at: new Date(newStart).toISOString(),
          end_at: new Date(newEnd).toISOString(),
          rrule: newRRule
        })
      });
      statusMsg = 'Saved availability block.';
      await loadPortal();
    } catch (err) {
      statusMsg = err instanceof Error ? err.message : 'Failed to save block.';
    } finally {
      savingBlock = false;
    }
  }

  async function deleteBlock(id: string) {
    await apiFetch(`/api/contributor/availability/${encodeURIComponent(id)}`, { method: 'DELETE' });
    await loadPortal();
  }

  async function handleSchedulePhoto(e: Event) {
    const input = e.currentTarget as HTMLInputElement;
    const file = input.files?.[0];
    if (!file || parsingPhoto) return;
    parsingPhoto = true;
    statusMsg = '';
    try {
      const fd = new FormData();
      fd.append('image', file);
      const resp = await fetch('/api/contributor/availability/parse-schedule', {
        method: 'POST',
        body: fd,
        credentials: 'same-origin'
      });
      const data = await resp.json();
      if (!resp.ok) throw new Error(data.error || 'Failed to parse schedule image');
      parsedBlocks = (data.blocks || []).map(
        (b: {
          title?: string;
          kind?: string;
          start_at: string;
          end_at: string;
          rrule?: string;
          description?: string;
        }) => ({
          selected: true,
          title: b.title || 'Class / Schedule Block',
          kind: b.kind === 'available' || b.kind === 'unavailable' ? b.kind : 'class',
          start_at: b.start_at,
          end_at: b.end_at,
          rrule: b.rrule || '',
          description: b.description || ''
        })
      );
      if (parsedBlocks.length === 0) {
        statusMsg = 'No schedule blocks detected in that photo. Try a clearer image.';
      }
    } catch (err) {
      statusMsg = err instanceof Error ? err.message : 'AI schedule parse failed.';
    } finally {
      parsingPhoto = false;
      input.value = '';
    }
  }

  async function commitParsedBlocks() {
    const selected = parsedBlocks.filter((b) => b.selected);
    if (selected.length === 0 || committingParsed) return;
    committingParsed = true;
    statusMsg = '';
    try {
      await apiFetch('/api/calendar/import/commit', {
        method: 'POST',
        body: JSON.stringify({ items: selected })
      });
      parsedBlocks = [];
      statusMsg = `Saved ${selected.length} schedule block(s) to your schedule.`;
      await loadPortal();
    } catch (err) {
      statusMsg = err instanceof Error ? err.message : 'Failed to save parsed blocks.';
    } finally {
      committingParsed = false;
    }
  }

  async function respondShift(id: string, action: 'accept' | 'decline') {
    statusMsg = '';
    await apiFetch(`/api/contributor/shifts/${encodeURIComponent(id)}/respond`, {
      method: 'POST',
      body: JSON.stringify({ action })
    });
    statusMsg = action === 'accept' ? 'Shift accepted and added to calendar!' : 'Shift declined.';
    await loadPortal();
    await calendarStore.refresh();
  }

  $effect(() => {
    void loadPortal();
  });
</script>

<section class="cal-page">
  <header class="cal-header">
    <div>
      <h1 style="margin:0;">My Schedule &amp; Shift Requests</h1>
      <p style="margin:0.25rem 0 0;color:var(--text-muted);">
        Share your availability or upload a photo of your school schedule, and respond to assigned babysitting shifts.
      </p>
    </div>
  </header>

  {#if statusMsg}
    <div class="mwap-card" style="padding:0.75rem 1rem;color:var(--accent);">{statusMsg}</div>
  {/if}

  <!-- Section 1: Assigned Shift Requests -->
  <section class="mwap-card" style="padding:1.25rem;display:flex;flex-direction:column;gap:0.75rem;">
    <h2 style="margin:0;font-size:1.1rem;">Assigned Shift Requests</h2>
    {#if loading}
      <p style="margin:0;color:var(--text-muted);">Loading shifts…</p>
    {:else if shifts.length === 0}
      <p style="margin:0;color:var(--text-muted);">No shift requests assigned to you yet.</p>
    {:else}
      {#each shifts as sr (sr.id)}
        <article class="shift-row">
          <div>
            <div style="display:flex;align-items:center;gap:0.45rem;flex-wrap:wrap;">
              <strong>{sr.title}</strong>
              <span class="cal-badge">{sr.status}</span>
            </div>
            <div style="font-size:0.86rem;color:var(--text-muted);">
              {formatDateHeading(new Date(sr.start_at), calendarStore.timezone)} ·
              {formatTimeShort(sr.start_at, calendarStore.timezone)} – {formatTimeShort(sr.end_at, calendarStore.timezone)}
              {#if sr.location} · {sr.location}{/if}
            </div>
            {#if sr.notes}
              <p style="margin:0.25rem 0 0;font-size:0.84rem;color:var(--text-muted);">{sr.notes}</p>
            {/if}
          </div>
          {#if sr.status === 'pending'}
            <div style="display:flex;gap:0.5rem;">
              <button type="button" class="mwap-btn mwap-btn-primary" onclick={() => respondShift(sr.id, 'accept')}>
                Accept
              </button>
              <button type="button" class="mwap-btn" onclick={() => respondShift(sr.id, 'decline')}>
                Decline
              </button>
            </div>
          {/if}
        </article>
      {/each}
    {/if}
  </section>

  <!-- Section 2: Upload School Schedule Photo/Screenshot (Gemini Multimodal AI) -->
  <section class="mwap-card" style="padding:1.25rem;display:flex;flex-direction:column;gap:0.75rem;">
    <div>
      <h2 style="margin:0 0 0.25rem;font-size:1.1rem;">Upload School Schedule Photo / Screenshot</h2>
      <p style="margin:0;color:var(--text-muted);font-size:0.88rem;">
        Take a photo or upload a screenshot of your class or sports schedule. AI extracts editable blocks for review before saving.
      </p>
    </div>
    <div>
      <label class="mwap-btn mwap-btn-primary" style="display:inline-flex;cursor:pointer;">
        {parsingPhoto ? 'Parsing with AI…' : 'Upload / Capture Schedule Photo'}
        <input type="file" accept="image/*" capture="environment" style="display:none;" onchange={handleSchedulePhoto} />
      </label>
    </div>

    {#if parsedBlocks.length > 0}
      <div style="display:flex;flex-direction:column;gap:0.65rem;">
        <strong>Review Extracted Schedule Blocks ({parsedBlocks.length})</strong>
        {#each parsedBlocks as blk, idx (idx)}
          <div class="shift-row" style="flex-direction:column;align-items:stretch;">
            <label style="display:flex;align-items:center;gap:0.5rem;">
              <input type="checkbox" bind:checked={blk.selected} />
              <input class="mwap-input" bind:value={blk.title} />
              <select class="mwap-input" style="width:auto;" bind:value={blk.kind}>
                <option value="class">Class</option>
                <option value="unavailable">Unavailable</option>
                <option value="available">Available</option>
              </select>
            </label>
            <div style="font-size:0.82rem;color:var(--text-muted);">
              {new Date(blk.start_at).toLocaleString()} – {new Date(blk.end_at).toLocaleTimeString()}
              {#if blk.rrule} · {blk.rrule}{/if}
            </div>
          </div>
        {/each}
        <div>
          <button type="button" class="mwap-btn mwap-btn-primary" disabled={committingParsed} onclick={commitParsedBlocks}>
            {committingParsed ? 'Saving…' : 'Save Selected Blocks'}
          </button>
        </div>
      </div>
    {/if}
  </section>

  <!-- Section 3: Manual Schedule & Availability -->
  <section class="mwap-card" style="padding:1.25rem;display:flex;flex-direction:column;gap:0.85rem;">
    <h2 style="margin:0;font-size:1.1rem;">My Availability &amp; Busy Blocks</h2>
    <form class="avail-form" onsubmit={addBlock}>
      <input class="mwap-input" required placeholder="Label (e.g. Available Friday Night)" bind:value={newTitle} />
      <select class="mwap-input" bind:value={newKind}>
        <option value="available">Available</option>
        <option value="unavailable">Unavailable</option>
        <option value="class">School / Class</option>
      </select>
      <input class="mwap-input" type="datetime-local" required bind:value={newStart} />
      <input class="mwap-input" type="datetime-local" required bind:value={newEnd} />
      <select class="mwap-input" bind:value={newRRule}>
        <option value="">One-time</option>
        <option value="FREQ=WEEKLY">Repeats Weekly</option>
      </select>
      <button type="submit" class="mwap-btn mwap-btn-primary" disabled={savingBlock}>Add Block</button>
    </form>

    {#if blocks.length === 0}
      <p style="margin:0;color:var(--text-muted);">No availability blocks added yet.</p>
    {:else}
      {#each blocks as blk (blk.id)}
        <div class="shift-row">
          <div>
            <strong>{blk.title}</strong>
            <span class="cal-badge" style="margin-left:0.4rem;">{blk.kind}</span>
            {#if blk.source === 'ai_screenshot'}
              <span class="cal-badge" style="margin-left:0.25rem;">AI Parsed</span>
            {/if}
            <div style="font-size:0.84rem;color:var(--text-muted);">
              {formatDateHeading(new Date(blk.start_at), calendarStore.timezone)} ·
              {formatTimeShort(blk.start_at, calendarStore.timezone)} – {formatTimeShort(blk.end_at, calendarStore.timezone)}
              {#if blk.rrule} · {blk.rrule}{/if}
            </div>
          </div>
          <button type="button" class="mwap-btn" style="color:var(--danger);" onclick={() => deleteBlock(blk.id)}>
            Remove
          </button>
        </div>
      {/each}
    {/if}
  </section>
</section>

<style>
  .shift-row {
    border: 1px solid var(--border);
    border-radius: var(--r-md);
    padding: 0.75rem 0.9rem;
    background: var(--surface-2);
    display: flex;
    justify-content: space-between;
    align-items: center;
    gap: 0.75rem;
    flex-wrap: wrap;
  }
  .avail-form {
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
    gap: 0.6rem;
  }
  @media (max-width: 760px) {
    .avail-form {
      grid-template-columns: 1fr;
    }
  }
</style>
