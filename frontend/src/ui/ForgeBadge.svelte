<script lang="ts">
  import { Forge } from "../lib/api";
  import { forgeNames } from "../lib/vocabulary";

  let { forge, size = 16 }: { forge: Forge; size?: number } = $props();
</script>

<span
  class="badge"
  class:gitlab={forge === Forge.GitLab}
  style:--size="{size}px"
  title={forgeNames[forge]}
  aria-label={forgeNames[forge]}
  role="img"
>
  {forge === Forge.GitLab ? "GL" : "GH"}
</span>

<style>
  .badge {
    display: inline-grid;
    flex: none;
    place-items: center;
    width: var(--size);
    height: var(--size);
    border-radius: calc(var(--size) * 0.28);
    background: #24292f;
    color: #fff;
    font-size: calc(var(--size) * 0.42);
    font-weight: 700;
    letter-spacing: -0.02em;
  }

  .gitlab {
    background: #e2492f;
  }

  @media (prefers-color-scheme: dark) {
    .badge:not(.gitlab) {
      background: #f0f3f6;
      color: #24292f;
    }
  }
</style>
