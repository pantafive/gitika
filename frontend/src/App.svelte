<script lang="ts">
  import { RefreshCw } from "@lucide/svelte";
  import { onMount, tick, untrack } from "svelte";
  import { answerEscape } from "./lib/escape";
  import { releaseClickedFocus, rememberClickedFocus } from "./lib/focus";
  import { type Key, t } from "./lib/i18n";
  import { isMac } from "./lib/platform";
  import { recoverRowFocus } from "./lib/rows";
  import { provideStore, type Store } from "./lib/store.svelte";
  import { ago, since } from "./lib/vocabulary";
  import Events from "./screens/Events.svelte";
  import NeedsYou from "./screens/NeedsYou.svelte";
  import Problems from "./screens/Problems.svelte";
  import Rules from "./screens/Rules.svelte";
  import Settings from "./screens/Settings.svelte";
  import QuickLinks from "./ui/QuickLinks.svelte";
  import Segmented from "./ui/Segmented.svelte";

  type Screen = "work" | "events" | "rules" | "settings";

  // ⌘1 to ⌘4 follow the tabs.
  const screens: Screen[] = ["work", "events", "rules", "settings"];
  const labels: Record<Screen, Key> = {
    work: "app.tab.work",
    events: "app.tab.events",
    rules: "app.tab.rules",
    settings: "app.tab.settings",
  };

  let { store }: { store: Store } = $props();
  provideStore(untrack(() => store));

  function screenFromHash(): Screen {
    const name = location.hash.slice(1);
    return screens.find((screen) => screen === name) ?? "work";
  }

  let screen: Screen = $state(screenFromHash());
  let navigation: HTMLElement;
  let isAddingAccount = $state(false);
  let tabCounts: Partial<Record<Screen, number>> = $derived({
    work: store.state.needsYou,
  });
  let tabs = $derived(
    screens.map((value) => ({
      value,
      label: t(labels[value]),
      badge: tabCounts[value] ? String(tabCounts[value]) : undefined,
    })),
  );
  let synced = $derived(store.lastSync > 0 ? ago(store.lastSync, store.now) : "");

  onMount(() => store.start());

  $effect(() => {
    history.replaceState(null, "", `#${screen}`);
    void tick().then(() =>
      navigation
        ?.querySelector("input:checked")
        ?.parentElement?.scrollIntoView({ inline: "nearest", block: "nearest" }),
    );
  });

  function addAccount() {
    screen = "settings";
    isAddingAccount = true;
  }

  async function refresh() {
    try {
      await store.refresh();
    } catch (error) {
      store.report(t("problems.source.refresh"), error);
    }
  }

  function shortcut(event: KeyboardEvent) {
    answerEscape(event, () => void store.hide());
    recoverRowFocus(event);
    releaseClickedFocus(event);
    if (!(event.metaKey || event.ctrlKey) || event.altKey || event.shiftKey) {
      return;
    }
    const target = screens[Number(event.key) - 1];
    if (target) {
      event.preventDefault();
      screen = target;
    }
    if (event.key === "r") {
      event.preventDefault();
      void refresh();
    }
    if (event.key === "q") {
      event.preventDefault();
      void store.quit();
    }
  }
</script>

<svelte:window
  onkeydown={shortcut}
  onfocusin={rememberClickedFocus}
  onhashchange={() => (screen = screenFromHash())}
/>

<div class="window">
  <header class="toolbar">
    <nav class="tabs" bind:this={navigation} aria-label={t("app.section")}>
      <Segmented options={tabs} bind:value={screen} label={t("app.section")} />
    </nav>
    <div class="sync">
      <!-- The spinning button indicates sync activity; the age has a tooltip with the full time. -->
      <span
        class="synced"
        title={synced ? t("app.synced", { time: since(store.lastSync, store.now) }) : undefined}
      >
        {synced}
      </span>
      <Problems />
      <button
        type="button"
        class="icon-button"
        class:spinning={store.isSyncing}
        aria-label={t("app.refresh")}
        title={t("app.refresh.shortcut", { keys: isMac ? "⌘R" : "Ctrl+R" })}
        onclick={refresh}
      >
        <RefreshCw size={16} />
      </button>
      {#if store.state.accounts.length > 0}
        <QuickLinks
          accounts={store.state.accounts}
          onopen={(url) =>
            void store
              .open(url)
              .catch((error) => store.report(t("problems.source.openLink"), error))}
        />
      {/if}
    </div>
  </header>

  <main>
    {#if store.loadError && !store.isLoaded}
      <p class="load-error error-text">{t("app.loadFailed")}</p>
    {:else if screen === "work"}
      <NeedsYou onaddaccount={addAccount} />
    {:else if screen === "events"}
      <Events onaddaccount={addAccount} onreviewrules={() => (screen = "rules")} />
    {:else if screen === "rules"}
      <Rules />
    {:else}
      <Settings bind:isAddingAccount />
    {/if}
  </main>

  {#if store.notice}
    <div class="toast" role="status">
      {store.notice.message}
    </div>
  {/if}
</div>

<style>
  .window {
    position: relative;
    display: flex;
    flex-direction: column;
    height: 100%;
    background: var(--material);
  }

  .toolbar {
    display: flex;
    flex: none;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    height: 52px;
    padding: 0 calc(var(--gutter) - 6px) 0 var(--gutter);
    border-bottom: 0.5px solid var(--separator);
  }

  .sync {
    flex: none;
    display: flex;
    align-items: center;
    gap: 2px;
    min-width: 0;
  }

  .toolbar :global(fieldset.segmented label) {
    padding-inline: 4px;
  }

  .tabs {
    min-width: 0;
    overflow-x: auto;
    scrollbar-width: thin;
  }

  .synced {
    overflow: hidden;
    color: var(--label-secondary);
    font: var(--type-secondary);
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
    text-overflow: ellipsis;
  }

  /* The popover is narrower than this: the buttons keep the room. */
  @media (max-width: 520px) {
    .synced {
      display: none;
    }
  }

  .spinning :global(svg) {
    animation: spin 900ms linear infinite;
  }

  main {
    position: relative;
    flex: 1;
    min-height: 0;
  }

  .load-error {
    margin: 16px;
  }

  .toast {
    position: absolute;
    right: var(--gutter);
    bottom: var(--gutter);
    left: var(--gutter);
    padding: 10px 14px;
    border-radius: 10px;
    background: var(--surface-raised);
    box-shadow: var(--shadow-float);
    font: var(--type-callout);
    animation: rise 300ms var(--spring);
  }

  @keyframes rise {
    from {
      opacity: 0;
      transform: translateY(8px);
    }
  }

  @keyframes spin {
    to {
      transform: rotate(360deg);
    }
  }
</style>
