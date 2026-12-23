<script lang="ts">
  import type { Snippet } from "svelte";

  let {
    title,
    onclose,
    children,
    footer,
  }: {
    title: string;
    onclose: () => void;
    children: Snippet;
    footer: Snippet;
  } = $props();

  let dialog: HTMLDialogElement;

  $effect(() => {
    dialog.showModal();
  });
</script>

<dialog bind:this={dialog} {onclose} aria-label={title}>
  <header>
    <h2>{title}</h2>
  </header>
  <div class="body scroller">
    {@render children()}
  </div>
  <footer>
    {@render footer()}
  </footer>
</dialog>

<style>
  /* Sized from the viewport, never from percentages: WKWebView resolves a top-layer dialog's
     percentage heights and flex-basis differently and collapsed the body to nothing. */
  dialog {
    --gap: 8px;
    position: fixed;
    inset: var(--gap) var(--gap) auto;
    display: grid;
    grid-template-rows: auto minmax(0, 1fr) auto;
    width: auto;
    max-width: none;
    height: auto;
    max-height: calc(100vh - 2 * var(--gap));
    margin: 0;
    padding: 0;
    border: 0;
    border-radius: 12px;
    background: var(--surface-raised);
    color: inherit;
    box-shadow: var(--shadow-float);
    animation: drop 320ms var(--spring);
  }

  dialog::backdrop {
    background: var(--scrim);
    animation: fade 220ms var(--ease);
  }

  header {
    padding: 16px var(--gutter) 6px;
  }

  h2 {
    margin: 0;
    font: var(--type-title);
  }

  .body {
    min-height: 0;
    padding: 10px var(--gutter) 14px;
  }

  footer {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 8px;
    padding: 12px var(--gutter) 14px;
    border-top: 0.5px solid var(--separator);
  }

  @keyframes drop {
    from {
      transform: translateY(-16px);
      opacity: 0;
    }
  }

  @keyframes fade {
    from {
      opacity: 0;
    }
  }
</style>
