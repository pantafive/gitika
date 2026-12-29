<script lang="ts">
  import { CircleHelp, X } from "@lucide/svelte";
  import type { Snippet } from "svelte";
  import { t } from "../lib/i18n";

  let { title, children }: { title: string; children: Snippet } = $props();
  const id = $props.id();
  let trigger: HTMLButtonElement;
  let dialog: HTMLDialogElement;
  let isOpen = $state(false);
  let isFromKeyboard = false;
  let top = $state(0);
  let left = $state(0);

  function position() {
    if (!isOpen) return;
    const margin = 12;
    const gap = 8;
    const box = trigger.getBoundingClientRect();
    left = Math.max(margin, Math.min(box.left, window.innerWidth - dialog.offsetWidth - margin));
    const below = box.bottom + gap;
    top = Math.max(
      margin,
      below + dialog.offsetHeight <= window.innerHeight - margin
        ? below
        : Math.min(
            box.top - gap - dialog.offsetHeight,
            window.innerHeight - dialog.offsetHeight - margin,
          ),
    );
  }

  function open(event: MouseEvent) {
    isFromKeyboard = event.detail === 0;
    isOpen = true;
    dialog.showModal();
    position();
  }

  function closed() {
    isOpen = false;
    trigger.focus({ focusVisible: isFromKeyboard });
  }

  function outside(event: PointerEvent) {
    if (event.target !== dialog) return;
    const box = dialog.getBoundingClientRect();
    if (
      event.clientX < box.left ||
      event.clientX > box.right ||
      event.clientY < box.top ||
      event.clientY > box.bottom
    ) {
      dialog.close();
    }
  }
</script>

<svelte:window onresize={position} />

<button
  bind:this={trigger}
  type="button"
  class="icon-button help-trigger"
  aria-label={title}
  aria-haspopup="dialog"
  aria-expanded={isOpen}
  aria-controls={id}
  {title}
  onclick={open}
>
  <CircleHelp size={16} />
</button>

<dialog
  bind:this={dialog}
  {id}
  aria-labelledby="{id}-title"
  style:top="{top}px"
  style:left="{left}px"
  onclose={closed}
  onpointerdown={outside}
>
  <header>
    <h2 id="{id}-title">{title}</h2>
    <button
      type="button"
      class="icon-button"
      aria-label={t("common.close")}
      onclick={() => dialog.close()}
    >
      <X size={16} />
    </button>
  </header>
  <div class="body scroller">{@render children()}</div>
</dialog>

<style>
  .help-trigger {
    flex: none;
    color: var(--label-secondary);
  }

  .help-trigger:hover {
    color: var(--accent-text);
  }

  dialog {
    position: fixed;
    inset: auto;
    width: min(380px, calc(100vw - 24px));
    max-width: none;
    max-height: calc(100vh - 24px);
    margin: 0;
    padding: 0;
    border: 0.5px solid var(--separator);
    border-radius: 12px;
    color: var(--label);
    background: var(--surface-raised);
    box-shadow: var(--shadow-float);
    overflow: hidden;
  }

  dialog[open] {
    display: flex;
    flex-direction: column;
    animation: appear 160ms var(--ease);
  }

  dialog::backdrop {
    background: transparent;
  }

  header {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    padding: 12px 12px 8px 16px;
  }

  h2 {
    margin: 0;
    font: var(--type-headline);
  }

  .body {
    min-height: 0;
    padding: 0 16px 16px;
    font: var(--type-secondary);
    color: var(--label-secondary);
    overflow-wrap: anywhere;
  }

  .body :global(h3) {
    margin: 14px 0 4px;
    color: var(--label);
    font: var(--type-headline);
  }

  .body :global(h3:first-child) {
    margin-top: 4px;
  }

  .body :global(p) {
    margin: 0;
  }

  .body :global(p + p) {
    margin-top: 8px;
  }

  @keyframes appear {
    from {
      opacity: 0;
      transform: translateY(3px);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    dialog[open] {
      animation: none;
    }
  }
</style>
