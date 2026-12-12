import { memo, useEffect, useState } from "react";
import { useCore } from "../../core";
import { BASE58_MINT_RE } from "../../wallets";
import { TokenAvatar } from "../wallets/TokenAvatar";
import { cleanDisplayTicker } from "../../unified-markets";
import { resolveAssetBadgeMeta } from "./asset-badge-meta";

type CoreReqFn = <T>(path: string, method?: string) => Promise<T>;

const iconDataUriCache = new Map<string, string>();
const iconMissCache = new Set<string>();

interface BatchQueue {
  coreRequest: CoreReqFn;
  pending: Map<string, Array<(uri: string | null) => void>>;
  timer: number | null;
}

const batchQueues = new WeakMap<CoreReqFn, BatchQueue>();

function normalizeLookupSymbol(raw: string): string {
  const s = (raw || "").trim();
  if (!s || s.length > 64) return "";
  if (BASE58_MINT_RE.test(s)) return s;
  // Normalize pair/quote suffixes (e.g. BNBUSDT -> BNB, EURUSDC -> EUR, ETH-PERP -> ETH)
  // so Binance/Bybit/OKX pairs immediately hit the client-side icon cache shared with Hyperliquid.
  let base = s;
  const slash = base.indexOf("/");
  if (slash > 0) base = base.slice(0, slash);
  const up = base.toUpperCase();
  for (const suf of [
    "-PERP",
    "_PERP",
    "-USDC",
    "-USDT",
    "-USD",
    "_USDC",
    "_USDT",
    "_USD",
  ]) {
    if (up.endsWith(suf) && base.length > suf.length) {
      base = base.slice(0, -suf.length);
      break;
    }
  }
  const up2 = base.toUpperCase();
  if (up2.length > 5 && up2.endsWith("FDUSD") && up2 !== "FDUSD") {
    base = base.slice(0, -5);
  } else if (up2.length > 4 && up2.endsWith("USDT") && up2 !== "USDT") {
    base = base.slice(0, -4);
  } else if (up2.length > 4 && up2.endsWith("USDC") && up2 !== "USDC") {
    base = base.slice(0, -4);
  } else if (up2.length > 4 && up2.endsWith("BUSD") && up2 !== "BUSD") {
    base = base.slice(0, -4);
  }
  return base.trim() || s;
}

function flushBatch(queue: BatchQueue): void {
  queue.timer = null;
  const entries = Array.from(queue.pending.entries());
  queue.pending.clear();
  if (entries.length === 0) return;

  // Chunk into batches of at most 36 symbols per request.
  for (let i = 0; i < entries.length; i += 36) {
    const chunk = entries.slice(i, i + 36);
    const symbols = chunk.map(([sym]) => sym);
    const query = symbols.map((s) => encodeURIComponent(s)).join(",");
    void queue
      .coreRequest<{ icons?: Record<string, string> }>(
        `market/icons?symbols=${query}`,
        "GET",
      )
      .then((res) => {
        const map = res?.icons ?? {};
        for (const [sym, waiters] of chunk) {
          const uri = map[sym] || "";
          if (uri && uri.startsWith("data:image/svg+xml;base64,")) {
            iconDataUriCache.set(sym, uri);
            for (const fn of waiters) fn(uri);
          } else {
            iconMissCache.add(sym);
            for (const fn of waiters) fn(null);
          }
        }
      })
      .catch(() => {
        for (const [, waiters] of chunk) {
          for (const fn of waiters) fn(null);
        }
      });
  }
}

