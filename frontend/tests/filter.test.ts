import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import type { Notification, Rule, Verdict } from "../src/lib/api.ts";
import { decide, patternError } from "../src/lib/filter.ts";
import { goRules } from "../src/lib/go-rules.ts";

interface Fixture {
  accounts: { id: string; address: string }[];
  notification: Notification;
  cases: {
    name: string;
    rules: Rule[];
    notification: Partial<Notification>;
    want: Verdict;
  }[];
}

const fixture: Fixture = JSON.parse(
  readFileSync(new URL("../../rules/testdata/filter_cases.json", import.meta.url), "utf8"),
);
const addresses = new Map(fixture.accounts.map((account) => [account.id, account.address]));

for (const { name, rules, notification, want } of fixture.cases) {
  test(name, () => {
    const n = { ...fixture.notification, ...notification };

    const got = decide(rules, n, addresses.get(n.account) ?? "");

    assert.deepEqual(got, want);
  });
}

for (const pattern of ["(", "fix(?=!)", "(fix)\\1"]) {
  test(`Go rejects unsupported or malformed search syntax: ${pattern}`, () => {
    const rule: Rule = {
      name: "Previews",
      enabled: true,
      when: { comment: pattern },
      then: { people: { outcome: "show_quietly", mark_read: false } },
    };

    assert.notEqual(patternError(rule), "");
    assert.equal(
      decide([rule], { ...fixture.notification, body: "fix! fixfix" }, "").rule,
      undefined,
    );
  });
}

for (const [pattern, repository] of [
  ["?", "🚀"],
  ["k", "K"],
] as const) {
  test(`repository glob ${pattern} uses Go Unicode semantics`, () => {
    const rule: Rule = {
      name: "Unicode repository",
      enabled: true,
      when: { repository: [pattern] },
      then: { people: { outcome: "hide", mark_read: false } },
    };

    assert.equal(decide([rule], { ...fixture.notification, repository }, "").rule, rule.name);
  });
}

test("a search and literal glob with the same source retain distinct meanings", () => {
  const rule: Rule = {
    name: "Anchored",
    enabled: true,
    when: { title: "^fix$" },
    then: { people: { outcome: "hide", mark_read: false } },
  };
  assert.equal(decide([rule], { ...fixture.notification, title: "fix" }, "").rule, rule.name);
  const globRule = { ...rule, when: { repository: ["^fix$"] } };
  assert.equal(
    decide([globRule], { ...fixture.notification, repository: "fix" }, "").rule,
    undefined,
  );
  assert.equal(
    decide([globRule], { ...fixture.notification, repository: "^fix$" }, "").rule,
    rule.name,
  );
});

test("disabled semantic drafts are valid, but enabling them or invalidating their shape is not", () => {
  for (const when of [{ title: "fix(?=!)" }, { account: ["not-an-account"] }]) {
    const draft: Rule = {
      name: "Draft",
      enabled: false,
      when,
      then: { people: { outcome: "hide", mark_read: false } },
    };
    assert.equal(goRules.validateRules(JSON.stringify([draft])), "");
    assert.notEqual(goRules.validateRules(JSON.stringify([{ ...draft, enabled: true }])), "");
    assert.notEqual(goRules.validateRules(JSON.stringify([{ ...draft, name: "" }])), "");
  }
});

test("rule names remain unique under Go case folding, including disabled rules", () => {
  const rule: Rule = {
    name: "Keep",
    enabled: true,
    when: {},
    then: { people: { outcome: "show", mark_read: false } },
  };
  for (const name of ["Keep", "keep", "Keep", " Keep "]) {
    const duplicate = { ...rule, name, enabled: false };
    assert.notEqual(goRules.validateRules(JSON.stringify([rule, duplicate])), "");
  }
});
