import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import type { Notification, Rule } from "../src/lib/api.ts";
import { decide } from "../src/lib/filter.ts";

const fixture: { notification: Notification } = JSON.parse(
  readFileSync(new URL("../../rules/testdata/filter_cases.json", import.meta.url), "utf8"),
);
const rule: Rule = {
  name: "Source policy",
  enabled: true,
  when: { comment: "DO-NOT-NOTIFY" },
  then: { people: { outcome: "hide", mark_read: false } },
};

for (const body of ["Status update\n\nDO-NOT-NOTIFY", `${"ж".repeat(350)} DO-NOT-NOTIFY`]) {
  test(`browser rules match source beyond the rendering summary (${body.length} characters)`, () => {
    const notification = { ...fixture.notification, excerpt: "Status update", body };

    assert.equal(decide([rule], notification, "").rule, "Source policy");
  });
}

test("browser rules do not treat a rendering summary as source text", () => {
  const notification = { ...fixture.notification, excerpt: "DO-NOT-NOTIFY", body: "Status update" };

  assert.equal(decide([rule], notification, "").rule, undefined);
});

test("browser rules leave unavailable source unknown", () => {
  const notification = { ...fixture.notification, excerpt: "DO-NOT-NOTIFY" };

  assert.equal(decide([rule], notification, "").rule, undefined);
});
