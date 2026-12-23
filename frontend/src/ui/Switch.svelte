<script lang="ts">
  let {
    checked = $bindable(),
    label,
    onchange,
    disabled = false,
    id,
  }: {
    checked: boolean;
    label: string;
    disabled?: boolean;
    id?: string;
    onchange?: (checked: boolean) => void;
  } = $props();

  function toggle() {
    checked = !checked;
    onchange?.(checked);
  }
</script>

<button
  type="button"
  {id}
  role="switch"
  aria-checked={checked}
  aria-label={label}
  title={label}
  {disabled}
  onclick={toggle}
>
  <span></span>
</button>

<style>
  button {
    position: relative;
    flex: none;
    width: var(--switch-width);
    height: var(--switch-height);
    padding: 0;
    border: 0;
    border-radius: 999px;
    background: var(--fill-strong);
    box-shadow: inset 0 0 0 0.5px var(--separator);
    transition: background-color 160ms var(--ease);
  }

  button[aria-checked="true"] {
    background: var(--accent);
  }

  button:disabled {
    opacity: var(--disabled-opacity);
  }

  span {
    position: absolute;
    top: var(--switch-inset);
    left: var(--switch-inset);
    width: calc(var(--switch-height) - var(--switch-inset) - var(--switch-inset));
    height: calc(var(--switch-height) - var(--switch-inset) - var(--switch-inset));
    border-radius: 50%;
    background: var(--switch-thumb);
    box-shadow: 0 0.5px 2px rgb(0 0 0 / 0.3);
    transition: transform 260ms var(--spring);
  }

  button[aria-checked="true"] span {
    transform: translateX(calc(var(--switch-width) - var(--switch-height)));
  }
</style>
