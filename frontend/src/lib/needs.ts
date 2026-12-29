// Only type imports: tests run this file under plain Node, which cannot load the generated bindings' enums.
import type { AccountStatus, Forge, OpenThread, Subject, WorkItem, WorkReason } from "./api";

// Mirrors attention.WorkReason.IsActionable: these reasons wait on others.
const waitingReasons: ReadonlySet<string> = new Set(["assigned", "awaitingReview"]);
const pullRequest = "pull_request" as Subject;

export const isActionable = (reason: WorkReason) => !waitingReasons.has(reason);

// Mirrors attention.WorkReason.CanBeHeld: a review request, of a change or a deployment, stays with the person.
const canBeHeld = (reason: WorkReason) =>
  isActionable(reason) && reason !== "reviewRequested" && reason !== "deploymentReview";

// A CI run's number means nothing to a person, so its card is named by its workflow and branch, as the Go banner does.
export const isRun = (item: Pick<WorkItem, "subject">) => item.subject === ("ci" as Subject);

// GitLab writes merge request references as !12.
export const numberReference = (subject: Subject, number: number, forge: Forge) =>
  `${forge === ("gitlab" as Forge) && subject === pullRequest ? "!" : "#"}${number}`;

export const workReference = (item: WorkItem, forge: Forge) =>
  isRun(item)
    ? `${item.repository} · ${item.workflow ?? ""} · ${item.branch ?? ""}`
    : `${item.repository}${numberReference(item.subject, item.number, forge)}`;

// Mirrors attention.WorkItem.IsYourTurn: an actionable reason no agent holds.
export const isYourTurn = (item: WorkItem) =>
  item.reasons.some((reason) => isActionable(reason) && (!item.agent || !canBeHeld(reason)));

// Mirrors attention.WorkItem.IsWithAgent.
const isWithAgent = (item: WorkItem) =>
  Boolean(item.agent) && item.reasons.some(isActionable) && !isYourTurn(item);

// wroteLast counts the open threads of the pull request where the account wrote last.
export interface Waiting {
  item: WorkItem;
  wroteLast: number;
}

export interface Needs {
  yourTurn: WorkItem[];
  // withAgent are the cards a healthy coding agent session watches: Agents are on it.
  withAgent: WorkItem[];
  waiting: Waiting[];
}

const keyOf = (entry: { account: string; repository: string; number: number }) =>
  `${entry.account}/${entry.repository}/${entry.number}`;
const newer = (a: string, b: string) => (Date.parse(a) >= Date.parse(b) ? a : b);

// A pull request in Your turn or with an agent keeps its threads there; one waiting for review carries its threads on
// the same row.
export function needsOf(work: WorkItem[], threads: OpenThread[]): Needs {
  const yourTurn = work.filter(isYourTurn);
  const withAgent = work.filter(isWithAgent);
  const taken = new Set(
    [...yourTurn, ...withAgent]
      .filter((item) => item.subject === pullRequest)
      .map((item) => keyOf(item)),
  );
  const replied = new Map<string, Waiting>();
  for (const thread of threads) {
    const key = keyOf(thread);
    if (!thread.isLastByViewer || taken.has(key)) {
      continue;
    }
    const known = replied.get(key);
    if (known) {
      known.wroteLast++;
      known.item.updatedAt = newer(known.item.updatedAt, thread.updatedAt);
      continue;
    }
    replied.set(key, {
      item: {
        account: thread.account,
        repository: thread.repository,
        subject: pullRequest,
        number: thread.number,
        title: thread.title,
        url: thread.url,
        reasons: [],
        updatedAt: thread.updatedAt,
      },
      wroteLast: 1,
    });
  }
  const waiting: Waiting[] = work
    .filter((item) => !item.reasons.some(isActionable))
    .map((item) => {
      const threadsOf = item.subject === pullRequest ? replied.get(keyOf(item)) : undefined;
      if (threadsOf) {
        replied.delete(keyOf(item));
      }
      return threadsOf
        ? {
            item: { ...item, updatedAt: newer(item.updatedAt, threadsOf.item.updatedAt) },
            wroteLast: threadsOf.wroteLast,
          }
        : { item, wroteLast: 0 };
    });
  waiting.push(...replied.values());
  waiting.sort((a, b) => Date.parse(b.item.updatedAt) - Date.parse(a.item.updatedAt));
  return { yourTurn, withAgent, waiting };
}

// The backend reports a failure that outlasted its grace period, or a refused sign-in.
export const hasProblem = (status: AccountStatus) =>
  Boolean(status.error ?? status.workError ?? status.conversationsError);

// Mirrors AccountStatus.needsSignIn in Go: only a line the person must act on counts toward the badge.
export const needsSignIn = (status: AccountStatus) =>
  hasProblem(status) && status.needsSignIn === true;

// isUnread tells an account whose work or conversations have not been read since the app started, with no problem line
// saying so.
export const isUnread = (status: AccountStatus) =>
  !hasProblem(status) &&
  !status.isKeychainLocked &&
  (!status.workSyncedAt || (status.capabilities.hasConversations && !status.conversationsSyncedAt));

const isStale = (status: AccountStatus) => hasProblem(status) && !needsSignIn(status);

// isListUnread tells that an account that cannot refresh has not read its work since the app started. Without it, only
// notifications or conversations are missing.
export const isListUnread = (accounts: AccountStatus[]) =>
  accounts.some((status) => isStale(status) && !status.workSyncedAt);

// staleSince is the oldest last update among the accounts that cannot refresh: undefined without any, and zero or
// less when a part of one has not updated since the app started.
export function staleSince(accounts: AccountStatus[]): number | undefined {
  const updates = accounts
    .filter(isStale)
    .flatMap((status) => [
      ...(status.error ? [status.syncedAt] : []),
      ...(status.workError ? [status.workSyncedAt] : []),
      ...(status.conversationsError ? [status.conversationsSyncedAt] : []),
    ]);
  return updates.length > 0
    ? Math.min(...updates.map((at) => Date.parse(at ?? "") || 0))
    : undefined;
}
