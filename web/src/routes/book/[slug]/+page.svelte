<script lang="ts">
  import { page } from '$app/state';
  import { apiFetch } from '@mwap/ui';

  interface PublicLinkInfo {
    slug: string;
    title: string;
    description?: string;
    duration_minutes: number;
    horizon_days: number;
    timezone: string;
    requires_approval: boolean;
  }

  interface FreeSlot {
    start_at: string;
    end_at: string;
  }

  interface BookingResult {
    booking: {
      id: string;
      start_at: string;
      end_at: string;
      status: string;
      guest_name: string;
      guest_email: string;
    };
    ics_download_url: string;
  }

  const slug = $derived(page.params.slug ?? '');

  let loading = $state(true);
  let errorMsg = $state('');
  let link = $state<PublicLinkInfo | null>(null);
  let turnstileEnabled = $state(false);
  let turnstileSiteKey = $state('');
  let turnstileToken = $state('');
  let turnstileEl = $state<HTMLDivElement | null>(null);

  let slots = $state<FreeSlot[]>([]);
  let selectedDay = $state('');
  let selectedSlot = $state<FreeSlot | null>(null);
  let guestName = $state('');
  let guestEmail = $state('');
  let guestNotes = $state('');
  let submitting = $state(false);
  let result = $state<BookingResult | null>(null);

  async function loadBookingPage() {
    if (!slug) return;
    loading = true;
    errorMsg = '';
    try {
      const info = await apiFetch<{
        booking_link: PublicLinkInfo;
        turnstile_enabled: boolean;
        turnstile_site_key: string;
      }>(`/api/public/book/${encodeURIComponent(slug)}`);
      link = info.booking_link;
      turnstileEnabled = info.turnstile_enabled;
      turnstileSiteKey = info.turnstile_site_key || '';

      const slotRes = await apiFetch<{ slots: FreeSlot[] }>(
        `/api/public/book/${encodeURIComponent(slug)}/slots`
      );
      slots = slotRes.slots || [];
      if (slots.length > 0) {
        selectedDay = dayKey(slots[0].start_at);
      }
    } catch (err) {
      errorMsg = err instanceof Error ? err.message : 'Booking link not found.';
    } finally {
      loading = false;
    }
  }

  function dayKey(iso: string): string {
    try {
      return new Intl.DateTimeFormat('en-CA', {
        year: 'numeric',
        month: '2-digit',
        day: '2-digit',
        timeZone: link?.timezone || 'UTC'
      }).format(new Date(iso));
    } catch {
      return iso.slice(0, 10);
    }
  }

  function formatDayLabel(key: string): string {
    const [y, m, d] = key.split('-').map(Number);
    return new Date(y, (m || 1) - 1, d || 1).toLocaleDateString(undefined, {
      weekday: 'short',
      month: 'short',
      day: 'numeric'
    });
  }

  function formatSlotTime(iso: string): string {
    try {
      return new Intl.DateTimeFormat(undefined, {
        hour: 'numeric',
        minute: '2-digit',
        timeZone: link?.timezone || undefined
      }).format(new Date(iso));
    } catch {
      return new Date(iso).toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' });
    }
  }

  const slotsByDay = $derived.by(() => {
    const map = new Map<string, FreeSlot[]>();
    for (const s of slots) {
      const k = dayKey(s.start_at);
      const arr = map.get(k) || [];
      arr.push(s);
      map.set(k, arr);
    }
    return map;
  });

  const availableDays = $derived(Array.from(slotsByDay.keys()));
  const daySlots = $derived(selectedDay ? slotsByDay.get(selectedDay) || [] : []);

  $effect(() => {
    void slug;
    void loadBookingPage();
  });

  $effect(() => {
    if (!turnstileEnabled || !turnstileSiteKey || !turnstileEl || !selectedSlot) return;
    let widgetId: string | undefined;
    const renderWidget = () => {
      const w = window as unknown as {
        turnstile?: {
          render: (
            el: HTMLElement,
            opts: { sitekey: string; callback: (tok: string) => void; 'expired-callback': () => void }
          ) => string;
          remove?: (id: string) => void;
        };
      };
      if (w.turnstile && turnstileEl && !widgetId) {
        widgetId = w.turnstile.render(turnstileEl, {
          sitekey: turnstileSiteKey,
          callback: (tok: string) => {
            turnstileToken = tok;
          },
          'expired-callback': () => {
            turnstileToken = '';
          }
        });
      }
    };
    const existingScript = document.querySelector('script[data-turnstile]');
    if (!existingScript) {
      const script = document.createElement('script');
      script.src = 'https://challenges.cloudflare.com/turnstile/v0/api.js?render=explicit';
      script.async = true;
      script.defer = true;
      script.dataset.turnstile = '1';
      script.onload = renderWidget;
      document.head.appendChild(script);
    } else {
      renderWidget();
    }
    return () => {
      const w = window as unknown as { turnstile?: { remove?: (id: string) => void } };
      if (widgetId && w.turnstile?.remove) {
        w.turnstile.remove(widgetId);
      }
    };
  });

  async function submitBooking(e: SubmitEvent) {
    e.preventDefault();
    if (!selectedSlot || !guestName.trim() || !guestEmail.trim() || submitting) return;
    if (turnstileEnabled && !turnstileToken) {
      errorMsg = 'Please complete the human verification check.';
      return;
    }
    submitting = true;
    errorMsg = '';
    try {
      const res = await apiFetch<BookingResult>(`/api/public/book/${encodeURIComponent(slug)}`, {
        method: 'POST',
        body: JSON.stringify({
          start_at: selectedSlot.start_at,
          guest_name: guestName.trim(),
          guest_email: guestEmail.trim(),
          guest_notes: guestNotes.trim(),
          turnstile_token: turnstileToken
        })
      });
      result = res;
    } catch (err) {
      errorMsg = err instanceof Error ? err.message : 'Unable to complete booking.';
    } finally {
      submitting = false;
    }
  }
