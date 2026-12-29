<script lang="ts">
  import { Bug, X } from "@lucide/svelte";
  import { t } from "../lib/i18n";
  import { copyText, type Problem } from "../lib/problems";
  import { useStore } from "../lib/store.svelte";
  import { since } from "../lib/vocabulary";

  const store = useStore();
  const id = $props.id();
  let trigger: HTMLButtonElement | undefined = $state();
  let dialog: HTMLDialogElement | undefined = $state();
  let isOpen = $state(false);
  let isFromKeyboard = false;
  let top = $state(0);
  let right = $state(0);
  let expanded: Record<number, boolean> = $state({});
  let copied = $state<number | "all" | undefined>();

  function open(event: MouseEvent) {
    if (!trigger || !dialog) return;
    isFromKeyboard = event.detail === 0;
    const box = trigger.getBoundingClientRect();
    top = box.bottom + 6;
    right = Math.max(12, window.innerWidth - box.right);
    isOpen = true;
    dialog.showModal();
    store.seeProblems();
  }

  function closed() {
    isOpen = false;
    store.seeProblems();
    trigger?.focus({ focusVisible: isFromKeyboard });
  }

  function outside(event: PointerEvent) {
    if (!dialog || event.target !== dialog) return;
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

  async function copy(problems: Problem[], which: number | "all") {
    try {
      await store.copy(copyText(problems));
      copied = which;
      setTimeout(() => {
        if (copied === which) copied = undefined;
      }, 1500);
    } catch (error) {
      store.report(t("problems.copy"), error);
    }
  }
</script>

{#if store.problems.length > 0}
  <button
    bind:this={trigger}
    type="button"
    class="icon-button trigger"
    class:alerting={store.isProblemAlerting}
    aria-label={t("problems.open")}
    aria-haspopup="dialog"
    aria-expanded={isOpen}
    aria-controls={id}
    title={t("problems.open")}
    onclick={open}
  >
    <Bug size={16} />
  </button>
{/if}

<dialog
  bind:this={dialog}
  {id}
  aria-labelledby="{id}-title"
  style:top="{top}px"
  style:right="{right}px"
  onclose={closed}
  onpointerdown={outside}
>
  <header>
    <h2 id="{id}-title">{t("problems.title")}</h2>
    <button type="button" class="link" onclick={() => void copy(store.problems, "all")}>
      {copied === "all" ? t("problems.copied") : t("problems.copyAll")}
    </button>
    <button
      type="button"
      class="icon-button"
      aria-label={t("common.close")}
      onclick={() => dialog?.close()}
    >
      <X size={16} />
    </button>
  </header>
  <ol class="scroller">
    {#each store.problems as problem (problem.id)}
      <li class:resolved={problem.resolvedAt !== undefined && !problem.isAction}>
        <div class="head">
          <span class="source">{problem.source}</span>
          <span class="when">
            {problem.resolvedAt === undefined || problem.isAction
              ? since(problem.startedAt, store.now)
              : t("problems.resolved", { time: since(problem.resolvedAt, store.now) })}
          </span>
        </div>
        {#if expanded[problem.id]}
          <pre>{problem.detail}</pre>
        {:else}
          <p class="summary">{problem.detail}</p>
        {/if}
        <div class="actions">
          <button
            type="button"
            class="link"
            aria-expanded={Boolean(expanded[problem.id])}
            onclick={() => (expanded[problem.id] = !expanded[problem.id])}
          >
            {expanded[problem.id] ? t("problems.hideDetails") : t("problems.details")}
          </button>
          <button type="button" class="link" onclick={() => void copy([problem], problem.id)}>
            {copied === problem.id ? t("problems.copied") : t("problems.copy")}
          </button>
        </div>
      </li>
    {/each}
  </ol>
</dialog>

<style>
  .trigger {
    flex: none;
    color: var(--label-secondary);
  }

  .trigger.alerting {
    color: var(--accent);
  }

  dialog {
    position: fixed;
    inset: auto;
    width: min(360px, calc(100vw - 24px));
    max-width: none;
    max-height: min(480px, calc(100vh - 80px));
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
    gap: 12px;
    padding: 10px 10px 8px 16px;
  }

  h2 {
    flex: 1;
    margin: 0;
    font: var(--type-headline);
  }

  ol {
    min-height: 0;
    margin: 0;
    padding: 0;
    list-style: none;
    overflow-y: auto;
  }

  li {
    padding: 10px 16px;
    border-top: 0.5px solid var(--separator);
  }

  .head {
    display: flex;
    align-items: baseline;
    gap: 8px;
  }

  .source {
    flex: 1;
    min-width: 0;
    font: var(--type-body);
    font-weight: 600;
    overflow-wrap: anywhere;
  }

  .resolved .source {
    color: var(--label-secondary);
  }

  .when {
    flex: none;
    color: var(--label-tertiary);
    font: var(--type-caption);
  }

  .summary {
    display: -webkit-box;
    margin: 3px 0 4px;
    overflow: hidden;
    color: var(--label-secondary);
    font: var(--type-secondary);
    overflow-wrap: anywhere;
    -webkit-box-orient: vertical;
    -webkit-line-clamp: 2;
    line-clamp: 2;
  }

  pre {
    max-height: 180px;
    margin: 6px 0 8px;
    padding: 8px 10px;
    overflow: auto;
    border-radius: 6px;
    color: var(--label-secondary);
    background: var(--fill);
    font: 11px / 1.45 var(--mono);
    white-space: pre-wrap;
    overflow-wrap: anywhere;
    user-select: text;
  }

  .actions {
    display: flex;
    gap: 14px;
  }

  .link {
    padding: 0;
    border: 0;
    color: var(--accent-text);
    background: none;
    font: var(--type-secondary);
    cursor: pointer;
  }

  .link:focus-visible {
    outline: var(--focus-ring);
    outline-offset: 2px;
    border-radius: 3px;
  }

  @keyframes appear {
    from {
      opacity: 0;
      transform: translateY(-3px);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    dialog[open] {
      animation: none;
    }
  }
</style>
