<script lang="ts">
  import { Plus, Trash2 } from "@lucide/svelte";
  import { type Account, Forge } from "../lib/api";
  import { t } from "../lib/i18n";
  import { useStore } from "../lib/store.svelte";
  import { host, since } from "../lib/vocabulary";
  import ForgeBadge from "../ui/ForgeBadge.svelte";
  import HelpPopover from "../ui/HelpPopover.svelte";
  import AddAccount from "./AddAccount.svelte";

  let { isAdding = $bindable() }: { isAdding: boolean } = $props();

  const store = useStore();

  let confirming = $state("");

  let restrictsOrganizations = $derived(
    store.state.accounts.some((status) => status.organizationAccessURL),
  );

  async function openOrganizationAccess(url: string) {
    try {
      await store.open(url);
    } catch (failure) {
      store.report(t("problems.source.openLink"), failure);
    }
  }

  async function remove(account: Account) {
    try {
      await store.removeAccount(account);
    } catch (failure) {
      store.report(t("problems.source.accounts"), failure);
    }
    confirming = "";
  }
</script>

<section aria-labelledby="accounts-heading">
  <div class="section-heading">
    <h2 id="accounts-heading">{t("settings.accounts")}</h2>
    <HelpPopover title={t("common.help", { subject: t("settings.accounts") })}>
      <p>{t("accounts.keychain")}</p>
      {#if restrictsOrganizations}
        <p>{t("accounts.organizationFootnote")}</p>
      {/if}
    </HelpPopover>
    <button type="button" class="button end" onclick={() => (isAdding = true)}>
      <Plus size={16} />
      {t("accounts.add")}
    </button>
  </div>

  {#if store.state.accounts.length === 0}
    <div class="empty">
      <p class="headline">{t("accounts.empty.headline")}</p>
      <p>{t("accounts.empty.body")}</p>
    </div>
  {:else}
    <ul class="group">
      {#each store.state.accounts as status (status.account.id)}
        {@const account = status.account}
        <li class="account">
          <ForgeBadge forge={account.forge} size={32} photo={status.photo ?? ""} />
          <div class="text">
            <span class="login">{account.login}</span>
            <span class="host">{host(account)}</span>
            {#if account.forge === Forge.GitLab}
              <span class="status">{t("accounts.experimental")}</span>
            {/if}
            {#if status.error}
              <span class="error-text status">{t("accounts.syncFailed")}</span>
            {:else if Date.parse(status.syncedAt) > 0}
              <span class="status"
                >{t("accounts.synced", {
                  time: since(Date.parse(status.syncedAt), store.now),
                })}</span
              >
            {:else}
              <span class="status">{t("accounts.notSynced")}</span>
            {/if}
            {#if status.organizationAccessURL}
              <button
                type="button"
                class="organization-access"
                onclick={() => openOrganizationAccess(status.organizationAccessURL ?? "")}
              >
                {t("accounts.organizationAccess")}
              </button>
            {/if}
          </div>
          {#if confirming === account.id}
            <button
              type="button"
              class="button primary remove"
              onclick={() => remove(account)}
              onblur={() => (confirming = "")}
            >
              {t("accounts.remove")}
            </button>
          {:else}
            <button
              type="button"
              class="icon-button"
              aria-label={t("accounts.remove.label", {
                login: account.login,
                host: host(account),
              })}
              title={t("accounts.remove")}
              onclick={() => (confirming = account.id)}
            >
              <Trash2 size={16} />
            </button>
          {/if}
        </li>
      {/each}
    </ul>
  {/if}
</section>

{#if isAdding}
  <AddAccount onclose={() => (isAdding = false)} />
{/if}

<style>
  .account {
    display: flex;
    align-items: center;
    gap: 12px;
    min-height: 60px;
    padding: 12px 10px 12px 14px;
  }

  .text {
    display: grid;
    flex: 1;
    min-width: 0;
    grid-template-columns: auto 1fr;
    column-gap: 6px;
    align-items: baseline;
  }

  .login {
    font-weight: 600;
  }

  .host {
    overflow: hidden;
    color: var(--label-secondary);
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .status {
    grid-column: 1 / -1;
    color: var(--label-secondary);
    font: var(--type-secondary);
  }

  .organization-access {
    grid-column: 1 / -1;
    justify-self: start;
    margin-top: 4px;
    padding: 0;
    border: 0;
    background: none;
    color: var(--accent-text);
    font: var(--type-secondary);
  }

  .organization-access:hover {
    text-decoration: underline;
  }

  .error-text.status {
    color: var(--red);
  }

  .remove {
    background: var(--red);
  }

  .empty {
    padding: 24px 32px;
    color: var(--label-secondary);
    text-align: center;
  }

  .empty p {
    margin: 0;
  }

  .empty .headline {
    margin-bottom: 6px;
    color: var(--label);
    font: var(--type-title);
  }
</style>
