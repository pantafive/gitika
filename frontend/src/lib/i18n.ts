import { en } from "./locales/en.ts";

type Plural = Partial<Record<Intl.LDMLPluralRule, string>> & { other: string };
export type Message = string | Plural;
export type Key = keyof typeof en;
export type Catalog = Record<Key, Message>;

// Every catalog lists every key, so a translation that misses one fails the type check.
const catalogs = { en } satisfies Record<string, Catalog>;

export type Language = keyof typeof catalogs;
export const languages = Object.keys(catalogs) as Language[];

let language: Language = "en";
let plurals = new Intl.PluralRules(language);

// The backend resolves the preference against the system, so the tray and the window agree; a language this
// frontend has no catalog for falls back to English. Strings already on screen keep their language, so a change
// reloads the page.
export function speak(next: string): void {
  language = Object.hasOwn(catalogs, next) ? (next as Language) : "en";
  plurals = new Intl.PluralRules(language);
  document.documentElement.lang = language;
}

export function spoken(): Language {
  return language;
}

// A plural message picks its form by params.count; {name} takes params.name.
export function t(key: Key, params: Record<string, string | number> = {}): string {
  const message = catalogs[language][key] as Message;
  const text =
    typeof message === "string"
      ? message
      : (message[plurals.select(Number(params.count))] ?? message.other);
  return text.replace(/\{(\w+)\}/g, (whole, name: string) =>
    name in params ? String(params[name]) : whole,
  );
}
