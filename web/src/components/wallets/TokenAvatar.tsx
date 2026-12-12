import { useEffect, useState } from "react";
import { useCore } from "../../core";

const MAX_SOLANA_ICON_BATCH = 36;
const SVG_MONOGRAM_TTL_MS = 5 * 60_000;

interface CachedIconEntry {
  uri: string;
  expiresAt?: number;
}

const dataUriCache = new Map<string, CachedIconEntry>();
const inflightMap = new Map<string, Promise<string | null>>();

type BatchWaiter = {
  mint: string;
  resolve: (uri: string | null) => void;
};

let batchQueue: BatchWaiter[] = [];
let batchTimer: ReturnType<typeof setTimeout> | null = null;
let batchRequester: (<T>(path: string, method?: string) => Promise<T>) | null =
  null;

function readCachedIcon(mint: string): string | null {
  const hit = dataUriCache.get(mint);
  if (!hit) return null;
  if (hit.expiresAt && Date.now() > hit.expiresAt) {
    dataUriCache.delete(mint);
    return null;
  }
  return hit.uri;
}

function storeCachedIcon(mint: string, uri: string): void {
  const isSvg = uri.startsWith("data:image/svg+xml");
  dataUriCache.set(mint, {
    uri,
    expiresAt: isSvg ? Date.now() + SVG_MONOGRAM_TTL_MS : undefined,
  });
}

function flushIconBatch() {
  batchTimer = null;
  const req = batchRequester;
  if (!req || batchQueue.length === 0) {
    batchQueue = [];
    return;
  }
  const waiters = batchQueue;
  batchQueue = [];

  const uniqueMints = Array.from(new Set(waiters.map((w) => w.mint)));
  const chunks: string[][] = [];
  for (let i = 0; i < uniqueMints.length; i += MAX_SOLANA_ICON_BATCH) {
    chunks.push(uniqueMints.slice(i, i + MAX_SOLANA_ICON_BATCH));
  }

  for (const chunk of chunks) {
    const chunkSet = new Set(chunk);
    const chunkWaiters = waiters.filter((w) => chunkSet.has(w.mint));
    void req<{ icons?: Record<string, string> }>(
      `solana/token-icons?mints=${encodeURIComponent(chunk.join(","))}`,
      "GET",
    )
      .then((res) => {
        const icons = res?.icons ?? {};
        for (const w of chunkWaiters) {
          const uri = icons[w.mint] || null;
          if (uri) storeCachedIcon(w.mint, uri);
          w.resolve(uri);
        }
      })
      .catch(() => {
        for (const w of chunkWaiters) {
          w.resolve(null);
        }
      });
  }
}

function requestBatchedSolanaIcon(
  mint: string,
  coreRequest: <T>(path: string, method?: string) => Promise<T>,
): Promise<string | null> {
  const cached = readCachedIcon(mint);
  if (cached) return Promise.resolve(cached);
  const existing = inflightMap.get(mint);
  if (existing) return existing;

  batchRequester = coreRequest;
  const p = new Promise<string | null>((resolve) => {
    batchQueue.push({ mint, resolve });
    if (batchQueue.length >= MAX_SOLANA_ICON_BATCH) {
      if (batchTimer) {
        clearTimeout(batchTimer);
        batchTimer = null;
      }
      flushIconBatch();
    } else if (!batchTimer) {
      batchTimer = setTimeout(flushIconBatch, 35);
    }
  }).finally(() => {
    inflightMap.delete(mint);
  });
  inflightMap.set(mint, p);
  return p;
}

const MONOGRAM_CLASSES = [
  "is-c0",
  "is-c1",
  "is-c2",
  "is-c3",
  "is-c4",
  "is-c5",
] as const;

function colorIndex(seed: string): number {
  let hash = 0;
  for (let i = 0; i < seed.length; i++) {
    hash = (hash * 31 + seed.charCodeAt(i)) | 0;
  }
  return Math.abs(hash) % MONOGRAM_CLASSES.length;
}

function initials(symbol?: string, mint?: string): string {
  const clean = (symbol || "").replace(/[^A-Za-z0-9]/g, "").toUpperCase();
  if (clean.length > 0) return clean.slice(0, 3);
  const m = (mint || "").replace(/[^A-Za-z0-9]/g, "").toUpperCase();
  return m.slice(0, 2) || "TK";
}

export function TokenAvatar({
  mint,
  symbol,
  logoUri,
  size = 24,
}: {
  mint: string;
  symbol?: string;
  logoUri?: string;
  size?: 20 | 24 | 28 | 32;
}) {
  const core = useCore();
  const isStaticLocal = Boolean(logoUri && logoUri.startsWith("/wen/"));

  const [resolvedSrc, setResolvedSrc] = useState<string>(() => {
    if (isStaticLocal && logoUri) return logoUri;
    if (!mint) return "";
    return readCachedIcon(mint) ?? "";
  });
  const [failed, setFailed] = useState(false);

  const coreMode = core.mode;
  const coreRequest = core.request;

  useEffect(() => {
    setFailed(false);
    if (isStaticLocal && logoUri) {
      setResolvedSrc(logoUri);
      return;
    }
    if (!mint) {
      setResolvedSrc("");
      return;
    }
    const cached = readCachedIcon(mint);
    if (cached) {
      setResolvedSrc(cached);
      return;
    }
    setResolvedSrc("");
    if (coreMode !== "ready") return;
    let active = true;
    void requestBatchedSolanaIcon(mint, coreRequest).then((uri) => {
      if (!active) return;
      if (uri) {
        setResolvedSrc(uri);
      } else {
        setFailed(true);
      }
    });
    return () => {
      active = false;
    };
  }, [coreMode, coreRequest, isStaticLocal, logoUri, mint]);

  const cls = `wt-tok-avatar is-s${size}`;
  if (resolvedSrc && !failed) {
    return (
      <img
        className={cls}
        src={resolvedSrc}
        alt={symbol || mint}
        width={size}
        height={size}
        loading="lazy"
        decoding="async"
        onError={() => setFailed(true)}
      />
    );
  }
  const idx = colorIndex(mint || symbol || "sol");
  return (
    <span
      className={`${cls} is-monogram ${MONOGRAM_CLASSES[idx]}`}
      aria-hidden="true"
    >
      {initials(symbol, mint)}
    </span>
  );
}
