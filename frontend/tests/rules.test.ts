import assert from "node:assert/strict";
import { test } from "node:test";
import type { AgentDelivery, PeopleOutcome, Rule } from "../src/lib/api.ts";
import { describeAuthor, describeMatches, describeThen } from "../src/lib/rule-summary.ts";

const now = Date.parse("2026-03-10T12:00:00Z");
const day = 24 * 60 * 60 * 1000;

function rule(fields: Partial<Rule> = {}): Rule {
  return {
    name: "Hide nightly benchmark runs",
    enabled: true,
    when: {},
    then: { people: { outcome: "hide" as PeopleOutcome, mark_read: false } },
    ...fields,
  };
}

test("the outcome reads in plain words", () => {
  assert.equal(
    describeThen({
      people: { outcome: "hide" as PeopleOutcome, mark_read: false },
      agents: "skip" as AgentDelivery,
    }),
    "You: hidden · Agents: skip",
  );
  assert.equal(
    describeThen({ people: { outcome: "show" as PeopleOutcome, mark_read: true } }),
    "You: notify · marked read",
  );
  assert.equal(describeThen({ agents: "hidden" as AgentDelivery }), "Agents: hidden");
});

test("the author names the client and how long ago it changed the rule", () => {
  const at = (days: number) => new Date(now - days * day).toISOString();

  assert.equal(
    describeAuthor(rule({ edited_by: "codex", edited_at: at(2) }), now),
    "by Codex · 2d",
  );
  assert.equal(describeAuthor(rule({ edited_by: "you", edited_at: at(21) }), now), "by you · 3w");
  assert.equal(
    describeAuthor(rule({ edited_by: "codex", edited_at: at(40) }), now),
    "by Codex · 1mo",
  );
  assert.equal(describeAuthor(rule({ edited_by: "claude-code" }), now), "by Claude Code");
  assert.equal(
    describeAuthor(rule({ edited_by: "codex", edited_at: at(0) }), now),
    "by Codex · now",
  );
  assert.equal(describeAuthor(rule({ edited_by: "omp", edited_at: at(0) }), now), "");
  assert.equal(describeAuthor(rule(), now), "");
});

test("the match count reads off for a disabled rule", () => {
  const matches = { "Hide nightly benchmark runs": 41 };

  assert.equal(describeMatches(rule(), matches), "41 this week");
  assert.equal(describeMatches(rule({ name: "Other" }), matches), "none this week");
  assert.equal(describeMatches(rule({ enabled: false }), matches), "off");
});
