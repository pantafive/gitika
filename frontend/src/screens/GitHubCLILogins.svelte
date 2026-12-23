<script lang="ts">
  import { onMount } from "svelte";
  import type { GitHubCLIAccount } from "../lib/api";
  import { t } from "../lib/i18n";
  import { useStore } from "../lib/store.svelte";
  import HelpPopover from "../ui/HelpPopover.svelte";

  let { onadded }: { onadded: () => void } = $props();

  const store = useStore();
  const initialsLength = 2;

  let logins: GitHubCLIAccount[] = $state([]);
  let pending = $state("");
  let error = $state("");

  onMount(() => {
    store
      .gitHubCLIAccounts()
      .then((found) => {
        logins = found;
      })
      .catch(() => {
        logins = [];
      });
  });

  function initials(login: string): string {
    const words = login.split(/[-_.]/).filter((word) => word !== "");
    const letters = words.length > 1 ? words.map((word) => word[0]).join("") : login;
    return letters.slice(0, initialsLength).toUpperCase();
  }

  function keyOf(login: GitHubCLIAccount): string {
    return `${login.host}/${login.login}`;
  }

  async function add(login: GitHubCLIAccount) {
    pending = keyOf(login);
    error = "";
    try {
      await store.addGitHubCLIAccount(login);
      store.announce(t(login.isAdded ? "cli.replaced" : "cli.added", { login: login.login }));
      onadded();
    } catch (failure) {
      error = store.explain(t("cli.title"), failure);
    }
    pending = "";
  }
</script>

{#if logins.length > 0}
  <section class="cli" aria-labelledby="cli-title">
    <div class="help-label heading">
      <h3 id="cli-title">{t("cli.title")}</h3>
      <HelpPopover title={t("common.help", { subject: t("cli.title") })}>
        <p>{t("cli.footnote")}</p>
      </HelpPopover>
    </div>
    <ul class="group">
      {#each logins as login (keyOf(login))}
        <li>
          <span class="avatar" aria-hidden="true">
            {initials(login.login)}
          </span>
          <span class="text">
            <span class="login">{login.login}</span>
            <span class="host">{login.host}</span>
          </span>
          <button type="button" class="button" disabled={pending !== ""} onclick={() => add(login)}>
            {pending === keyOf(login)
              ? t("cli.adding")
              : login.isAdded
                ? t("cli.replace")
                : t("common.add")}
          </button>
        </li>
      {/each}
    </ul>
    {#if error}
      <p class="error-text" role="alert">{error}</p>
    {/if}
  </section>
{/if}

<style>
  .cli {
    margin-bottom: 18px;
    padding-bottom: 18px;
    border-bottom: 0.5px solid var(--separator);
  }

  h3 {
    margin: 0;
    color: var(--label-secondary);
    font: var(--type-headline);
  }

  .heading {
    margin-bottom: 8px;
  }

  li {
    display: flex;
    align-items: center;
    gap: 10px;
    min-height: 52px;
    padding: 10px 12px;
  }

  .avatar {
    display: grid;
    flex: none;
    place-items: center;
    width: 32px;
    height: 32px;
    border-radius: 50%;
    background: var(--fill-strong);
    font: var(--type-caption);
    font-weight: 600;
  }

  .text {
    display: grid;
    flex: 1;
    min-width: 0;
  }

  .login {
    overflow: hidden;
    font-weight: 600;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .host {
    color: var(--label-secondary);
    font: var(--type-secondary);
  }

  .error-text {
    margin: 8px 2px 0;
    font: var(--type-secondary);
  }
</style>
