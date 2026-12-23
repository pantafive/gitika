// The item a key moves menu focus to, wrapping at either end; index is -1 while the menu itself has focus, as after
// a click opens it, so Up then starts from the last item. undefined for a key that moves nothing.
export function menuTarget(key: string, index: number, count: number): number | undefined {
  switch (key) {
    case "ArrowDown":
      return (index + 1) % count;
    case "ArrowUp":
      return index < 0 ? count - 1 : (index - 1 + count) % count;
    case "Home":
      return 0;
    case "End":
      return count - 1;
    default:
      return undefined;
  }
}
