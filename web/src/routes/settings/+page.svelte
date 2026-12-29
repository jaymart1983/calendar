<script lang="ts">
  import { goto } from '$app/navigation';
  import { ConnectedAiPanel, ProfileSettingsPanel, ThemePicker } from '@mwap/ui';
  import {
    ACCESS_LABELS,
    calendarStore,
    calFetch,
    type CalendarProfile,
    type DomainRole,
    type MainCalendarAccess,
    type PrivacyMode
  } from '$lib/calendar.svelte';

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

  // Booking links state
  let bookingLinks = $state<BookingLinkItem[]>([]);
  let newLinkSlug = $state('');
  let newLinkTitle = $state('');
  let newLinkDuration = $state(30);
  let newLinkBuffer = $state(15);
  let newLinkHorizon = $state(14);
  let newLinkApproval = $state(false);
  let bookingMsg = $state('');

  // Managed Users & Collaborators state (email is OPTIONAL!)
  let collaborators = $state<CalendarProfile[]>([]);
  let newName = $state('');
  let newEmail = $state('');
  let newPhone = $state('');
  let newRole = $state<DomainRole>('contributor');
  let newColor = $state('#9333ea');
  let newAccess = $state<MainCalendarAccess>('availability_only');
  let newMirrorToGoogle = $state(true);
  let newBlocksBooking = $state(true);
  let newPrivacyMode = $state<PrivacyMode>('full_title');
  let inviteMsg = $state('');

  // Inline edit email / phone / name for any managed user
  let editingUserId = $state('');
  let editUserName = $state('');
  let editUserEmail = $state('');
  let editUserPhone = $state('');
  let editUserRole = $state<DomainRole>('contributor');
  let busyUserId = $state('');

  const canManageHousehold = $derived(calendarStore.isHousehold || calendarStore.realIsAdmin);

  async function loadHouseholdSettings() {
    if (!canManageHousehold) return;
    try {
      const b = await calFetch<{ booking_links: BookingLinkItem[] }>('/api/calendar/booking-links');
      bookingLinks = b.booking_links || [];
    } catch {
      bookingLinks = [];
    }
    try {
      const c = await calFetch<{ collaborators: CalendarProfile[] }>('/api/calendar/collaborators');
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
      await calFetch('/api/calendar/booking-links', {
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
    await calFetch(`/api/calendar/booking-links/${encodeURIComponent(id)}`, { method: 'DELETE' });
    await loadHouseholdSettings();
  }

  async function createManagedUser(e: SubmitEvent) {
    e.preventDefault();
    if (!newName.trim() && !newEmail.trim()) return;
    inviteMsg = '';
    try {
      const res = await calFetch<{ collaborator: CalendarProfile; invite_sent?: boolean }>(
        '/api/calendar/collaborators',
        {
          method: 'POST',
          body: JSON.stringify({
            display_name: newName.trim(),
            email: newEmail.trim(),
            phone: newPhone.trim(),
            domain_role: newRole,
            color: newColor,
            main_calendar_access: newAccess,
            mirror_to_google: newMirrorToGoogle,
            blocks_booking: newBlocksBooking,
            privacy_mode: newPrivacyMode,
            timezone: calendarStore.timezone
          })
        }
      );
      inviteMsg = res.collaborator.email
        ? `Created ${res.collaborator.display_name} with their own calendar${res.invite_sent ? ' and sent login/invite email' : ''}.`
        : `Created managed user ${res.collaborator.display_name} (no email required yet — link an email anytime to send a login invite).`;
      newName = '';
      newEmail = '';
      newPhone = '';
      newRole = 'contributor';
      newAccess = 'availability_only';
      await Promise.all([loadHouseholdSettings(), calendarStore.loadAllUsers()]);
    } catch (err) {
      inviteMsg = err instanceof Error ? err.message : 'Failed to create managed user.';
    }
  }

  function startEditUser(u: CalendarProfile) {
    editingUserId = u.user_id;
    editUserName = u.display_name || '';
    editUserEmail = u.email || '';
    editUserPhone = u.phone || '';
    editUserRole = u.domain_role === 'member' ? 'member' : 'contributor';
  }

  async function saveEditUser(e: SubmitEvent) {
    e.preventDefault();
    if (!editingUserId) return;
    busyUserId = editingUserId;
    inviteMsg = '';
    try {
      await calFetch(`/api/calendar/collaborators/${encodeURIComponent(editingUserId)}`, {
        method: 'PATCH',
        body: JSON.stringify({
          display_name: editUserName.trim(),
          email: editUserEmail.trim(),
          phone: editUserPhone.trim(),
          domain_role: editUserRole
        })
      });
      editingUserId = '';
      inviteMsg = 'Saved user profile details.';
      await Promise.all([loadHouseholdSettings(), calendarStore.loadAllUsers()]);
    } catch (err) {
      inviteMsg = err instanceof Error ? err.message : 'Failed to update user.';
    } finally {
      busyUserId = '';
    }
  }

  async function sendInviteLink(u: CalendarProfile) {
    busyUserId = u.user_id;
    inviteMsg = '';
    try {
      const res = await calFetch<{ invited_to: string }>(
        `/api/calendar/collaborators/${encodeURIComponent(u.user_id)}/send-invite`,
        { method: 'POST' }
      );
      inviteMsg = `Sent login / invite link to ${res.invited_to} and allowlisted account.`;
    } catch (err) {
      inviteMsg = err instanceof Error ? err.message : 'Failed to send login invite.';
    } finally {
      busyUserId = '';
    }
  }

  async function switchToProfile(u: CalendarProfile) {
    await calendarStore.setActAsUser(u.user_id);
    await goto('/');
  }

  async function updateCollaboratorAccess(userId: string, access: MainCalendarAccess) {
    inviteMsg = '';
    try {
      await calFetch(`/api/calendar/collaborators/${encodeURIComponent(userId)}`, {
        method: 'PATCH',
        body: JSON.stringify({ main_calendar_access: access })
      });
      inviteMsg = `Updated visibility permission to ${ACCESS_LABELS[access]}.`;
      await loadHouseholdSettings();
    } catch (err) {
      inviteMsg = err instanceof Error ? err.message : 'Failed to update permission.';
    }
  }

  $effect(() => {
    void calendarStore.actAsUserId;
    if (canManageHousehold) {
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
        Manage your profile, timezone, appearance, managed users &amp; visibility permissions, booking links, and connected AI / MCP clients.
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

  {#if canManageHousehold}
    <section id="sources" class="mwap-card" style="padding:1.25rem;display:flex;flex-direction:column;gap:0.75rem;">
      <div>
        <h2 style="margin:0 0 0.25rem;font-size:1.15rem;">Import &amp; Calendar Sources</h2>
        <p style="margin:0;color:var(--text-muted);font-size:0.9rem;">
          Bidirectional Sync Calendar(s), one-way Import Calendars (M365 ICS &amp; per-user Google sub-calendars), optional Gmail scraping, and Screenshot AI imports are managed in the unified Import Hub.
        </p>
      </div>
      <div style="display:flex;gap:0.5rem;flex-wrap:wrap;">
        <a href="/import?tab=screenshot" class="mwap-btn">Screenshot AI Import</a>
        <a href="/import?tab=gmail" class="mwap-btn">Gmail Scraping &amp; Google Accounts</a>
        <a href="/import?tab=external" class="mwap-btn mwap-btn-primary">Sync &amp; Import Calendars</a>
      </div>
    </section>

    <section id="collaborators" class="mwap-card" style="padding:1.25rem;display:flex;flex-direction:column;gap:0.9rem;">
      <div>
        <h2 style="margin:0 0 0.3rem;font-size:1.15rem;">Managed Users, Collaborators &amp; Visibility Permissions</h2>
        <p style="margin:0;color:var(--text-muted);font-size:0.9rem;">
          Create managed user profiles with just a Display Name (email is <strong>optional</strong> — link an email later and send a login invite anytime). Each user gets their own separate calendar &amp; optional Google sub-calendar, and admins can click <strong>Switch to Profile</strong> to manage their calendar directly.
        </p>
      </div>
      {#if inviteMsg}
        <p style="margin:0;font-size:0.88rem;color:var(--accent);font-weight:500;">{inviteMsg}</p>
      {/if}
      {#if calendarStore.realIsAdmin}
        <form class="ics-form" onsubmit={createManagedUser}>
          <input class="mwap-input" required placeholder="Display name (required)" bind:value={newName} />
          <input class="mwap-input" type="email" placeholder="Email (optional — can link later)" bind:value={newEmail} />
          <input class="mwap-input" type="tel" placeholder="Phone (optional)" bind:value={newPhone} />
          <select class="mwap-input" bind:value={newRole} aria-label="User role">
            <option value="contributor">Role: Collaborator (separate calendar)</option>
            <option value="member">Role: Household Member</option>
          </select>
          <select class="mwap-input" bind:value={newAccess} aria-label="Main Shared Calendar access level">
            {#each Object.entries(ACCESS_LABELS) as [k, label] (k)}
              <option value={k}>{label}</option>
            {/each}
          </select>
          <select class="mwap-input" bind:value={newPrivacyMode} aria-label="Google sub-calendar privacy mode">
            <option value="full_title">Google Sub-Calendar: Full Titles</option>
            <option value="busy_only">Google Sub-Calendar: Busy Only</option>
          </select>
          <label style="display:inline-flex;align-items:center;gap:0.5rem;font-size:0.88rem;">
            <span>Calendar color</span>
            <input type="color" bind:value={newColor} style="height:36px;width:48px;border:0;background:transparent;" />
          </label>
          <div style="display:flex;flex-direction:column;gap:0.35rem;">
            <label style="display:inline-flex;align-items:center;gap:0.45rem;font-size:0.84rem;">
              <input type="checkbox" bind:checked={newMirrorToGoogle} />
              <span>Mirror to dedicated Google sub-calendar</span>
            </label>
            <label style="display:inline-flex;align-items:center;gap:0.45rem;font-size:0.84rem;">
              <input type="checkbox" bind:checked={newBlocksBooking} />
              <span>Block public booking availability</span>
            </label>
          </div>
          <div>
            <button type="submit" class="mwap-btn mwap-btn-primary">Create Managed User</button>
          </div>
        </form>
      {/if}
      {#if collaborators.length === 0}
        <p style="margin:0;color:var(--text-muted);font-size:0.88rem;">No managed users or collaborators yet.</p>
      {:else}
        {#each collaborators as c (c.user_id)}
          <div class="integration-box">
            {#if editingUserId === c.user_id}
              <form class="ics-form" onsubmit={saveEditUser}>
                <input class="mwap-input" required placeholder="Display name" bind:value={editUserName} />
                <input class="mwap-input" type="email" placeholder="Link email (optional)" bind:value={editUserEmail} />
                <input class="mwap-input" type="tel" placeholder="Phone (optional)" bind:value={editUserPhone} />
                <select class="mwap-input" bind:value={editUserRole}>
                  <option value="contributor">Collaborator</option>
                  <option value="member">Household Member</option>
                </select>
                <div style="display:flex;gap:0.45rem;flex-wrap:wrap;">
                  <button type="submit" class="mwap-btn mwap-btn-primary" disabled={busyUserId === c.user_id}>Save</button>
                  <button type="button" class="mwap-btn" onclick={() => (editingUserId = '')}>Cancel</button>
                </div>
              </form>
            {:else}
              <div style="display:flex;justify-content:space-between;align-items:center;gap:0.65rem;flex-wrap:wrap;">
                <div style="display:flex;align-items:center;gap:0.5rem;flex-wrap:wrap;">
                  <span style="width:12px;height:12px;border-radius:999px;background:{c.color || '#9333ea'};display:inline-block;"></span>
                  <strong>{c.display_name}</strong>
                  <span class="cal-badge">{c.domain_role}</span>
                  {#if c.email}
                    <span style="color:var(--text-muted);font-size:0.86rem;">{c.email}</span>
                  {:else}
                    <span class="cal-badge">No email linked yet</span>
                  {/if}
                  {#if c.phone}
                    <span style="color:var(--text-muted);font-size:0.82rem;">· {c.phone}</span>
                  {/if}
                  {#if c.calendar?.google_mirror_calendar_name}
                    <span class="cal-badge">Google: {c.calendar.google_mirror_calendar_name}</span>
                  {/if}
                </div>

                <div style="display:flex;align-items:center;gap:0.45rem;flex-wrap:wrap;">
                  {#if calendarStore.realIsAdmin}
                    <button
                      type="button"
                      class="mwap-btn mwap-btn-primary"
                      onclick={() => void switchToProfile(c)}
                    >
                      Switch to Profile
                    </button>
                    <button
                      type="button"
                      class="mwap-btn"
                      onclick={() => startEditUser(c)}
                    >
                      {c.email ? 'Edit Contact' : 'Link Email'}
                    </button>
                    {#if c.email}
                      <button
                        type="button"
                        class="mwap-btn"
                        disabled={busyUserId === c.user_id}
                        onclick={() => void sendInviteLink(c)}
                      >
                        Send Login / Invite Link
                      </button>
                    {/if}
                  {/if}
                </div>
              </div>

              <label style="display:inline-flex;align-items:center;gap:0.45rem;font-size:0.84rem;flex-wrap:wrap;">
                <span style="color:var(--text-muted);">Main Shared Calendar Visibility:</span>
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
            {/if}
          </div>
        {/each}
      {/if}
    </section>

    <section id="booking-links" class="mwap-card" style="padding:1.25rem;display:flex;flex-direction:column;gap:0.85rem;">
      <div>
        <h2 style="margin:0 0 0.3rem;font-size:1.15rem;">Public Scheduling / Booking Links</h2>
        <p style="margin:0;color:var(--text-muted);font-size:0.9rem;">
          Share unauthenticated <code>/book/&lt;slug&gt;</code> links protected by Cloudflare Turnstile. Live availability merges Main Shared Calendar, admin-approved collaborator events, Sync Calendar, and blocking Import Calendars.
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

  {#if canManageHousehold}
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
