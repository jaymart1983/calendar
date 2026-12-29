<script lang="ts">
  import '../app.css';
  import type { Snippet } from 'svelte';
  import { page } from '$app/state';
  import { apiFetch, AppShell, SignInCard, themeStore, type NavItem } from '@mwap/ui';
  import { calendarStore } from '$lib/calendar.svelte';

  let { children }: { children: Snippet } = $props();

  const isPublicBookingRoute = $derived(page.url.pathname.startsWith('/book/'));

  const navItems = $derived.by<NavItem[]>(() => {
    if (calendarStore.isCollaborator && !calendarStore.realIsAdmin) {
      return [
        { href: '/', label: 'Calendar' },
        { href: '/import', label: 'Import' },
        { href: '/settings', label: 'Settings' }
      ];
    }
    if (calendarStore.isActingAs) {
      return [
        { href: '/', label: 'Calendar' },
        { href: '/import', label: 'Import' },
        { href: '/settings', label: 'Settings' }
      ];
    }
    return [
      { href: '/', label: 'Calendar' },
      {
        href: '/import',
        label: 'Import',
        badge: calendarStore.calMe?.pending_triage || undefined
      },
      { href: '/assistant', label: 'Assistant' },
      { href: '/settings', label: 'Settings' }
    ];
  });

  async function handleLogout() {
    try {
      await calendarStore.clearActAs();
      await apiFetch('/auth/logout', { method: 'POST' });
    } catch {
      // Clear local state regardless.
    }
    await calendarStore.refresh();
  }

  $effect(() => {
    const cleanup = themeStore.init();
    if (!isPublicBookingRoute) {
      void calendarStore.refresh();
    }
    if (typeof window !== 'undefined' && 'serviceWorker' in navigator) {
      navigator.serviceWorker.register('/sw.js').catch(() => {});
    }
    return cleanup;
  });

  const nextPath = $derived(page.url.pathname + page.url.search);
  const authError = $derived(page.url.searchParams.get('auth_error') || '');

  const switchableUsers = $derived(
    calendarStore.allUsers.filter((u) => u.active && u.user_id !== calendarStore.me?.user?.id)
  );
</script>

{#if isPublicBookingRoute}
  {@render children()}
{:else if !calendarStore.loaded}
  <div style="min-height:100dvh;display:grid;place-items:center;color:var(--text-muted);">
    Loading Calendar…
  </div>
{:else if !calendarStore.authenticated}
  <SignInCard
    appName={calendarStore.me?.app_name || 'Calendar'}
    logoSrc="/logo.svg"
    {nextPath}
    error={authError}
    devLogin={Boolean(calendarStore.me?.dev_login)}
    onDevSignedIn={() => void calendarStore.refresh()}
    onSignedIn={() => void calendarStore.refresh()}
  />
{:else}
  {#if calendarStore.isActingAs}
    <div class="act-as-banner" role="status" aria-live="polite">
      <span>
        Viewing &amp; editing as <strong>{calendarStore.actingAsName}</strong> (Admin Mode)
      </span>
      <button
        type="button"
        class="act-as-exit-btn"
        onclick={() => void calendarStore.clearActAs()}
      >
        Switch Back to Admin
      </button>
    </div>
  {/if}

  <AppShell
    appName={calendarStore.me?.app_name || 'Calendar'}
    logoSrc="/logo.svg"
    currentPath={page.url.pathname}
    {navItems}
    user={calendarStore.me?.user ?? null}
    profileHref="/settings#profile"
    accountHref="/settings#account"
    notificationsHref="/settings#notifications"
    version={calendarStore.me?.version}
    onLogout={handleLogout}
  >
    {#snippet headerActions()}
      {#if calendarStore.realIsAdmin && switchableUsers.length > 0}
        <select
          class="act-as-select"
          aria-label="Switch active user profile (Admin Mode)"
          value={calendarStore.actAsUserId}
          onchange={(e) => void calendarStore.setActAsUser((e.currentTarget as HTMLSelectElement).value)}
        >
          <option value="">Admin: {calendarStore.realAdminName}</option>
          {#each switchableUsers as u (u.user_id)}
            <option value={u.user_id}>
              Act as: {u.display_name || u.email} ({u.domain_role})
            </option>
          {/each}
        </select>
      {/if}
    {/snippet}
    {@render children()}
  </AppShell>
{/if}

<style>
  .act-as-banner {
    position: sticky;
    top: 0;
    z-index: 60;
    display: flex;
    align-items: center;
    justify-content: center;
    gap: 0.75rem;
    flex-wrap: wrap;
    padding: 0.5rem 1rem;
    background: var(--accent);
    color: #fff;
    font-size: 0.875rem;
  }
  .act-as-exit-btn {
    border: 1px solid rgba(255, 255, 255, 0.7);
    background: rgba(255, 255, 255, 0.16);
    color: #fff;
    border-radius: 999px;
    padding: 0.2rem 0.7rem;
    font-size: 0.8rem;
    font-weight: 600;
    cursor: pointer;
  }
  .act-as-exit-btn:hover {
    background: rgba(255, 255, 255, 0.28);
  }
  .act-as-select {
    max-width: 210px;
    min-height: 34px;
    padding: 0.25rem 0.5rem;
    border-radius: 8px;
    border: 1px solid var(--border);
    background: var(--surface-2);
    color: var(--text);
    font-size: 0.8rem;
  }
</style>
