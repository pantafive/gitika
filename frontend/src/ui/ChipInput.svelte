<script lang="ts">
  import { X } from "@lucide/svelte";
  import { t } from "../lib/i18n";

  let {
    values = $bindable(),
    id,
    placeholder,
  }: {
    values: string[];
    id: string;
    placeholder: string;
  } = $props();

  let draft = $state("");

  function commit() {
    const value = draft.trim();
    draft = "";
    if (value !== "" && !values.includes(value)) {
      values = [...values, value];
    }
  }

  function remove(value: string) {
    values = values.filter((candidate) => candidate !== value);
  }

  function keydown(event: KeyboardEvent) {
    if (event.key === "Enter" || event.key === ",") {
      event.preventDefault();
      commit();
    }
    if (event.key === "Backspace" && draft === "" && values.length > 0) {
      values = values.slice(0, -1);
    }
  }
</script>

<div class="field">
  {#each values as value (value)}
    <span class="chip">
      {value}
      <button type="button" aria-label={t("chips.remove", { value })} onclick={() => remove(value)}>
        <X size={12} strokeWidth={2.5} />
      </button>
    </span>
  {/each}
  <input
    {id}
    bind:value={draft}
    placeholder={values.length === 0 ? placeholder : ""}
    autocomplete="off"
    autocapitalize="off"
    spellcheck="false"
    onkeydown={keydown}
    onblur={commit}
  >
</div>

<style>
  .field {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 4px;
    min-height: var(--control-height);
    padding: 3px 4px;
    border-radius: 5px;
    background: var(--control);
    box-shadow: var(--shadow);
  }

  .field:focus-within {
    outline: var(--focus-ring);
  }

  .chip {
    display: inline-flex;
    align-items: center;
    gap: 2px;
    height: 22px;
    padding: 0 3px 0 8px;
    border-radius: 9px;
    background: color-mix(in srgb, var(--accent) 16%, transparent);
    font: var(--type-secondary);
    font-family: var(--mono);
  }

  .chip button {
    display: grid;
    place-items: center;
    width: 16px;
    height: 16px;
    padding: 0;
    border: 0;
    border-radius: 50%;
    background: transparent;
    color: var(--label-secondary);
  }

  .chip button:hover {
    background: var(--fill-strong);
  }

  input {
    flex: 1;
    min-width: 80px;
    height: 22px;
    padding: 0 5px;
    font: var(--type-callout);
    border: 0;
    outline: 0;
    background: transparent;
    user-select: text;
    -webkit-user-select: text;
  }

  input::placeholder {
    color: var(--label-tertiary);
  }
</style>
