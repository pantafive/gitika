import assert from "node:assert/strict";
import { afterEach, beforeEach, test } from "node:test";
import { releaseClickedFocus, rememberClickedFocus } from "../src/lib/focus.ts";

class Button {
  isRinged = false;
  matches = () => this.isRinged;
  blur = () => Object.assign(document, { activeElement: null });
}

let button: Button;

function focus(options: { isRinged: boolean }) {
  button.isRinged = options.isRinged;
  Object.assign(document, { activeElement: button });
  rememberClickedFocus({ target: button } as unknown as FocusEvent);
}

// WebKit rings the focused element before the page hears the key.
function press(key: string, options: { defaultPrevented?: boolean } = {}) {
  button.isRinged = true;
  releaseClickedFocus({ key, defaultPrevented: false, ...options } as KeyboardEvent);
}

function isFocused() {
  return (document.activeElement as unknown) === button;
}

beforeEach(() => {
  Object.assign(globalThis, { HTMLElement: Button, document: { activeElement: null } });
  button = new Button();
});

afterEach(() => {
  Reflect.deleteProperty(globalThis, "HTMLElement");
  Reflect.deleteProperty(globalThis, "document");
});

test("escape after a click releases the focus", () => {
  focus({ isRinged: false });
  press("Escape");
  assert.equal(isFocused(), false);
});

test("escape keeps a focus set from the keyboard", () => {
  focus({ isRinged: true });
  press("Escape");
  assert.equal(isFocused(), true);
});

test("escape keeps a clicked focus once another key was used on it", () => {
  focus({ isRinged: false });
  press("Enter");
  press("Escape");
  assert.equal(isFocused(), true);
});

test("escape that a menu already answered leaves the focus alone", () => {
  focus({ isRinged: false });
  press("Escape", { defaultPrevented: true });
  assert.equal(isFocused(), true);
});
