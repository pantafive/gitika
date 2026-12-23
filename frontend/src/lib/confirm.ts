// Longer than a double-click, so one gesture cannot both ask and confirm.
export const armingMilliseconds = 500;

// A confirmation is a separate activation: not a later click of a double-click, nor one before the question could be read.
export function confirms(askedAt: number, now: number, clickCount: number): boolean {
  return clickCount <= 1 && now - askedAt >= armingMilliseconds;
}
