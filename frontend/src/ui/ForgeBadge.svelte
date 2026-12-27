<script lang="ts">
  import { GitMerge } from "@lucide/svelte";
  import { Forge } from "../lib/api";
  import { forgeNames } from "../lib/vocabulary";

  // The photo is a PNG in base64; without one the mark stands alone.
  let { forge, size = 16, photo = "" }: { forge: Forge; size?: number; photo?: string } = $props();
</script>

<span
  class="badge"
  class:has-photo={photo}
  style:--size="{size}px"
  title={forgeNames[forge]}
  aria-label={forgeNames[forge]}
  role="img"
>
  {#if photo}
    <img src="data:image/png;base64,{photo}" alt="" decoding="sync">
  {/if}
  <span class="mark">
    {#if forge === Forge.GitLab}
      <GitMerge size="100%" strokeWidth={2.5} />
    {:else}
      <!-- mark-github-16 of Octicons, unchanged. Its terms: black or white, no plate, clear of the photo. -->
      <svg viewBox="0 0 16 16" fill="currentColor" aria-hidden="true">
        <path
          d="M6.766 11.328c-2.063-.25-3.516-1.734-3.516-3.656 0-.781.281-1.625.75-2.188-.203-.515-.172-1.609.063-2.062.625-.078 1.468.25 1.968.703.594-.187 1.219-.281 1.985-.281.765 0 1.39.094 1.953.265.484-.437 1.344-.765 1.969-.687.218.422.25 1.515.046 2.047.5.593.766 1.39.766 2.203 0 1.922-1.453 3.375-3.547 3.64.531.344.89 1.094.89 1.954v1.625c0 .468.391.734.86.547C13.781 14.359 16 11.53 16 8.03 16 3.61 12.406 0 7.984 0 3.563 0 0 3.61 0 8.031a7.88 7.88 0 0 0 5.172 7.422c.422.156.828-.125.828-.547v-1.25c-.219.094-.5.156-.75.156-1.031 0-1.64-.562-2.078-1.609-.172-.422-.36-.672-.719-.719-.187-.015-.25-.093-.25-.187 0-.188.313-.328.625-.328.453 0 .844.281 1.25.86.313.452.64.655 1.031.655s.641-.14 1-.5c.266-.265.47-.5.657-.656"
        />
      </svg>
    {/if}
  </span>
</span>

<style>
  .badge {
    --mark: var(--size);
    position: relative;
    display: inline-block;
    flex: none;
    width: var(--size);
    height: var(--size);
    color: #000;
  }

  .has-photo {
    --mark: calc(var(--size) * 0.4375);
  }

  /* On a filled button the mark is white like the label. */
  :global(.button.primary) .badge {
    color: inherit;
  }

  img {
    display: block;
    width: 100%;
    height: 100%;
    border-radius: 50%;
    background: #fff;
    /* The mark lies on the window, in a notch that leaves it a sixth of its width clear all around. */
    mask: radial-gradient(
      circle at calc(100% - var(--mark) / 2 + 2px) calc(100% - var(--mark) / 2 + 2px),
      transparent calc(var(--mark) * 0.667),
      #000 calc(var(--mark) * 0.667 + 0.5px)
    );
  }

  .mark {
    position: absolute;
    right: 0;
    bottom: 0;
    width: var(--mark);
    height: var(--mark);
  }

  .has-photo .mark {
    right: -2px;
    bottom: -2px;
  }

  .mark :global(svg) {
    display: block;
  }

  @media (prefers-color-scheme: dark) {
    .badge {
      color: #fff;
    }
  }
</style>
