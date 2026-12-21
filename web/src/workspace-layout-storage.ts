// The versioned domain writers remain responsible for serialization and legacy mirrors.
export function commitLayout<T>(
  read: () => string | null | undefined,
  save: (value: T) => void,
  base: string | null | undefined,
  value: T,
) {
  if (base === undefined) return "unavailable";
  if (read() !== base) return "conflict";
  try {
    save(value);
    return read() === JSON.stringify(value) ? "saved" : "unavailable";
  } catch {
    return "unavailable";
  }
}
