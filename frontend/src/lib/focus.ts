let clicked: HTMLElement | null = null;

export function rememberClickedFocus(event: FocusEvent) {
  const target = event.target;
  clicked = target instanceof HTMLElement && !target.matches(":focus-visible") ? target : null;
}

// WebKit gives an element focused by a click the keyboard ring on the next key, so the Escape that hides the window
// would leave the ring there for the next opening.
export function releaseClickedFocus(event: KeyboardEvent) {
  if (event.key === "Escape" && !event.defaultPrevented && clicked === document.activeElement) {
    clicked?.blur();
  }
}