</script>

<main class="book-wrap">
  <div class="mwap-card book-card">
    <div style="display:flex;align-items:center;gap:0.6rem;margin-bottom:0.75rem;">
      <img src="/logo.svg" alt="" width="28" height="28" />
      <span style="font-weight:700;">Calendar Booking</span>
    </div>

    {#if loading}
      <p style="color:var(--text-muted);margin:0;">Loading available times…</p>
    {:else if !link}
      <h1 style="margin:0 0 0.4rem;">Booking Link Unavailable</h1>
      <p style="color:var(--text-muted);margin:0;">{errorMsg || 'This scheduling link is no longer active.'}</p>
    {:else if result}
      <div style="display:flex;flex-direction:column;gap:0.75rem;">
        <h1 style="margin:0;">You’re Booked!</h1>
        <p style="margin:0;color:var(--text-muted);">
          <strong>{link.title}</strong> is <strong>{result.booking.status}</strong> for
          {new Date(result.booking.start_at).toLocaleString()}. A confirmation email has been sent to {result.booking.guest_email}.
        </p>
        <div>
          <a href={result.ics_download_url} class="mwap-btn mwap-btn-primary" download>
            Download Calendar Invite (.ics)
          </a>
        </div>
      </div>
    {:else}
      <header style="margin-bottom:1rem;">
        <h1 style="margin:0 0 0.3rem;font-size:1.35rem;">{link.title}</h1>
        {#if link.description}
          <p style="margin:0 0 0.4rem;color:var(--text-muted);">{link.description}</p>
        {/if}
        <div style="display:flex;gap:0.5rem;flex-wrap:wrap;">
          <span class="cal-badge">{link.duration_minutes} min</span>
          <span class="cal-badge">{link.timezone}</span>
          {#if link.requires_approval}
            <span class="cal-badge">Requires host approval</span>
          {/if}
        </div>
      </header>

      {#if errorMsg}
        <p role="alert" style="color:var(--danger);margin:0 0 0.75rem;">{errorMsg}</p>
      {/if}

      {#if availableDays.length === 0}
        <p style="color:var(--text-muted);">No open slots available in the next {link.horizon_days} days.</p>
      {:else}
        <div class="day-strip">
          {#each availableDays as d (d)}
            <button
              type="button"
              class="mwap-btn"
              class:mwap-btn-primary={selectedDay === d}
              onclick={() => {
                selectedDay = d;
                selectedSlot = null;
              }}
            >
              {formatDayLabel(d)}
            </button>
          {/each}
        </div>

        <div class="slot-grid">
          {#each daySlots as slot (slot.start_at)}
            <button
              type="button"
              class="mwap-btn"
              class:mwap-btn-primary={selectedSlot?.start_at === slot.start_at}
              onclick={() => (selectedSlot = slot)}
            >
              {formatSlotTime(slot.start_at)}
            </button>
          {/each}
        </div>

        {#if selectedSlot}
          <form class="guest-form" onsubmit={submitBooking}>
            <h2 style="margin:0.5rem 0 0;font-size:1.05rem;">
              Confirm {formatDayLabel(selectedDay)} at {formatSlotTime(selectedSlot.start_at)}
            </h2>
            <label class="field">
              <span>Your Name</span>
              <input class="mwap-input" required bind:value={guestName} placeholder="Full name" />
            </label>
            <label class="field">
              <span>Email Address</span>
              <input class="mwap-input" type="email" required bind:value={guestEmail} placeholder="you@example.com" />
            </label>
            <label class="field">
              <span>Notes (optional)</span>
              <textarea class="mwap-input" rows="3" bind:value={guestNotes} placeholder="Topics or details…"></textarea>
            </label>

            {#if turnstileEnabled}
              <div bind:this={turnstileEl}></div>
            {/if}

            <div>
              <button type="submit" class="mwap-btn mwap-btn-primary" disabled={submitting}>
                {submitting ? 'Booking…' : 'Confirm Booking'}
              </button>
            </div>
          </form>
        {/if}
      {/if}
    {/if}
  </div>
</main>

<style>
  .book-wrap {
    max-width: 720px;
    margin: 2rem auto;
    padding: 0 1rem 3rem;
  }
  .book-card {
    padding: 1.5rem;
    display: flex;
    flex-direction: column;
    gap: 0.75rem;
  }
  .day-strip {
    display: flex;
    flex-wrap: wrap;
    gap: 0.45rem;
  }
  .slot-grid {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(115px, 1fr));
    gap: 0.5rem;
  }
  .guest-form {
    display: flex;
    flex-direction: column;
    gap: 0.75rem;
    margin-top: 0.5rem;
    padding-top: 0.75rem;
    border-top: 1px solid var(--border);
  }
  .field {
    display: flex;
    flex-direction: column;
    gap: 0.3rem;
    font-size: 0.88rem;
    font-weight: 500;
  }
</style>
