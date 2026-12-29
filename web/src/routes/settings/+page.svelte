<script lang="ts">
  import { apiFetch, ConnectedAiPanel, ProfileSettingsPanel, ThemePicker } from '@mwap/ui';
  import { ACCESS_LABELS, calendarStore, type MainCalendarAccess } from '$lib/calendar.svelte';

  interface BookingLinkItem {
    id: string;
    slug: string;
    title: string;
    duration_minutes: number;
    buffer_minutes: number;
    horizon_days: number;
    requires_approval: boolean;
    active: boolean;
  }

  interface CollaboratorItem {
    user_id: string;
    email: string;
    display_name: string;
    main_calendar_access: MainCalendarAccess;
    color: string;
    timezone: string;
  }

  // Booking links state
  let bookingLinks = $state<BookingLinkItem[]>([]);
  let newLinkSlug = $state('');
  let newLinkTitle = $state('');
  let newLinkDuration = $state(30);
  let newLinkBuffer = $state(15);
  let newLinkHorizon = $state(14);
  let newLinkApproval = $state(false);
  let bookingMsg = $state('');

  // Collaborators & Shared Calendars state
  let collaborators = $state<CollaboratorItem[]>([]);
  let inviteEmail = $state('');
  let inviteName = $state('');
  let inviteColor = $state('#9333ea');
  let inviteAccess = $state<MainCalendarAccess>('availability_only');
  let inviteMsg = $state('');

  async function loadHouseholdSettings() {
    if (!calendarStore.isHousehold) return;
    try {
      const b = await apiFetch<{ booking_links: BookingLinkItem[] }>('/api/calendar/booking-links');
      bookingLinks = b.booking_links || [];
    } catch {
      bookingLinks = [];
    }
    try {
      const c = await apiFetch<{ collaborators: CollaboratorItem[] }>('/api/calendar/collaborators');
      collaborators = c.collaborators || [];
    } catch {
      collaborators = [];
    }
  }

  async function createBookingLink(e: SubmitEvent) {
    e.preventDefault();
    if (!newLinkSlug.trim() || !newLinkTitle.trim()) return;
    bookingMsg = '';
    try {
      await apiFetch('/api/calendar/booking-links', {
        method: 'POST',
        body: JSON.stringify({
          slug: newLinkSlug.trim().toLowerCase(),
          title: newLinkTitle.trim(),
          duration_minutes: Number(newLinkDuration),
          buffer_minutes: Number(newLinkBuffer),
          horizon_days: Number(newLinkHorizon),
          timezone: calendarStore.timezone,
          requires_approval: newLinkApproval
        })
      });
      bookingMsg = `Created public booking link /book/${newLinkSlug.trim().toLowerCase()}`;
      newLinkSlug = '';
      newLinkTitle = '';
      await loadHouseholdSettings();
    } catch (err) {
      bookingMsg = err instanceof Error ? err.message : 'Failed to create booking link.';
    }
  }

  async function deleteBookingLink(id: string) {
    await apiFetch(`/api/calendar/booking-links/${encodeURIComponent(id)}`, { method: 'DELETE' });
    await loadHouseholdSettings();
  }

  async function inviteCollaborator(e: SubmitEvent) {
    e.preventDefault();
    if (!inviteEmail.trim()) return;
    inviteMsg = '';
    try {
      await apiFetch('/api/calendar/collaborators/invite', {
        method: 'POST',
        body: JSON.stringify({
          email: inviteEmail.trim(),
          display_name: inviteName.trim(),
          color: inviteColor,
          main_calendar_access: inviteAccess,
          timezone: calendarStore.timezone
        })
      });
      inviteMsg = `Invited ${inviteEmail.trim()} with their own separate calendar (Main Calendar access: ${ACCESS_LABELS[inviteAccess]}).`;
      inviteEmail = '';
      inviteName = '';
      inviteAccess = 'availability_only';
      await loadHouseholdSettings();
    } catch (err) {
      inviteMsg = err instanceof Error ? err.message : 'Failed to invite collaborator.';
    }
  }

  async function updateCollaboratorAccess(userId: string, access: MainCalendarAccess) {
    inviteMsg = '';
    try {
      await apiFetch(`/api/calendar/collaborators/${encodeURIComponent(userId)}`, {
        method: 'PATCH',
        body: JSON.stringify({ main_calendar_access: access })
      });
      inviteMsg = `Updated collaborator access to ${ACCESS_LABELS[access]}.`;
      await loadHouseholdSettings();
    } catch (err) {
      inviteMsg = err instanceof Error ? err.message : 'Failed to update permission.';
    }
  }

  $effect(() => {
    if (calendarStore.isHousehold) {
      void loadHouseholdSettings();
    }
  });
