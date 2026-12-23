import assert from "node:assert/strict";
import { test } from "node:test";
import { en } from "../src/lib/locales/en.ts";

test("every error a form shows is a sentence", () => {
  for (const [key, text] of Object.entries(en)) {
    if (key.startsWith("error.")) {
      assert.match(text, /^[A-Z].*\.$/, key);
    }
  }
});
