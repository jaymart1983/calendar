<script lang="ts">
  import { goto } from '$app/navigation';

  $effect(() => {
    void goto('/', { replaceState: true });
  });
</script>

<section class="cal-page">
  <div class="mwap-card" style="padding:1.5rem;">
    <h1 style="margin:0 0 0.5rem;">Shared Collaborator Calendar</h1>
    <p style="margin:0 0 1rem;color:var(--text-muted);">
      Your personal calendar and shared calendar view now live directly on the unified Calendar page.
    </p>
    <a href="/" class="mwap-btn mwap-btn-primary">Open Calendar</a>
  </div>
</section>
