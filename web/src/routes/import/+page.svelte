<script lang="ts">
  import { page } from '$app/state';

  const isShared = $derived(page.url.searchParams.get('shared') === '1');
</script>

<section class="cal-page">
  <header class="cal-header">
    <div>
      <h1 style="margin:0;">Screenshot-to-Calendar AI Import</h1>
      <p style="margin:0.25rem 0 0;color:var(--text-muted);">
        Share or upload a flyer, text message, or school schedule screenshot to extract events.
      </p>
    </div>
  </header>

  <div class="mwap-card" style="padding:1.25rem;">
    {#if isShared}
      <p style="margin:0;font-weight:600;">Shared screenshot received from mobile Share Sheet.</p>
    {:else}
      <p style="margin:0;color:var(--text-muted);">
        Screenshot upload &amp; Gemini multimodal parser activates in the AI Import workflow.
      </p>
    {/if}
  </div>
</section>
