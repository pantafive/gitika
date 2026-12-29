<script lang="ts">
  import { onMount } from "svelte";
  import type { PreferencesPatch } from "../lib/api";
  import { languages, t } from "../lib/i18n";
  import { isMac } from "../lib/platform";
  import { useStore } from "../lib/store.svelte";
  import HelpPopover from "../ui/HelpPopover.svelte";
  import SwitchRow from "../ui/SwitchRow.svelte";
  import Accounts from "./Accounts.svelte";
  import AgentsSettings from "./AgentsSettings.svelte";

  let { isAddingAccount = $bindable() }: { isAddingAccount: boolean } = $props();
  const store = useStore();

  // A client installed while Gitika runs shows up without a restart or a button.
  onMount(() => void store.checkIntegrations());

  // Each language goes by its own name, which needs no catalog.
  function nameOf(language: string): string {
    return new Intl.DisplayNames([language], { type: "language" }).of(language) ?? language;
  }
  let preferences = $derived(store.state.preferences);
  let update = $derived(store.state.update);

  async function openNotificationSettings() {
    try {
      await store.openNotificationSettings();
    } catch (failure) {
      store.report(t("problems.source.settings"), failure);
    }
  }

  async function launchAtLogin(enabled: boolean) {
    try {
      await store.setLaunchAtLogin(enabled);
    } catch (failure) {
      store.report(t("problems.source.settings"), failure);
    }
  }

  async function save(patch: PreferencesPatch) {
    try {
      await store.updatePreferences(patch);
    } catch (failure) {
      store.report(t("problems.source.settings"), failure);
    }
  }
</script>

<div class="settings scroller">
  <Accounts bind:isAdding={isAddingAccount} />

  <AgentsSettings />

  <section aria-labelledby="general-heading">
    <div class="section-heading">
      <h2 id="general-heading">{t("settings.general")}</h2>
    </div>
    <ul class="group">
      <li>
        <SwitchRow
          checked={preferences.systemNotifications}
          label={t("settings.banners")}
          onchange={(systemNotifications) => save({ systemNotifications })}
        >
          {#snippet help()}
            <HelpPopover title={t("common.help", { subject: t("settings.banners") })}>
              <p>{t("settings.banners.hint")}</p>
            </HelpPopover>
          {/snippet}
        </SwitchRow>
      </li>
      {#if store.state.systemNotificationsBlocked}
        <li class="blocked">
          <span class="error-text">{t("settings.blocked")}</span>
          <button type="button" class="button" onclick={openNotificationSettings}>
            {t("settings.blocked.open")}
          </button>
        </li>
      {/if}
      {#if store.state.launchAtLogin.isSupported}
        <li>
          <SwitchRow
            checked={store.state.launchAtLogin.isEnabled}
            label={t("settings.launchAtLogin")}
            onchange={launchAtLogin}
          />
        </li>
      {/if}
      <!-- With one catalog there is nothing to pick; the choice appears with a second language. -->
      {#if languages.length > 1}
        <li>
          <label for="language">{t("settings.language")}</label>
          <select
            id="language"
            value={preferences.language ?? ""}
            onchange={(event) => save({ language: event.currentTarget.value })}
          >
            <option value="">{t("settings.language.system")}</option>
            {#each languages as language (language)}
              <option value={language}>{nameOf(language)}</option>
            {/each}
          </select>
        </li>
      {/if}
      <li>
        <span class="help-label">
          {t("settings.version")}
          <HelpPopover title={t("common.help", { subject: t("settings.version") })}>
            <p>
              {#if !store.state.installsUpdates}
                {t("settings.version.hint.manual")}
              {:else if isMac}
                {t("settings.version.hint")}
                {t("settings.version.hint.homebrew")} <code>brew upgrade --cask gitika</code>
              {:else}
                {t("settings.version.hint")}
              {/if}
            </p>
          </HelpPopover>
        </span>
        <span class="installed">
          <span class="version">{store.state.version || t("settings.version.source")}</span>
          {#if update.error}
            <span class="failed">{t("settings.version.failed")}</span>
          {/if}
          {#if update.version}
            <button
              type="button"
              class="button"
              disabled={update.isInstalling}
              onclick={() => store.installUpdate()}
            >
              {#if !store.state.installsUpdates}
                {t("settings.version.get", { version: update.version })}
              {:else if update.isInstalling}
                {t("settings.version.updating")}
              {:else if update.error}
                {t("settings.version.retry")}
              {:else}
                {t("settings.version.update", { version: update.version })}
              {/if}
            </button>
          {/if}
        </span>
      </li>
      {#if store.state.version && store.state.installsUpdates}
        <li>
          <SwitchRow
            checked={preferences.updatesAutomatically ?? false}
            label={t("settings.updatesAutomatically")}
            onchange={(updatesAutomatically) => save({ updatesAutomatically })}
          >
            {#snippet help()}
              <HelpPopover
                title={t("common.help", { subject: t("settings.updatesAutomatically") })}
              >
                <p>{t("settings.updatesAutomatically.hint")}</p>
              </HelpPopover>
            {/snippet}
          </SwitchRow>
        </li>
      {/if}
    </ul>
  </section>
</div>

<style>
  .settings {
    height: 100%;
    padding: 16px var(--gutter) var(--gutter);
  }

  .settings > :global(section + section) {
    margin-top: 24px;
  }

  li {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    min-height: var(--setting-min-height);
    padding: var(--setting-padding-block) var(--setting-padding-inline);
  }

  select {
    height: var(--control-height);
    padding: 0 6px;
    border: 0;
    border-radius: 6px;
    background: var(--control);
    box-shadow: var(--shadow);
    font: var(--type-callout);
  }

  .installed {
    display: flex;
    align-items: center;
    gap: 8px;
  }

  .version {
    color: var(--label-secondary);
    user-select: text;
  }

  .failed {
    color: var(--red);
    font: var(--type-secondary);
  }

  .error-text {
    margin: 8px 14px 0;
  }

  .blocked .error-text {
    margin: 0;
  }
</style>
