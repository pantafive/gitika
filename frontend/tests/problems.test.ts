import assert from "node:assert/strict";
import { test } from "node:test";
import type { State } from "../src/lib/api.ts";
import {
  type Condition,
  conditionsOf,
  isAlerting,
  observe,
  type Problem,
  report,
} from "../src/lib/problems.ts";

const hour = 60 * 60 * 1000;
const codex: Condition = { key: "agent/codex", source: "Codex", detail: "duplicate key" };

test("a condition opens one entry while it lasts and resolves when it clears", () => {
  let problems = observe([], [codex], 1000);
  problems = observe(problems, [codex], 2000);
  assert.equal(problems.length, 1);
  assert.equal(problems[0].startedAt, 1000);
  assert.equal(problems[0].resolvedAt, undefined);

  problems = observe(problems, [], 3000);
  assert.equal(problems.length, 1);
  assert.equal(problems[0].resolvedAt, 3000);
});

test("a lasting condition keeps its entry and takes its latest wording", () => {
  let problems = observe([], [codex], 1000);
  problems = observe(problems, [{ ...codex, detail: "rate limited until 12:05" }], 2000);
  assert.deepEqual(
    problems.map((problem) => [problem.detail, problem.startedAt, problem.resolvedAt]),
    [["rate limited until 12:05", 1000, undefined]],
  );
});

test("resolved entries leave after a day and the list keeps at most fifty", () => {
  let problems = observe([], [codex], 0);
  problems = observe(problems, [], 1000);
  problems = observe(problems, [], 1000 + 25 * hour);
  assert.deepEqual(problems, []);

  problems = observe([], [codex], 0);
  for (let index = 1; index <= 60; index++) {
    problems = report(problems, "Save rule", `failure ${index}`, index);
  }
  assert.equal(problems.length, 50);
  assert.ok(
    problems.some((problem) => problem.key === codex.key),
    "a current problem stays",
  );
  assert.equal(problems[0].detail, "failure 60");
});

test("the bug is pink while a problem is current or arrived after the list was opened", () => {
  const past: Problem[] = report([], "Open link", "no browser", 1000);
  assert.equal(isAlerting(past, 500), true);
  assert.equal(isAlerting(past, 1500), false);
  assert.equal(isAlerting(observe(past, [codex], 2000), 3000), true);
});

test("a lasting failure to load older events names Events and the account", () => {
  const address = "github.com/jane-doe";
  const state = {
    accounts: [{ account: { id: "github" }, address, historyError: "details timed out" }],
    signIn: {},
    rulesFile: {},
    update: {},
    agents: { claudeCode: {}, codex: {} },
  } as unknown as State;

  assert.deepEqual(conditionsOf(state), [
    { key: "account/github/history", source: `Events · ${address}`, detail: "details timed out" },
  ]);
});

test("a failed update is listed with its reason", () => {
  const state = {
    accounts: [],
    signIn: {},
    rulesFile: {},
    update: { version: "1.1.0", error: "The update could not be downloaded." },
    agents: { claudeCode: {}, codex: {} },
  } as unknown as State;

  assert.deepEqual(conditionsOf(state), [
    { key: "update", source: "Update", detail: "The update could not be downloaded." },
  ]);
});
