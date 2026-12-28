import type { Language } from "./ui-language";
import { mineCopy } from "./ui-language-mine";
import { messages } from "./ui-language-pages";

const languages = ["ru", "es", "zh", "ko", "tr"] as const;
export type Dictionaries = Record<
  Exclude<Language, "en">,
  Record<string, string>
>;

function placeholders(value: string) {
  return (value.match(/\{\w+\}/g) ?? []).sort().join(",");
}

// Compiled by Vite and tests only. A running instance loads a single dictionary.
export function compileCatalog(
  source: string,
  extra: Record<string, readonly string[]> = {},
) {
  const dictionaries = Object.fromEntries(
    languages.map((code) => [code, Object.create(null)]),
  ) as Dictionaries;
  function add(key: string, fields: readonly string[]) {
    if (Object.hasOwn(dictionaries.ru, key))
      throw new Error("Duplicate message: " + key);
    if (!key.trim() || fields.length !== languages.length)
      throw new Error("Incomplete message: " + key);
    const tokens = placeholders(key);
    for (const [i, language] of languages.entries()) {
      const text = fields[i];
      if (!text.trim() || placeholders(text) !== tokens)
        throw new Error("Invalid " + language + " translation: " + key);
      dictionaries[language][key] = text;
    }
  }
  for (const record of source.split("\n")) {
    if (!record) continue;
    const [key, ...fields] = record.split("\t");
    add(key, fields);
  }
  for (const [key, fields] of Object.entries(extra)) add(key, fields);
  return dictionaries;
}

export const dictionaries = compileCatalog(messages, mineCopy);
export const copyKeys = Object.keys(dictionaries.ru);
