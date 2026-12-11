import { lazy, type ComponentType, type LazyExoticComponent } from "react";

export const CHUNK_RELOAD_STORAGE_KEY = "fased.chunk-reload.v1";
export const CHUNK_RELOAD_COOLDOWN_MS = 15_000;

const CHUNK_ERROR_PATTERNS = [
  /failed to fetch dynamically imported module/i,
  /importing a module script failed/i,
  /error loading dynamically imported module/i,
  /loading (?:css )?chunk [^\n]*failed/i,
  /unable to preload css/i,
];

function extractErrorMessage(err: unknown): string {
  if (!err) return "";
  if (typeof err === "string") return err;
  if (err instanceof Error) return err.message || "";
  if (typeof err === "object" && "message" in err) {
    const msg = (err as { message?: unknown }).message;
    return typeof msg === "string" ? msg : "";
  }
  return "";
}

/**
 * Returns true when an error indicates a stale or missing Vite JS/CSS dynamic chunk
 * (for example, an open browser tab navigating to an unloaded route after a server
 * restart or app update replaced hashed assets).
 */
export function isChunkLoadError(err: unknown): boolean {
  const msg = extractErrorMessage(err);
  if (!msg) return false;
  return CHUNK_ERROR_PATTERNS.some((re) => re.test(msg));
}

/**
 * Triggers a single bounded page reload to fetch the latest `index.html` and chunk
 * manifest while preserving the current hash route (`#data/ai`, `#trade`, etc.).
 * Enforces a cooldown in `sessionStorage` so a genuinely offline server never loops.
 */
export function attemptChunkReloadOnce(opts?: {
  now?: number;
  reload?: () => void;
}): boolean {
  const now = opts?.now ?? Date.now();
  try {
    const raw = sessionStorage.getItem(CHUNK_RELOAD_STORAGE_KEY);
    if (raw) {
      const prev = Number.parseInt(raw, 10);
      if (Number.isFinite(prev) && now - prev < CHUNK_RELOAD_COOLDOWN_MS) {
        return false;
      }
    }
    sessionStorage.setItem(CHUNK_RELOAD_STORAGE_KEY, String(now));
  } catch {
    // If sessionStorage is unavailable, refuse to auto-reload to avoid a reload loop.
    return false;
  }
  const doReload =
    opts?.reload ??
    (() => {
      if (typeof window !== "undefined") {
        window.location.reload();
      }
    });
  doReload();
  return true;
}

/**
 * Installs Vite's official `vite:preloadError` listener so stale CSS or JS preload
 * chunks seamlessly reload the app once instead of throwing uncaught errors.
 */
export function installChunkPreloadRecovery(reload?: () => void): () => void {
  if (typeof window === "undefined") return () => {};
  const handler = (event: Event) => {
    const payload = (event as CustomEvent & { payload?: unknown }).payload;
    if (!payload || isChunkLoadError(payload)) {
      if (attemptChunkReloadOnce({ reload })) {
        event.preventDefault();
      }
    }
  };
  window.addEventListener("vite:preloadError", handler);
  return () => window.removeEventListener("vite:preloadError", handler);
}

/**
 * Drop-in replacement for `React.lazy` that transparently reloads the page once when
 * a dynamically imported route/modal chunk was invalidated by an app restart or update.
 */
// eslint-disable-next-line @typescript-eslint/no-explicit-any
export function lazyWithRetry<T extends ComponentType<any>>(
  factory: () => Promise<{ default: T }>,
  reload?: () => void,
): LazyExoticComponent<T> {
  return lazy(() =>
    factory().catch((err) => {
      if (isChunkLoadError(err) && attemptChunkReloadOnce({ reload })) {
        return new Promise<{ default: T }>(() => {});
      }
      throw err;
    }),
  );
}
