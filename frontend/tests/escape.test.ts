import assert from "node:assert/strict";
import { afterEach, beforeEach, test } from "node:test";
import { answerEscape } from "../src/lib/escape.ts";

let open: string[];
let isWindowHidden: boolean;

function press(
  options: {
    keyCode?: number;
    defaultPrevented?: boolean;
    repeat?: boolean;
    metaKey?: boolean;
    ctrlKey?: boolean;
    altKey?: boolean;
    inSearch?: boolean;
  } = {},
) {
  const { inSearch = false, ...rest } = options;
  const event = {
    keyCode: 27,
    repeat: false,
    defaultPrevented: false,
    preventDefault: () => (event.defaultPrevented = true),
    target: { matches: () => inSearch },
    ...rest,
  };
  answerEscape(event as unknown as KeyboardEvent, () => (isWindowHidden = true));
  return event.defaultPrevented;
}

beforeEach(() => {
  open = [];
  isWindowHidden = false;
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

test("escape closes the dialog and keeps the window", () => {
  open = ["rule editor"];
  assert.equal(press(), true);
  assert.deepEqual(open, []);
  assert.equal(isWindowHidden, false);
});

test("escape closes only the dialog on top", () => {
  open = ["rule editor", "help"];
  press();
  assert.deepEqual(open, ["rule editor"]);
});

test("escape with nothing open hides the window", () => {
  press();
  assert.equal(isWindowHidden, true);
});

test("escape in the search field is left to the browser, which clears it", () => {
  assert.equal(press({ inSearch: true }), false);
  assert.equal(isWindowHidden, false);
});

test("escape with command, control or option does not hide the window", () => {
  press({ metaKey: true });
  press({ ctrlKey: true });
  press({ altKey: true });
  assert.equal(isWindowHidden, false);
});

test("escape that a menu already answered does nothing more", () => {
  press({ defaultPrevented: true });
  assert.equal(isWindowHidden, false);
  open = ["rule editor"];
  press({ defaultPrevented: true });
  assert.deepEqual(open, ["rule editor"]);
});

test("escape that an input method took to drop its composition does nothing more", () => {
  assert.equal(press({ keyCode: 229 }), false);
  assert.equal(isWindowHidden, false);
  open = ["rule editor"];
  press({ keyCode: 229 });
  assert.deepEqual(open, ["rule editor"]);
});

test("escape works again after it hid the window, whose release never came", () => {
  press();
  isWindowHidden = false;
  press({ repeat: true });
  assert.equal(isWindowHidden, true);
  open = ["rule editor", "help"];
  press({ repeat: true });
  assert.deepEqual(open, ["rule editor"]);
  press({ repeat: true });
  assert.deepEqual(open, ["rule editor"]);
});

test("escape held on a menu after it hid the window closes only the menu", () => {
  press();
  isWindowHidden = false;
  press({ defaultPrevented: true });
  press({ repeat: true });
  assert.equal(isWindowHidden, false);
});

test("escape that is held does nothing more", () => {
  open = ["rule editor", "help"];
  press();
  assert.equal(press({ repeat: true }), true);
  assert.deepEqual(open, ["rule editor"]);
  press();
  press({ repeat: true });
  assert.equal(isWindowHidden, false);
});
