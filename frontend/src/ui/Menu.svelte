<script lang="ts" module>
  import type { Component } from "svelte";

  export interface MenuItem {
    label: string;
    icon: Component<{ size?: number }>;
    // event.detail is 0 for a choice made with the keyboard.
    onselect: (event: MouseEvent) => void;
  }

  export interface MenuSection {
    title: string;
    items: MenuItem[];
  }
</script>

<script lang="ts">
  import { onMount } from "svelte";
  import { menuTarget } from "../lib/menu";

  const gap = 4;
  const margin = 8;

  let {
    anchor,
    sections,
    focusFirst,
    onclose,
  }: {
    anchor: HTMLElement;
    focusFirst: boolean;
    sections: MenuSection[];
    onclose: () => void;
  } = $props();

  let menu: HTMLDivElement;
  let top = $state(0);
  let right = $state(0);

  function entries(): HTMLElement[] {
    return [...menu.querySelectorAll<HTMLElement>("[role='menuitem']")];
  }

  onMount(() => {
    const box = anchor.getBoundingClientRect();
    const height = menu.offsetHeight;
    const below = box.bottom + gap;
    top =
      below + height + margin <= window.innerHeight
        ? below
        : Math.max(margin, box.top - gap - height);
    right = window.innerWidth - box.right;
    (focusFirst ? entries()[0] : menu)?.focus();
  });

  function close() {
    onclose();
    anchor.focus({ focusVisible: focusFirst });
  }

  function select(item: MenuItem, event: MouseEvent) {
    onclose();
    // A keyboard choice leaves focus where the menu opened, not on the page.
    if (event.detail === 0) {
      anchor.focus();
    }
    item.onselect(event);
  }

  function keydown(event: KeyboardEvent) {
    const items = entries();
    const target = menuTarget(
      event.key,
      items.indexOf(document.activeElement as HTMLElement),
      items.length,
    );
    if (target !== undefined) {
      event.preventDefault();
      items[target]?.focus();
    }
    if (event.key === "Escape" || event.key === "Tab") {
      event.preventDefault();
      close();
    }
  }

  function outside(event: PointerEvent) {
    const target = event.target as Node;
    if (!menu.contains(target) && !anchor.contains(target)) {
      onclose();
    }
  }
</script>

<svelte:window onpointerdown={outside} onblur={onclose} />

<div
  bind:this={menu}
  class="menu"
  role="menu"
  tabindex="-1"
  style:top="{top}px"
  style:right="{right}px"
  onkeydown={keydown}
>
  {#each sections as section, index (section.title)}
    {#if index > 0}
      <hr>
    {/if}
    <div class="section-label" aria-hidden="true">{section.title}</div>
    {#each section.items as item (item.label)}
      <button type="button" role="menuitem" tabindex="-1" onclick={(event) => select(item, event)}>
        <item.icon size={16} />
        <span>{item.label}</span>
      </button>
    {/each}
  {/each}
</div>

<style>
  .menu {
    position: fixed;
    z-index: 10;
    min-width: 200px;
    max-width: calc(100vw - 16px);
    padding: 5px;
    border-radius: 10px;
    background: var(--surface-raised);
    box-shadow: var(--shadow-float);
    -webkit-backdrop-filter: blur(30px);
    backdrop-filter: blur(30px);
    animation: appear 180ms var(--spring);
  }

  .menu:focus {
    outline: 0;
  }

  .section-label {
    padding: 4px 10px 3px;
    color: var(--label-secondary);
    font: var(--type-caption);
    font-weight: 600;
  }

  button {
    display: flex;
    align-items: center;
    gap: 8px;
    width: 100%;
    height: var(--control-height);
    padding: 0 10px;
    font: var(--type-callout);
    border: 0;
    border-radius: 5px;
    background: transparent;
    text-align: left;
  }

  button span {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  button:hover,
  button:focus {
    outline: 0;
    background: var(--accent-fill);
    color: var(--on-accent);
  }

  hr {
    height: 0.5px;
    margin: 5px 9px;
    border: 0;
    background: var(--separator);
  }

  @keyframes appear {
    from {
      opacity: 0;
      transform: scale(0.97);
    }
  }
</style>