function requestBatchedMarketIcon(
  coreRequest: CoreReqFn,
  symbol: string,
): Promise<string | null> {
  const key = normalizeLookupSymbol(symbol);
  if (!key) return Promise.resolve(null);
  const hit = iconDataUriCache.get(key);
  if (hit) return Promise.resolve(hit);
  if (iconMissCache.has(key)) return Promise.resolve(null);

  return new Promise((resolve) => {
    let queue = batchQueues.get(coreRequest);
    if (!queue) {
      queue = { coreRequest, pending: new Map(), timer: null };
      batchQueues.set(coreRequest, queue);
    }
    const existing = queue.pending.get(key);
    if (existing) {
      existing.push(resolve);
    } else {
      queue.pending.set(key, [resolve]);
    }
    if (queue.timer === null) {
      queue.timer = window.setTimeout(() => flushBatch(queue!), 16);
    }
  });
}

export interface MarketAssetIconProps {
  symbol: string;
  venue?: string;
  label?: string;
  logoUri?: string;
  size?: "xs" | "sm" | "md" | 14 | 16 | 18 | 20 | 24;
  className?: string;
}

function resolvePxSize(size: MarketAssetIconProps["size"]): {
  px: 14 | 16 | 18 | 20 | 24;
  badgeSize: "xs" | "sm" | "md";
  tokSize: 20 | 24;
} {
  if (size === "xs" || size === 14) {
    return { px: 14, badgeSize: "xs", tokSize: 20 };
  }
  if (size === 16) {
    return { px: 16, badgeSize: "sm", tokSize: 20 };
  }
  if (size === "sm" || size === 18) {
    return { px: 18, badgeSize: "sm", tokSize: 20 };
  }
  if (size === 20) {
    return { px: 20, badgeSize: "sm", tokSize: 20 };
  }
  return { px: 24, badgeSize: "md", tokSize: 24 };
}

export const MarketAssetIcon = memo(function MarketAssetIcon({
  symbol,
  venue,
  label,
  logoUri,
  size = "sm",
  className = "",
}: MarketAssetIconProps) {
  const core = useCore();
  const isSolanaMint =
    (venue?.trim().toLowerCase() === "solana" || BASE58_MINT_RE.test(symbol)) &&
    BASE58_MINT_RE.test(symbol);
  const { px, badgeSize, tokSize } = resolvePxSize(size);

  const lookupKey = normalizeLookupSymbol(symbol);
  const [src, setSrc] = useState<string>(() => {
    if (isSolanaMint || !lookupKey) return "";
    return iconDataUriCache.get(lookupKey) ?? "";
  });
  const [failed, setFailed] = useState(false);

  const coreMode = core.mode;
  const coreRequest = core.request;

  useEffect(() => {
    if (isSolanaMint || !lookupKey) return;
    setFailed(false);
    const cached = iconDataUriCache.get(lookupKey);
    if (cached) {
      setSrc(cached);
      return;
    }
    if (iconMissCache.has(lookupKey) || coreMode !== "ready") {
      setSrc("");
      return;
    }
    let active = true;
    void requestBatchedMarketIcon(coreRequest as CoreReqFn, lookupKey).then(
      (uri) => {
        if (!active) return;
        if (uri) setSrc(uri);
      },
    );
    return () => {
      active = false;
    };
  }, [coreMode, coreRequest, isSolanaMint, lookupKey]);

  if (isSolanaMint) {
    return (
      <TokenAvatar
        mint={symbol}
        symbol={label || cleanDisplayTicker(symbol)}
        logoUri={logoUri}
        size={tokSize}
      />
    );
  }

  if (src && !failed) {
    return (
      <img
        className={`mkt-asset-icon is-px-${px} ${className}`.trim()}
        src={src}
        alt=""
        aria-hidden="true"
        width={px}
        height={px}
        loading="lazy"
        decoding="async"
        onError={() => setFailed(true)}
      />
    );
  }

  const meta = resolveAssetBadgeMeta(cleanDisplayTicker(symbol, label));
  return (
    <span
      className={`nws-asset-badge f-mono ${meta.tone} is-sz-${badgeSize} ${className}`.trim()}
      aria-hidden="true"
    >
      {meta.glyph}
    </span>
  );
});
