// Arrows move between rows of every section; a command that takes its row away hands focus to the next one first.
// A held key only keeps moving: a repeated command would act on every row it lands on.
// Rows and every button on them carry an explicit tabindex, without which WebKit on macOS focuses a button neither by
// click nor by Tab, so a row's actions and its menu would have no keyboard path.
export function rowKeydown(
  event: KeyboardEvent,
  commands: Record<string, () => void>,
  removals: Record<string, () => void> = {},
) {
  const row = event.currentTarget as HTMLElement;
  const moves: Record<string, () => void> = {
    ArrowDown: () => moveFocus(row, 1),
    ArrowUp: () => moveFocus(row, -1),
  };
  const all: Record<string, () => void> = { ...moves, ...commands };
  for (const [key, remove] of Object.entries(removals)) {
    all[key] = () => {
      handOff(row);
      remove();
    };
  }
  const command = all[event.key];
  if (command && !event.metaKey && !event.ctrlKey) {
    event.preventDefault();
    if (!event.repeat || event.key in moves) {
      command();
    }
  }
}

// A button that takes its row away, pressed from the keyboard, which counts no clicks, hands focus to the next row
// first, as the row's own removal keys do; a click leaves focus alone.
export function removeRow(event: MouseEvent, row: HTMLElement | undefined, remove: () => void) {
  if (event.detail === 0 && row) {
    handOff(row);
  }
  remove();
}

// An action that took the focused element away leaves focus on the page, where no row hears its keys; an arrow
// there brings focus back to the first or the last row.
export function recoverRowFocus(event: KeyboardEvent) {
  const active = document.activeElement;
  if ((active !== null && active !== document.body) || event.metaKey || event.ctrlKey) {
    return;
  }
  const rows = [...document.querySelectorAll<HTMLElement>("[data-row]")];
  const target =
    event.key === "ArrowDown" ? rows[0] : event.key === "ArrowUp" ? rows.at(-1) : undefined;
  if (target) {
    event.preventDefault();
    target.focus();
  }
}

function moveFocus(row: HTMLElement, delta: number) {
  const rows = [...document.querySelectorAll<HTMLElement>("[data-row]")];
  rows[rows.indexOf(row) + delta]?.focus();
}

// The last row hands focus back to the one before it.
function handOff(row: HTMLElement) {
  const rows = [...document.querySelectorAll<HTMLElement>("[data-row]")];
  const index = rows.indexOf(row);
  (rows[index + 1] ?? rows[index - 1])?.focus();
}
