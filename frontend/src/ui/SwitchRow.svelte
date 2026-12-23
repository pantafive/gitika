<script lang="ts">
  import type { Snippet } from "svelte";
  import Switch from "./Switch.svelte";

  let {
    label,
    checked = $bindable(),
    description = "",
    disabled = false,
    onchange,
    help,
  }: {
    label: string;
    checked: boolean;
    description?: string;
    disabled?: boolean;
    onchange?: (checked: boolean) => void;
    help?: Snippet;
  } = $props();
  const id = $props.id();
</script>

<div class="switch-row">
  <div class="text">
    <div class="heading">
      <label for={id}>{label}</label>
      {#if help}
        {@render help()}
      {/if}
    </div>
    {#if description}
      <span class="description">{description}</span>
    {/if}
  </div>
  <Switch {id} bind:checked {label} {disabled} {onchange} />
</div>

<style>
  .switch-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    width: 100%;
    min-height: var(--option-min-height);
    font: var(--type-body);
  }
  .text {
    display: grid;
    min-width: 0;
    gap: 4px;
  }
  .heading {
    display: flex;
    align-items: center;
    gap: 6px;
  }
  label {
    min-width: 0;
    overflow-wrap: anywhere;
  }
  .description {
    color: var(--label-secondary);
    font: var(--type-secondary);
  }
</style>
