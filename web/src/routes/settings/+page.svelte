<script lang="ts">
  import { ConnectedAiPanel, ProfileSettingsPanel, ThemePicker } from '@mwap/ui';
  import { calendarStore } from '$lib/calendar.svelte';
</script>

<section class="cal-page">
  <header class="cal-header">
    <div>
      <h1 style="margin:0;">Settings</h1>
      <p style="margin:0.25rem 0 0;color:var(--text-muted);">
        Manage your profile, timezone, appearance, and connected AI / MCP clients.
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
      Booking confirmations, shift request updates, and AI triage notifications are delivered via the Calendar notification center and email when configured.
    </p>
  </section>
</section>
