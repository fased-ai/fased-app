import { useEffect, useState } from "react";
import { useCore } from "../../core";

const dataUriCache = new Map<string, string>();
const inflightMap = new Map<string, Promise<string | null>>();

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
    return dataUriCache.get(mint) ?? "";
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
    const cached = dataUriCache.get(mint);
    if (cached) {
      setResolvedSrc(cached);
      return;
    }
    setResolvedSrc("");
    if (coreMode !== "ready") return;
    let active = true;
    let pending = inflightMap.get(mint);
    if (!pending) {
      pending = coreRequest<{ dataUri?: string }>(
        `solana/token-icon?mint=${encodeURIComponent(mint)}&format=datauri`,
        "GET",
      )
        .then((res) => {
          const uri = res?.dataUri || null;
          if (uri && !uri.startsWith("data:image/svg+xml")) {
            dataUriCache.set(mint, uri);
          }
          return uri;
        })
        .catch(() => null)
        .finally(() => {
          inflightMap.delete(mint);
        });
      inflightMap.set(mint, pending);
    }
    void pending.then((uri) => {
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
