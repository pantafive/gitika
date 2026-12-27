// WebKit closes a dialog on Escape but passes the key on, and the window would hide with it. An input method that takes
// Escape to drop its composition leaves the key name and changes only the code. A held key closes one dialog and no more.
export function closeTopDialog(event: KeyboardEvent) {
  const dialog = [...document.querySelectorAll<HTMLDialogElement>("dialog[open]")].at(-1);
  if (event.keyCode === 27 && !event.defaultPrevented && (dialog || event.repeat)) {
    event.preventDefault();
    if (!event.repeat) {
      dialog?.close();
    }
  }
}
