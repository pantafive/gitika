import assert from "node:assert/strict";
import { afterEach, beforeEach, test } from "node:test";
import { recoverRowFocus, removeRow, rowKeydown } from "../src/lib/rows.ts";

type Row = { focused: boolean; focus: () => void };

let rows: Row[];

function row(): Row {
  const created = { focused: false, focus: () => (created.focused = true) };
  return created;
}

function press(key: string, options: { repeat?: boolean; metaKey?: boolean } = {}) {
  const event = {
    key,
    repeat: false,
    metaKey: false,
    ctrlKey: false,
    currentTarget: rows[0],
    defaultPrevented: false,
    preventDefault: () => (event.defaultPrevented = true),
    ...options,
  };
  const done: string[] = [];
  rowKeydown(
    event as unknown as KeyboardEvent,
    { ArrowRight: () => done.push("expand") },
    { d: () => done.push("done") },
  );
  return { done, prevented: event.defaultPrevented };
}

beforeEach(() => {
  rows = [row(), row()];
  Object.assign(globalThis, {
    document: { querySelectorAll: () => rows, activeElement: null, body: {} },
  });
});

afterEach(() => {
  Reflect.deleteProperty(globalThis, "document");
});

test("a removal hands focus to the next row and runs", () => {
  assert.deepEqual(press("d").done, ["done"]);
  assert.equal(rows[1].focused, true);
});

test("a held removal key acts once, not on every row it would land on", () => {
  const { done, prevented } = press("d", { repeat: true });
  assert.deepEqual(done, []);
  assert.equal(prevented, true);
  assert.equal(rows[1].focused, false);
});

test("a held command key does not repeat the command", () => {
  assert.deepEqual(press("ArrowRight", { repeat: true }).done, []);
});

test("a held arrow keeps moving between rows", () => {
  press("ArrowDown", { repeat: true });
  assert.equal(rows[1].focused, true);
});

test("a shortcut with the command key is left to the system", () => {
  const { done, prevented } = press("d", { metaKey: true });
  assert.deepEqual(done, []);
  assert.equal(prevented, false);
});

function removeWith(detail: number) {
  const done: string[] = [];
  removeRow({ detail } as MouseEvent, rows[0] as unknown as HTMLElement, () => done.push("done"));
  return done;
}

test("a row button pressed from the keyboard hands focus to the next row and removes", () => {
  assert.deepEqual(removeWith(0), ["done"]);
  assert.equal(rows[1].focused, true);
});

test("a row button clicked removes and leaves focus alone", () => {
  assert.deepEqual(removeWith(1), ["done"]);
  assert.equal(rows[1].focused, false);
});

test("the last row's removal hands focus to the row before it", () => {
  const done: string[] = [];
  rowKeydown(
    {
      key: "d",
      repeat: false,
      currentTarget: rows[1],
      preventDefault: () => {},
    } as unknown as KeyboardEvent,
    {},
    {
      d: () => done.push("done"),
    },
  );
  assert.deepEqual(done, ["done"]);
  assert.equal(rows[0].focused, true);
});

test("an arrow with focus lost on the page brings it back to the rows", () => {
  recoverRowFocus({ key: "ArrowUp", preventDefault: () => {} } as unknown as KeyboardEvent);
  assert.equal(rows[1].focused, true);
});
