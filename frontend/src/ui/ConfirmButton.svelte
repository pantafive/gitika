<script lang="ts">
  import type { Component } from "svelte";
  import { armingMilliseconds, confirms } from "../lib/confirm";
  import { t } from "../lib/i18n";

  // For an action that cannot be taken back: the first click only asks, and the question lapses.
  let {
    icon: Icon,
    label,
    question,
    onconfirm,
  }: {
    icon: Component<{ size?: number }>;
    label: string;
    question: string;
    onconfirm: () => void;
  } = $props();

  const confirmMilliseconds = 4000;

  let isConfirming = $state(false);
  let isArmed = $state(false);
  let askedAt = 0;
  let prompt = $derived(t("confirm.prompt", { action: label.toLowerCase() }));

  $effect(() => {
    if (!isConfirming) {
      isArmed = false;
      return;
    }
    const arm = setTimeout(() => (isArmed = true), armingMilliseconds);
    const lapse = setTimeout(() => (isConfirming = false), confirmMilliseconds);
    return () => {
      clearTimeout(arm);
      clearTimeout(lapse);
    };
  });

  function click(event: MouseEvent) {
    if (!isConfirming) {
      isConfirming = true;
      askedAt = event.timeStamp;
      return;
    }
    if (confirms(askedAt, event.timeStamp, event.detail)) {
      isConfirming = false;
      onconfirm();
    }
  }

  // A held Enter activates a button again on every repeat.
  function keydown(event: KeyboardEvent) {
    if (event.key === "Enter" && event.repeat) {
      event.preventDefault();
    }
  }
</script>

<button
  type="button"
  class="icon-button confirm"
  tabindex="0"
  class:confirming={isConfirming}
  title={isConfirming ? prompt : label}
  aria-label={isConfirming ? prompt : label}
  aria-disabled={isConfirming && !isArmed}
  onclick={click}
  onkeydown={keydown}
  onblur={() => (isConfirming = false)}
>
  <Icon size={16} />
  {#if isConfirming}
    <span>{question}</span>
  {/if}
</button>

<style>
  .confirm.confirming {
    display: inline-flex;
    gap: 5px;
    width: auto;
    padding: 0 9px;
    background: var(--accent-fill);
    color: var(--on-accent);
    font: var(--type-caption);
    font-weight: 600;
    white-space: nowrap;
  }

  .confirm.confirming:hover {
    background: var(--accent-fill);
    color: var(--on-accent);
    filter: brightness(0.95);
  }
</style>
