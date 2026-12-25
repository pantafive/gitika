import assert from "node:assert/strict";
import { test } from "node:test";
import type {
  AccountStatus,
  Forge,
  OpenThread,
  Subject,
  WorkItem,
  WorkReason,
} from "../src/lib/api.ts";
import {
  hasProblem,
  isListUnread,
  isUnread,
  needsOf,
  needsSignIn,
  numberReference,
  staleSince,
  workReference,
} from "../src/lib/needs.ts";

const account = "github:api.github.com:jane-doe";
const [github, gitlab] = ["github", "gitlab"] as Forge[];

function work(number: number, reasons: string[], subject = "pull_request"): WorkItem {
  return {
    account,
    repository: "octo-org/rocket",
    subject: subject as Subject,
    number,
    title: `Change ${number}`,
    url: `https://github.com/octo-org/rocket/pull/${number}`,
    reasons: reasons as WorkReason[],
    updatedAt: new Date(Date.UTC(2026, 2, 1, 12, number)).toISOString(),
  };
}

function thread(number: number, isLastByViewer: boolean, minute = number): OpenThread {
  return {
    account,
    repository: "octo-org/rocket",
    number,
    title: `Change ${number}`,
    url: `https://github.com/octo-org/rocket/pull/${number}`,
    isLastByViewer,
    updatedAt: new Date(Date.UTC(2026, 2, 1, 12, minute)).toISOString(),
  } as OpenThread;
}

const summary = (needs: ReturnType<typeof needsOf>) => ({
  yourTurn: needs.yourTurn.map((item) => item.number),
  waiting: needs.waiting.map((entry) => [entry.item.number, entry.item.reasons, entry.wroteLast]),
});

test("actionable reasons make it your turn and the rest waits on others", () => {
  const needs = needsOf(
    [
      work(1, ["ciFailed", "awaitingReview"]),
      work(2, ["awaitingReview"]),
      work(3, ["assigned"], "issue"),
    ],
    [],
  );

  assert.deepEqual(summary(needs), {
    yourTurn: [1],
    waiting: [
      [3, ["assigned"], 0],
      [2, ["awaitingReview"], 0],
    ],
  });
});

test("threads where the account wrote last wait on others, one row per pull request", () => {
  const needs = needsOf([], [thread(4, true), thread(4, true, 9), thread(5, false)]);

  assert.deepEqual(summary(needs), { yourTurn: [], waiting: [[4, [], 2]] });
  assert.equal(
    needs.waiting[0]?.item.updatedAt,
    new Date(Date.UTC(2026, 2, 1, 12, 9)).toISOString(),
  );
});

test("a pull request awaiting review carries its threads on the same row", () => {
  const needs = needsOf([work(2, ["awaitingReview"])], [thread(2, true)]);

  assert.deepEqual(summary(needs), { yourTurn: [], waiting: [[2, ["awaitingReview"], 1]] });
});

test("a pull request in your turn keeps its threads out of waiting", () => {
  const needs = needsOf([work(1, ["replyNeeded"])], [thread(1, true)]);

  assert.deepEqual(summary(needs), { yourTurn: [1], waiting: [] });
});

test("an issue does not take the threads of a pull request with its number", () => {
  const needs = needsOf([work(6, ["assigned"], "issue")], [thread(6, true)]);

  assert.deepEqual(summary(needs).waiting, [
    [6, ["assigned"], 0],
    [6, [], 1],
  ]);
});

test("any sync, work or conversation failure is a problem", () => {
  const status = { account: { id: account } } as AccountStatus;

  assert.equal(hasProblem(status), false);
  assert.equal(hasProblem({ ...status, error: "offline" }), true);
  assert.equal(hasProblem({ ...status, workError: "offline" }), true);
  assert.equal(hasProblem({ ...status, conversationsError: "offline" }), true);
});

test("only a rejected or expired sign-in counts toward the badge", () => {
  const status = { account: { id: account } } as AccountStatus;

  assert.equal(needsSignIn({ ...status, error: "request timed out" }), false);
  assert.equal(needsSignIn({ ...status, error: "sign-in expired", needsSignIn: true }), true);
  assert.equal(needsSignIn({ ...status, workError: "token rejected", needsSignIn: true }), true);
  assert.equal(needsSignIn({ ...status, needsSignIn: true }), false);
});

