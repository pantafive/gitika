<script lang="ts" generics="T extends string">
  let {
    options,
    selected = $bindable(),
    label,
  }: {
    options: { value: T; label: string }[];
    selected: T[];
    label: string;
  } = $props();

  function toggle(value: T) {
    selected = selected.includes(value)
      ? selected.filter((candidate) => candidate !== value)
      : [...selected, value];
  }
</script>

<fieldset class="chips" aria-label={label}>
  {#each options as option (option.value)}
    <button
      type="button"
      aria-pressed={selected.includes(option.value)}
      onclick={() => toggle(option.value)}
    >
      {option.label}
    </button>
  {/each}
</fieldset>

<style>
  .chips {
    display: flex;
    margin: 0;
    padding: 0;
    border: 0;
    flex-wrap: wrap;
    gap: 6px;
  }

  button {
    height: 26px;
    padding: 0 11px;
    border: 0;
    border-radius: 13px;
    background: var(--fill-strong);
    font: var(--type-secondary);
    transition: background-color 120ms var(--ease);
  }

  button:hover {
    background: color-mix(in srgb, var(--label) 14%, transparent);
  }

  button[aria-pressed="true"] {
    background: var(--accent-fill);
    color: var(--on-accent);
  }
</style>
