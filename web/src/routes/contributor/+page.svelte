<script lang="ts">
  import { calendarStore } from '$lib/calendar.svelte';
</script>

<section class="cal-page">
  <header class="cal-header">
    <div>
      <h1 style="margin:0;">My Schedule &amp; Shifts</h1>
      <p style="margin:0.25rem 0 0;color:var(--text-muted);">
        Manage your availability blocks and respond to assigned babysitting shift requests.
      </p>
    </div>
  </header>

  <div class="mwap-card" style="padding:1.25rem;">
    <p style="margin:0;color:var(--text-muted);">
      Signed in as {calendarStore.calMe?.profile?.email || calendarStore.me?.user?.email || 'contributor'}.
    </p>
  </div>
</section>
