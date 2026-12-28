<script lang="ts">
  import '../app.css';
  import type { Snippet } from 'svelte';
  import { page } from '$app/state';
  import { apiFetch, AppShell, SignInCard, themeStore, type NavItem } from '@mwap/ui';
  import { calendarStore } from '$lib/calendar.svelte';

  let { children }: { children: Snippet } = $props();

  const isPublicBookingRoute = $derived(page.url.pathname.startsWith('/book/'));

  const navItems = $derived.by<NavItem[]>(() => {
    if (calendarStore.isContributor) {
      return [
        {
          href: '/contributor',
          label: 'My Schedule',
          badge: calendarStore.calMe?.pending_shifts || undefined
        },
        { href: '/import', label: 'AI Import' },
        { href: '/settings', label: 'Settings' }
      ];
    }
    return [
      { href: '/', label: 'Calendar' },
      {
        href: '/triage',
        label: 'AI Triage',
        badge: calendarStore.calMe?.pending_triage || undefined
      },
      { href: '/import', label: 'Import' },
      { href: '/assistant', label: 'Assistant' },
      { href: '/settings', label: 'Settings' }
    ];
  });

  async function handleLogout() {
    try {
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
  />
{:else}
  <AppShell
    appName={calendarStore.me?.app_name || 'Calendar'}
    logoSrc="/logo.svg"
    currentPath={page.url.pathname}
    {navItems}
    user={calendarStore.me?.user ?? null}
    profileHref="/settings#profile"
    accountHref="/settings#account"
    notificationsHref="/settings#notifications"
    onLogout={handleLogout}
  >
    {@render children()}
  </AppShell>
{/if}
