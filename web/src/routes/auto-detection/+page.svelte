<script lang="ts">
  import { goto } from '$app/navigation';

  $effect(() => {
    void goto('/import?tab=gmail', { replaceState: true });
  });
</script>

<svelte:head>
  <title>Redirecting to Import — Calendar</title>
</svelte:head>

<section class="cal-page">
  <div class="mwap-card" style="padding:1.5rem;color:var(--text-muted);">
    Redirecting to <a href="/import?tab=gmail">Import &amp; Sources (Gmail Scraping)</a>…
  </div>
</section>
