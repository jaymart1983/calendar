<script lang="ts">
  import { page } from '$app/state';
</script>

<main style="max-width:680px;margin:2rem auto;padding:0 1rem;">
  <div class="mwap-card" style="padding:1.5rem;">
    <h1 style="margin:0 0 0.5rem;">Schedule Time</h1>
    <p style="margin:0;color:var(--text-muted);">Booking link: {page.params.slug}</p>
  </div>
</main>
