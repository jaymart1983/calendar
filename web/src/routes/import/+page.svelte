<script lang="ts">
  import { page } from '$app/state';
  import { apiFetch } from '@mwap/ui';
  import { calendarStore } from '$lib/calendar.svelte';

  interface ReviewCandidate {
    selected: boolean;
    title: string;
    kind?: string;
    start_at: string;
    end_at: string;
    all_day: boolean;
    location: string;
    description: string;
    rrule: string;
    confidence: number;
    conflict_warning?: string;
  }

  const SHARE_CACHE = 'calendar-share-target-v1';
  const SHARE_CACHE_KEY = '/__shared-image__';

  let parsing = $state(false);
  let committing = $state(false);
  let statusMsg = $state('');
  let errorMsg = $state('');
  let previewUrl = $state('');
  let candidates = $state<ReviewCandidate[]>([]);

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
      candidates = (data.items || []).map((it: ReviewCandidate) => ({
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
    const chosen = candidates.filter((c) => c.selected);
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

  $effect(() => {
    if (page.url.searchParams.get('shared') === '1') {
      void loadSharedFromCache();
    }
  });
</script>

<section class="cal-page">
  <header class="cal-header">
    <div>
      <h1 style="margin:0;">Screenshot-to-Calendar AI Import</h1>
      <p style="margin:0.25rem 0 0;color:var(--text-muted);">
        {#if calendarStore.isCollaborator}
          Upload or snap a photo of your schedule. Extracted events are saved exclusively to your personal calendar.
        {:else}
          Share any flyer, schedule, or text screenshot from your phone’s Share Sheet — or upload/snap a photo directly to add to the Main Shared Calendar.
        {/if}
      </p>
    </div>
  </header>

  <div class="mwap-card" style="padding:1.25rem;display:flex;flex-direction:column;gap:0.85rem;">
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
        style="max-width:340px;max-height:240px;object-fit:contain;border-radius:var(--r-md);border:1px solid var(--border);"
      />
    {/if}
  </div>

  {#if candidates.length > 0}
    <section class="mwap-card" style="padding:1.25rem;display:flex;flex-direction:column;gap:0.85rem;">
      <div style="display:flex;justify-content:space-between;align-items:center;gap:0.5rem;flex-wrap:wrap;">
        <h2 style="margin:0;font-size:1.1rem;">Review Extracted Events ({candidates.length})</h2>
        <button type="button" class="mwap-btn mwap-btn-primary" disabled={committing} onclick={commitSelected}>
          {committing
            ? 'Saving…'
            : calendarStore.isCollaborator
              ? 'Save to My Calendar'
              : 'Add Selected to Main Calendar'}
        </button>
      </div>

      {#each candidates as item, idx (idx)}
        <article class="review-item">
          <div style="display:flex;align-items:center;gap:0.5rem;flex-wrap:wrap;">
            <input type="checkbox" bind:checked={item.selected} aria-label="Select event" />
            <input class="mwap-input" style="flex:1;min-width:200px;" bind:value={item.title} />
            <span class="cal-badge">{Math.round(item.confidence * 100)}%</span>
          </div>
          <div class="review-grid">
            <label class="field">
              <span>Start (ISO/RFC3339)</span>
              <input class="mwap-input" bind:value={item.start_at} />
            </label>
            <label class="field">
              <span>End (ISO/RFC3339)</span>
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
        </article>
      {/each}
    </section>
  {/if}
</section>

<style>
  .review-item {
    border: 1px solid var(--border);
    border-radius: var(--r-md);
    padding: 0.85rem;
    background: var(--surface-2);
    display: flex;
    flex-direction: column;
    gap: 0.6rem;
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
  @media (max-width: 760px) {
    .review-grid {
      grid-template-columns: 1fr;
    }
  }
</style>
