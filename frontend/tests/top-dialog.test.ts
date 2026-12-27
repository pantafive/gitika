import assert from "node:assert/strict";
import { afterEach, beforeEach, test } from "node:test";
import { closeTopDialog } from "../src/lib/top-dialog.ts";

let open: string[];

function press(options: { keyCode?: number; defaultPrevented?: boolean; repeat?: boolean } = {}) {
  const event = {
    keyCode: 27,
    repeat: false,
    defaultPrevented: false,
    preventDefault: () => (event.defaultPrevented = true),
    ...options,
  };
  closeTopDialog(event as unknown as KeyboardEvent);
  return event.defaultPrevented;
}

beforeEach(() => {
  open = [];
  Object.assign(globalThis, {
    document: {
      querySelectorAll: () =>
        open.map((name) => ({ close: () => (open = open.filter((other) => other !== name)) })),
    },
  });
});

afterEach(() => {
  Reflect.deleteProperty(globalThis, "document");
});

test("escape closes the dialog and keeps the key from the window", () => {
  open = ["rule editor"];
  assert.equal(press(), true);
  assert.deepEqual(open, []);
});

test("escape closes only the dialog on top", () => {
  open = ["rule editor", "help"];
  press();
  assert.deepEqual(open, ["rule editor"]);
});

test("escape with nothing open is left to the window", () => {
  assert.equal(press(), false);
});

test("escape that a menu already answered closes no dialog", () => {
  open = ["rule editor"];
  press({ defaultPrevented: true });
  assert.deepEqual(open, ["rule editor"]);
});

test("escape that an input method took to drop its composition closes no dialog", () => {
  open = ["rule editor"];
  assert.equal(press({ keyCode: 229 }), false);
  assert.deepEqual(open, ["rule editor"]);
});

test("escape that is held closes nothing more and does not reach the window", () => {
  open = ["rule editor"];
  assert.equal(press({ repeat: true }), true);
  assert.deepEqual(open, ["rule editor"]);
  open = [];
  assert.equal(press({ repeat: true }), true);
});
