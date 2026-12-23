import assert from "node:assert/strict";
import { test } from "node:test";
import { menuTarget } from "../src/lib/menu.ts";

test("arrows wrap around the items", () => {
  assert.equal(menuTarget("ArrowDown", 2, 3), 0);
  assert.equal(menuTarget("ArrowUp", 0, 3), 2);
});

test("from a menu opened by click, Down starts at the first item and Up at the last", () => {
  assert.equal(menuTarget("ArrowDown", -1, 3), 0);
  assert.equal(menuTarget("ArrowUp", -1, 3), 2);
});

test("Home and End go to either end", () => {
  assert.equal(menuTarget("Home", 1, 3), 0);
  assert.equal(menuTarget("End", 1, 3), 2);
});

test("other keys move nothing", () => {
  assert.equal(menuTarget("Enter", 1, 3), undefined);
});