</script>

<svelte:head>
  <title>Settings — Calendar</title>
</svelte:head>

<section class="cal-page">
  <header class="cal-header">
    <div>
      <h1 style="margin:0;">Settings</h1>
      <p style="margin:0.25rem 0 0;color:var(--text-muted);">
        Manage your profile, timezone, appearance, collaborators &amp; visibility permissions, booking links, and connected AI / MCP clients.
      </p>
    </div>
  </header>

  <section id="profile" class="mwap-card" style="padding:1.25rem;">
    <ProfileSettingsPanel
      user={calendarStore.me?.user ?? null}
      me={calendarStore.me}
      enabledFields={{ timezone: true, phone: true }}
      onUpdated={() => void calendarStore.refresh()}
    />
  </section>

  {#if calendarStore.isHousehold}
    <section id="sources" class="mwap-card" style="padding:1.25rem;display:flex;flex-direction:column;gap:0.75rem;">
      <div>
        <h2 style="margin:0 0 0.25rem;font-size:1.15rem;">Import &amp; Calendar Sources</h2>
        <p style="margin:0;color:var(--text-muted);font-size:0.9rem;">
          Google Calendar sync, multiple Gmail scraping accounts, M365 / ICS feeds, and Screenshot AI imports are managed in the unified Import Hub.
        </p>
      </div>
      <div style="display:flex;gap:0.5rem;flex-wrap:wrap;">
        <a href="/import?tab=screenshot" class="mwap-btn">Screenshot AI Import</a>
        <a href="/import?tab=gmail" class="mwap-btn">Gmail Scraping &amp; Google Accounts</a>
        <a href="/import?tab=external" class="mwap-btn mwap-btn-primary">Shared Google Calendar &amp; ICS Feeds</a>
      </div>
    </section>

    <section id="collaborators" class="mwap-card" style="padding:1.25rem;display:flex;flex-direction:column;gap:0.85rem;">
      <div>
        <h2 style="margin:0 0 0.3rem;font-size:1.15rem;">Collaborators &amp; Visibility Permissions</h2>
        <p style="margin:0;color:var(--text-muted);font-size:0.9rem;">
          Each invited collaborator gets their own separate personal calendar. Admins can approve individual collaborator events onto the Main Shared Calendar directly from the Calendar view, and control each collaborator’s Main Shared Calendar visibility below.
        </p>
      </div>
      {#if inviteMsg}
        <p style="margin:0;font-size:0.88rem;color:var(--accent);">{inviteMsg}</p>
      {/if}
      {#if calendarStore.isAdmin}
        <form class="ics-form" onsubmit={inviteCollaborator}>
          <input class="mwap-input" type="email" required placeholder="Collaborator email" bind:value={inviteEmail} />
          <input class="mwap-input" placeholder="Display name" bind:value={inviteName} />
          <select class="mwap-input" bind:value={inviteAccess} aria-label="Main Shared Calendar access level">
            {#each Object.entries(ACCESS_LABELS) as [k, label] (k)}
              <option value={k}>{label}</option>
            {/each}
          </select>
          <label style="display:inline-flex;align-items:center;gap:0.5rem;font-size:0.88rem;">
            <span>Calendar color</span>
            <input type="color" bind:value={inviteColor} style="height:36px;width:48px;border:0;background:transparent;" />
          </label>
          <div>
            <button type="submit" class="mwap-btn mwap-btn-primary">Invite Collaborator</button>
          </div>
        </form>
      {/if}
      {#if collaborators.length === 0}
        <p style="margin:0;color:var(--text-muted);font-size:0.88rem;">No collaborators invited yet.</p>
      {:else}
        {#each collaborators as c (c.user_id)}
          <div class="integration-box" style="flex-direction:row;justify-content:space-between;align-items:center;flex-wrap:wrap;">
            <div style="display:flex;align-items:center;gap:0.55rem;flex-wrap:wrap;">
              <span style="width:12px;height:12px;border-radius:999px;background:{c.color || '#9333ea'};display:inline-block;"></span>
              <strong>{c.display_name}</strong>
              <span style="color:var(--text-muted);font-size:0.86rem;">{c.email}</span>
            </div>
            <label style="display:inline-flex;align-items:center;gap:0.45rem;font-size:0.84rem;">
              <span style="color:var(--text-muted);">Main Calendar:</span>
              <select
                class="mwap-input"
                style="width:auto;min-height:36px;"
                value={c.main_calendar_access || 'availability_only'}
                onchange={(e) =>
                  updateCollaboratorAccess(c.user_id, (e.currentTarget as HTMLSelectElement).value as MainCalendarAccess)}
              >
                {#each Object.entries(ACCESS_LABELS) as [k, label] (k)}
                  <option value={k}>{label}</option>
                {/each}
              </select>
            </label>
          </div>
        {/each}
      {/if}
    </section>

    <section id="booking-links" class="mwap-card" style="padding:1.25rem;display:flex;flex-direction:column;gap:0.85rem;">
      <div>
        <h2 style="margin:0 0 0.3rem;font-size:1.15rem;">Public Scheduling / Booking Links</h2>
        <p style="margin:0;color:var(--text-muted);font-size:0.9rem;">
          Share unauthenticated <code>/book/&lt;slug&gt;</code> links protected by Cloudflare Turnstile. Live availability merges Main Shared Calendar, admin-approved collaborator events, Google Calendar, and M365 Busy feeds.
        </p>
      </div>
      {#if bookingMsg}
        <p style="margin:0;font-size:0.88rem;color:var(--accent);">{bookingMsg}</p>
      {/if}
      <form class="ics-form" onsubmit={createBookingLink}>
        <input class="mwap-input" required placeholder="Slug (e.g. 30min)" bind:value={newLinkSlug} />
        <input class="mwap-input" required placeholder="Title (e.g. 30-Min Chat)" bind:value={newLinkTitle} />
        <select class="mwap-input" bind:value={newLinkDuration}>
          <option value={15}>15 minutes</option>
          <option value={30}>30 minutes</option>
          <option value={45}>45 minutes</option>
          <option value={60}>60 minutes</option>
          <option value={90}>90 minutes</option>
        </select>
        <input class="mwap-input" type="number" min="0" max="120" placeholder="Buffer mins" bind:value={newLinkBuffer} />
        <input class="mwap-input" type="number" min="1" max="90" placeholder="Horizon days" bind:value={newLinkHorizon} />
        <label style="display:inline-flex;align-items:center;gap:0.45rem;font-size:0.88rem;">
          <input type="checkbox" bind:checked={newLinkApproval} />
          <span>Require approval</span>
        </label>
        <div>
          <button type="submit" class="mwap-btn mwap-btn-primary">Create Booking Link</button>
        </div>
      </form>
      {#if bookingLinks.length > 0}
        <div style="display:flex;flex-direction:column;gap:0.5rem;">
          {#each bookingLinks as bl (bl.id)}
            <div class="integration-box" style="flex-direction:row;justify-content:space-between;align-items:center;flex-wrap:wrap;">
              <div>
                <strong>{bl.title}</strong>
                <a href="/book/{bl.slug}" style="margin-left:0.5rem;font-size:0.86rem;">/book/{bl.slug}</a>
                <span class="cal-badge" style="margin-left:0.4rem;">{bl.duration_minutes}m</span>
              </div>
              <button type="button" class="mwap-btn" style="color:var(--danger);" onclick={() => deleteBookingLink(bl.id)}>
                Delete
              </button>
            </div>
          {/each}
        </div>
      {/if}
    </section>
  {/if}

  <section id="account" class="mwap-card" style="padding:1.25rem;">
    <h2 style="margin:0 0 0.75rem;font-size:1.1rem;">Appearance</h2>
    <ThemePicker />
  </section>

  {#if calendarStore.isHousehold}
    <section id="mcp" class="mwap-card" style="padding:1.25rem;">
      <ConnectedAiPanel />
    </section>
  {/if}

  <section id="notifications" class="mwap-card" style="padding:1.25rem;">
    <h2 style="margin:0 0 0.5rem;font-size:1.1rem;">Notifications</h2>
    <p style="margin:0;color:var(--text-muted);">
      Booking confirmations and Gmail-detected event notifications are delivered via the Calendar notification center and email when configured.
    </p>
  </section>
</section>

<style>
  .integration-box {
    border: 1px solid var(--border);
    border-radius: var(--r-md);
    padding: 0.9rem;
    background: var(--surface-2);
    display: flex;
    flex-direction: column;
    gap: 0.75rem;
  }
  .ics-form {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 0.65rem;
    align-items: end;
  }
  @media (max-width: 720px) {
    .ics-form {
      grid-template-columns: 1fr;
    }
  }
</style>
