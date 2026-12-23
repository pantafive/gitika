<script lang="ts" generics="T extends string">
  import type { Component } from "svelte";

  interface Option {
    value: T;
    label: string;
    icon?: Component<{ size?: number }>;
    badge?: string;
  }

  let {
    options,
    value = $bindable(),
    label,
    onchange,
    stretch = false,
  }: {
    options: Option[];
    value: T;
    label: string;
    onchange?: (value: T) => void;
    stretch?: boolean;
  } = $props();

  const name = $props.id();

  function choose(next: T) {
    value = next;
    onchange?.(next);
  }
</script>

<fieldset class="segmented" class:stretch={stretch} aria-label={label}>
  {#each options as option (option.value)}
    <label class:checked={option.value === value} title={option.icon ? option.label : undefined}>
      <input
        type="radio"
        class="visually-hidden"
        {name}
        value={option.value}
        aria-label={option.icon ? option.label : undefined}
        checked={option.value === value}
        onchange={() => choose(option.value)}
      >
      {#if option.icon}
        <span class="option-icon"><option.icon size={16} /></span>
      {/if}
      <span class="option-label">{option.label}</span>
      {#if option.badge}
        <span class="badge">{option.badge}</span>
      {/if}
    </label>
  {/each}
</fieldset>

<style>
  .segmented {
    display: inline-flex;
    gap: 1px;
    margin: 0;
    padding: 1px;
    border: 0;
    border-radius: 7px;
    background: var(--fill-strong);
  }

  .stretch {
    display: flex;
  }

  label {
    position: relative;
    display: inline-flex;
    flex: 1;
    align-items: center;
    justify-content: center;
    gap: 5px;
    height: calc(var(--control-height) - 2px);
    padding: 0 11px;
    border-radius: 6px;
    font: var(--type-callout);
    white-space: nowrap;
    transition: background-color 120ms var(--ease);
  }

  .checked {
    background: var(--control);
    box-shadow: var(--shadow);
    font-weight: 500;
  }

  .badge {
    min-width: 18px;
    height: 17px;
    padding: 0 5px;
    border-radius: 9px;
    background: color-mix(in srgb, var(--accent) 16%, transparent);
    color: var(--accent);
    font: var(--type-caption);
    font-weight: 600;
    font-variant-numeric: tabular-nums;
    line-height: 17px;
    text-align: center;
  }

  label:has(:focus-visible) {
    outline: var(--focus-ring);
  }
</style>
