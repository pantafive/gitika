// Only type imports from api: tests run this file under plain Node, which cannot load the generated bindings' enums.
import type { State } from "./api";
import { t } from "./i18n.ts";

// A condition is a failure the backend reports right now, such as an account that cannot sync.
export interface Condition {
  // The same key across state updates means the same condition.
  key: string;
  source: string;
  detail: string;
}

// A problem is an entry of the list behind the toolbar bug: a condition while it lasts and after it cleared, or a
// failed action, which is over as soon as it happened.
export interface Problem extends Condition {
  id: number;
  startedAt: number;
  // Set when a condition cleared; a failed action is over when it happened, at startedAt.
  resolvedAt?: number;
  isAction?: boolean;
}

const keepResolved = 24 * 60 * 60 * 1000;
const capacity = 50;

// conditionsOf lists every failure the state carries; the interface shows them only as status words.
export function conditionsOf(state: State): Condition[] {
  const conditions: Condition[] = [];
  for (const status of state.accounts) {
    const events = `${t("problems.source.events")} · ${status.address}`;
    const failures = [
      ["sync", status.address, status.error],
      ["work", status.address, status.workError],
      ["conversations", status.address, status.conversationsError],
      ["history", events, status.historyError],
    ] as const;
    for (const [part, source, detail] of failures) {
      if (detail) {
        conditions.push({ key: `account/${status.account.id}/${part}`, source, detail });
      }
    }
  }
  if (state.signIn.error) {
    conditions.push({ key: "sign-in", source: t("addAccount.title"), detail: state.signIn.error });
  }
  if (state.rulesFile.error) {
    conditions.push({
      key: "rules-file",
      source: t("problems.source.rulesFile"),
      detail: `${state.rulesFile.path}: ${state.rulesFile.error}`,
    });
  }
  if (state.update.error) {
    conditions.push({
      key: "update",
      source: t("problems.source.update"),
      detail: state.update.error,
    });
  }
  const clients = [
    ["claude-code", t("agents.claude.title"), state.agents.claudeCode.error],
    ["codex", t("agents.codex.title"), state.agents.codex.error],
  ] as const;
  for (const [client, source, detail] of clients) {
    if (detail) {
      conditions.push({ key: `agent/${client}`, source, detail });
    }
  }
  return conditions;
}

// observe opens an entry for each new condition, keeps a lasting one in its entry with its latest wording, and
// resolves those that cleared.
export function observe(problems: Problem[], conditions: Condition[], now: number): Problem[] {
  const current = new Map(conditions.map((condition) => [condition.key, condition]));
  let next = problems.map((problem) => {
    if (problem.resolvedAt !== undefined) {
      return problem;
    }
    const condition = current.get(problem.key);
    if (condition === undefined) {
      return { ...problem, resolvedAt: now };
    }
    return condition.detail === problem.detail && condition.source === problem.source
      ? problem
      : { ...problem, source: condition.source, detail: condition.detail };
  });
  for (const condition of conditions) {
    const isOpen = next.some(
      (problem) => problem.key === condition.key && problem.resolvedAt === undefined,
    );
    if (!isOpen) {
      next = [{ ...condition, id: nextID(next), startedAt: now }, ...next];
    }
  }
  return prune(next, now);
}

// report adds a failed action, which has nothing to clear later.
export function report(
  problems: Problem[],
  source: string,
  detail: string,
  now: number,
): Problem[] {
  const id = nextID(problems);
  return prune(
    [
      { key: `action/${id}`, source, detail, id, startedAt: now, resolvedAt: now, isAction: true },
      ...problems,
    ],
    now,
  );
}

// isAlerting tells whether the bug is pink: a problem is current or arrived after the list was last opened.
export function isAlerting(problems: Problem[], seenAt: number): boolean {
  return problems.some((problem) => problem.resolvedAt === undefined || problem.startedAt > seenAt);
}

// copyText is what Copy puts on the clipboard for one entry or the whole list.
export function copyText(problems: Problem[]): string {
  return problems
    .map((problem) => {
      const started = new Date(problem.startedAt).toISOString();
      const resolved =
        problem.resolvedAt === undefined || problem.isAction
          ? ""
          : ` – ${new Date(problem.resolvedAt).toISOString()}`;
      return `${problem.source} (${started}${resolved})\n${problem.detail}`;
    })
    .join("\n\n");
}

function nextID(problems: Problem[]): number {
  return Math.max(0, ...problems.map((problem) => problem.id)) + 1;
}

// prune drops resolved entries older than a day, then the oldest resolved ones beyond the capacity.
function prune(problems: Problem[], now: number): Problem[] {
  const kept = problems.filter(
    (problem) => problem.resolvedAt === undefined || now - problem.resolvedAt <= keepResolved,
  );
  let excess = kept.length - capacity;
  if (excess <= 0) {
    return kept;
  }
  const dropped = new Set<number>();
  for (const problem of kept.toSorted((a, b) => a.startedAt - b.startedAt)) {
    if (excess === 0) break;
    if (problem.resolvedAt !== undefined) {
      dropped.add(problem.id);
      excess--;
    }
  }
  return kept.filter((problem) => !dropped.has(problem.id));
}
