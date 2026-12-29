// GTK sends no release of the key to a window that is hidden, so it calls the next press a held one.
let hasHiddenWindow = false;

// The page decides what Escape does, since the window cannot see what is open. An input method that takes Escape to drop
// its composition leaves the key name and changes only the code. A held key does one thing and no more.
export function answerEscape(event: KeyboardEvent, hideWindow: () => void) {
  if (event.keyCode !== 27) {
    return;
  }
  const isHeld = event.repeat && !hasHiddenWindow;
  hasHiddenWindow = false;
  if (event.defaultPrevented) {
    return;
  }
  const dialog = [...document.querySelectorAll<HTMLDialogElement>("dialog[open]")].at(-1);
  if (dialog) {
    event.preventDefault(); // The browser would close one more.
  } else if (event.metaKey || event.ctrlKey || event.altKey) {
    return;
  } else if ((event.target as Element | null)?.matches("[type=search]")) {
    return; // The browser clears the field.
  }
  if (isHeld) {
    return;
  }
  if (dialog) {
    dialog.close();
  } else {
    hasHiddenWindow = true;
    hideWindow();
  }
}