test("an account stays unread until its work and its conversations have been read", () => {
  const read = {
    capabilities: { hasConversations: true },
    workSyncedAt: "2026-03-01T12:00:00Z",
    conversationsSyncedAt: "2026-03-01T12:00:00Z",
  } as AccountStatus;
  const unreachable = { capabilities: { hasConversations: false } } as AccountStatus;
  const workOnly = { ...read, conversationsSyncedAt: undefined };

  assert.equal(isUnread(read), false);
  assert.equal(isUnread(unreachable), true);
  assert.equal(isUnread(workOnly), true);
  assert.equal(isUnread({ ...workOnly, capabilities: { hasConversations: false } }), false);
  assert.equal(isUnread({ ...workOnly, conversationsError: "request timed out" }), false);
  assert.equal(isUnread({ ...unreachable, isKeychainLocked: true }), false);
});

test("one line tells the oldest last update of the accounts that cannot refresh", () => {
  const at = (minute: number) => new Date(Date.UTC(2026, 2, 1, 12, minute)).toISOString();
  const healthy = { syncedAt: at(1), workSyncedAt: at(1) } as AccountStatus;
  const offline = { ...healthy, syncedAt: at(20), error: "request timed out" };
  const partly = { ...healthy, syncedAt: at(40), workSyncedAt: at(9), workError: "server error" };
  const refused = { ...healthy, error: "token rejected", needsSignIn: true };
  const never = { ...offline, syncedAt: "0001-01-01T00:00:00Z" };

  assert.equal(staleSince([healthy, refused]), undefined);
  assert.equal(staleSince([healthy, refused, offline, partly]), Date.parse(at(9)));
  assert.ok((staleSince([offline, never]) ?? 1) <= 0);
  assert.equal(
    staleSince([{ account: { id: account }, workError: "offline" } as AccountStatus]),
    0,
  );
});

test("the list counts as unread only when an account that cannot refresh has not read its work", () => {
  const readAt = "2026-03-01T12:00:00Z";
  const repliesOnly = { workSyncedAt: readAt, conversationsError: "server error" } as AccountStatus;
  const offline = { error: "request timed out" } as AccountStatus;

  assert.equal(staleSince([repliesOnly]), 0);
  assert.equal(isListUnread([repliesOnly]), false);
  assert.equal(isListUnread([repliesOnly, offline]), true);
  assert.equal(isListUnread([{ ...offline, needsSignIn: true }]), false);
});

test("an agent holds a card whose actionable reasons it can take on", () => {
  const held = (number: number, reasons: string[]) => ({
    ...work(number, reasons),
    agent: "codex",
  });
  const needs = needsOf(
    [
      held(1, ["ciFailed", "awaitingReview"]),
      held(2, ["reviewRequested"]),
      held(3, ["awaitingReview"]),
      work(4, ["conflict"]),
    ],
    [thread(1, true)],
  );

  assert.deepEqual(
    { ...summary(needs), withAgent: needs.withAgent.map((item) => item.number) },
    { yourTurn: [2, 4], withAgent: [1], waiting: [[3, ["awaitingReview"], 0]] },
  );
});

test("a deployment review stays in your turn while an agent watches and is named by its workflow and branch", () => {
  const run = {
    ...work(8012, ["deploymentReview"], "ci"),
    workflow: "Deploy",
    branch: "main",
    agent: "claude-code",
  };

  const needs = needsOf([run], []);

  assert.deepEqual(summary(needs), { yourTurn: [8012], waiting: [] });
  assert.deepEqual(needs.withAgent, []);
  assert.equal(workReference(run, github), "octo-org/rocket · Deploy · main");
  assert.equal(workReference(work(7, ["ciFailed"]), github), "octo-org/rocket#7");
});

test("only a merge request of gitlab is written with an exclamation mark", () => {
  const [change, issue] = [work(88, []), work(88, [], "issue")];

  assert.deepEqual(
    [change, issue].map(({ subject, number }) => [
      numberReference(subject, number, github),
      numberReference(subject, number, gitlab),
    ]),
    [
      ["#88", "!88"],
      ["#88", "#88"],
    ],
  );
  assert.equal(workReference(change, gitlab), "octo-org/rocket!88");
});
