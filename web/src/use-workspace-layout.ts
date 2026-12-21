import { useCallback, useEffect, useState, type SetStateAction } from "react";
import { useUI } from "./ui-preferences";
import { useWorkspaceToast } from "./workspace";

function readLayout(key: string) {
  try {
    return window.localStorage.getItem(key);
  } catch {
    return undefined;
  }
}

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

export function useWorkspaceLayout<T>(
  key: string,
  load: () => T,
  save: (value: T) => void,
  adopt?: (current: T, incoming: T) => T,
) {
  const { t } = useUI();
  const { setToast } = useWorkspaceToast();
  function snapshot() {
    const raw = readLayout(key);
    const value = load();
    return { value, revision: { raw, accepted: value, pending: value } };
  }
  const [{ value, revision }, setLayout] = useState(snapshot);
  const update = useCallback((action: SetStateAction<T>) => {
    setLayout((prev) => {
      const next =
        typeof action === "function"
          ? (action as (prev: T) => T)(prev.value)
          : action;
      return Object.is(next, prev.value) ? prev : { ...prev, value: next };
    });
  }, []);
  useEffect(() => {
    const receive = (event: StorageEvent) => {
      if (event.key !== key || event.newValue === null) return;
      const incoming = snapshot();
      setLayout((prev) => {
        // A draft based on an older revision must survive a competing save.
        if (
          prev.value !== prev.revision.accepted ||
          incoming.revision.raw === prev.revision.raw
        )
          return prev;
        const next = adopt ? adopt(prev.value, incoming.value) : incoming.value;
        return {
          value: next,
          revision: {
            raw: incoming.revision.raw,
            accepted: next,
            pending: next,
          },
        };
      });
    };
    window.addEventListener("storage", receive);
    return () => window.removeEventListener("storage", receive);
  }, [key, load, adopt]);
  useEffect(() => {
    // A pending Web Lock can outlive several edits, including an undo.
    revision.pending = value;
    if (value === revision.accepted) return;
    const warn = () =>
      setToast(t("Layout could not be saved. Changes remain in this window."));
    const persist = () => {
      if (revision.pending !== value || revision.accepted === value) return;
      const status = commitLayout(
        () => readLayout(key),
        save,
        revision.raw,
        value,
      );
      if (status === "conflict")
        return setToast(
          t("Layout changed in another window. Local edits are unsaved."),
        );
      if (status !== "saved") return warn();
      revision.raw = JSON.stringify(value);
      revision.accepted = value;
    };
    // Serialize cooperating windows when Web Locks are available.
    if (navigator.locks) void navigator.locks.request(key, persist).catch(warn);
    else persist();
  }, [key, revision, value, save, setToast, t]);
  return [value, update] as const;
}
