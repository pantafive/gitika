import assert from "node:assert/strict";
import { test } from "node:test";
import { armingMilliseconds, confirms } from "../src/lib/confirm.ts";

test("a separate click after the question confirms", () => {
  assert.equal(confirms(1000, 1000 + armingMilliseconds, 1), true);
});

test("a click before the question could be read does not confirm", () => {
  assert.equal(confirms(1000, 1000 + armingMilliseconds - 1, 1), false);
});

test("the second click of a double-click does not confirm, however slow", () => {
  assert.equal(confirms(1000, 1000 + armingMilliseconds * 2, 2), false);
});

test("a keyboard activation, which counts no clicks, confirms", () => {
  assert.equal(confirms(1000, 1000 + armingMilliseconds, 0), true);
});
