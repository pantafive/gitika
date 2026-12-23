<script lang="ts">
  import { Bell, CircleDot, Compass, GitPullRequest, ListTodo } from "@lucide/svelte";
  import type { AccountStatus } from "../lib/api";
  import { t } from "../lib/i18n";
  import { type QuickLinkKind, quickLinks } from "../lib/links";
  import { webHome } from "../lib/vocabulary";
  import Menu, { type MenuSection } from "./Menu.svelte";

  let { accounts, onopen }: { accounts: AccountStatus[]; onopen: (url: string) => void } = $props();

  const icons: Record<QuickLinkKind, typeof Bell> = {
    pulls: GitPullRequest,
    issues: CircleDot,
    notifications: Bell,
    todos: ListTodo,
  };

  let button: HTMLButtonElement | undefined = $state();
  let isOpen = $state(false);
  let isFromKeyboard = $state(false);
  let sections: MenuSection[] = $derived(
    accounts.map(({ account, address }) => ({
      title: address,
      items: quickLinks(account.forge, webHome(account.forge, account.baseUrl), account.login).map(
        (link) => ({
          label: t(link.label),
          icon: icons[link.kind],
          onselect: () => onopen(link.url),
        }),
      ),
    })),
  );
</script>

<button
  bind:this={button}
  type="button"
  class="icon-button quick-links"
  aria-label={t("links.button")}
  title={t("links.button")}
  aria-haspopup="menu"
  aria-expanded={isOpen}
  onclick={(event) => {
    isFromKeyboard = event.detail === 0;
    isOpen = !isOpen;
  }}
>
  <Compass size={16} />
</button>
{#if isOpen && button}
  <Menu anchor={button} {sections} focusFirst={isFromKeyboard} onclose={() => (isOpen = false)} />
{/if}

<style>
  /* The needle carries the app's signature pink; the dial stays the toolbar's grey. */
  .quick-links :global(svg path) {
    fill: var(--accent);
    stroke: var(--accent);
  }
</style>
