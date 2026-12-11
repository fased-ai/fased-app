import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  attemptChunkReloadOnce,
  CHUNK_RELOAD_COOLDOWN_MS,
  CHUNK_RELOAD_STORAGE_KEY,
  installChunkPreloadRecovery,
  isChunkLoadError,
  lazyWithRetry,
} from "./chunk-recovery";

function makeMemoryStorage(): Storage {
  const map = new Map<string, string>();
  return {
    get length() {
      return map.size;
    },
    clear() {
      map.clear();
    },
    getItem(key: string) {
      return map.has(key) ? (map.get(key) ?? null) : null;
    },
    key(index: number) {
      return Array.from(map.keys())[index] ?? null;
    },
    removeItem(key: string) {
      map.delete(key);
    },
    setItem(key: string, value: string) {
      map.set(key, String(value));
    },
  };
}

describe("chunk-recovery", () => {
  let memStorage: Storage;
  let winTarget: EventTarget;

  beforeEach(() => {
    memStorage = makeMemoryStorage();
    winTarget = new EventTarget();
    vi.stubGlobal("sessionStorage", memStorage);
    vi.stubGlobal("window", winTarget);
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("recognizes Vite, Chromium, Safari, and Firefox dynamic import failures", () => {
    expect(
      isChunkLoadError(
        new TypeError(
          "Failed to fetch dynamically imported module: http://127.0.0.1:7332/assets/DataApisWorkspace-BH9-XDG5.js",
        ),
      ),
    ).toBe(true);
    expect(
      isChunkLoadError(new Error("Importing a module script failed.")),
    ).toBe(true);
    expect(
      isChunkLoadError(
        new Error(
          "error loading dynamically imported module: http://127.0.0.1:7332/assets/foo.js",
        ),
      ),
    ).toBe(true);
    expect(
      isChunkLoadError(new Error("Unable to preload CSS for /assets/x.css")),
    ).toBe(true);
    expect(isChunkLoadError(new Error("Network timeout on API call"))).toBe(
      false,
    );
    expect(isChunkLoadError(null)).toBe(false);
  });

  it("reloads at most once per cooldown window and prevents infinite loops", () => {
    const reload = vi.fn();
    expect(attemptChunkReloadOnce({ now: 1_000, reload })).toBe(true);
    expect(reload).toHaveBeenCalledTimes(1);
    expect(memStorage.getItem(CHUNK_RELOAD_STORAGE_KEY)).toBe("1000");

    // Second attempt inside cooldown refuses to loop.
    expect(attemptChunkReloadOnce({ now: 5_000, reload })).toBe(false);
    expect(reload).toHaveBeenCalledTimes(1);

    // After cooldown expires, a fresh app update can reload again.
    expect(
      attemptChunkReloadOnce({
        now: 1_000 + CHUNK_RELOAD_COOLDOWN_MS + 1,
        reload,
      }),
    ).toBe(true);
    expect(reload).toHaveBeenCalledTimes(2);
  });

  it("handles vite:preloadError by preventing default and reloading once", () => {
    const reload = vi.fn();
    const cleanup = installChunkPreloadRecovery(reload);
    try {
      const ev = new Event("vite:preloadError", { cancelable: true });
      Object.defineProperty(ev, "payload", {
        value: new Error("Unable to preload CSS for /assets/x.css"),
      });
      winTarget.dispatchEvent(ev);
      expect(ev.defaultPrevented).toBe(true);
      expect(reload).toHaveBeenCalledTimes(1);

      // Second event during cooldown does not trigger another reload.
      const ev2 = new Event("vite:preloadError", { cancelable: true });
      winTarget.dispatchEvent(ev2);
      expect(ev2.defaultPrevented).toBe(false);
      expect(reload).toHaveBeenCalledTimes(1);
    } finally {
      cleanup();
    }
  });

  it("wraps React.lazy to reload on stale chunk errors", async () => {
    const reload = vi.fn();
    const LazyStale = lazyWithRetry(
      () =>
        Promise.reject(
          new TypeError(
            "Failed to fetch dynamically imported module: http://127.0.0.1:7332/assets/DataApisWorkspace-OLD.js",
          ),
        ),
      reload,
    );
    const lazyInternal = LazyStale as unknown as {
      _init: (p: unknown) => unknown;
      _payload: unknown;
    };
    let thrownPromise: unknown;
    try {
      lazyInternal._init(lazyInternal._payload);
    } catch (p) {
      thrownPromise = p;
    }
    expect(thrownPromise).toBeInstanceOf(Promise);
    await new Promise((r) => setTimeout(r, 10));
    expect(reload).toHaveBeenCalledTimes(1);
  });
});
