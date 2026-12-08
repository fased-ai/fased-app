import { useEffect, useMemo, useState } from "react";
import { useCore } from "../../core";
import { ShieldCheck } from "../../icons";
import {
  formatCompactMarketCap,
  formatCompactVolume,
  formatMarketPrice,
  isReferenceOnlyVenue,
  venueDisplayName,
  type CustomFeedSummary,
  type Instrument,
} from "../../market-data";
import { REFERENCE_SYMBOL_PRESETS } from "./reference-overlays";
import { useUI } from "../../ui-preferences";
import {
  BASE58_MINT_RE,
  SOLANA_COMMON_TOKENS,
  lookupSolanaTokenMeta,
  searchSolanaTokens,
  type SolanaTokenMeta,
  type WalletBalanceResult,
} from "../../wallets";
import { TokenAvatar } from "../wallets/TokenAvatar";
import { shortAddress } from "../wallets/wallet-helpers";

export interface MarketSelection {
  venue: string;
  symbol: string;
  coinId?: string;
  label?: string;
}

interface SolanaListRow {
  mint: string;
  symbol: string;
  name?: string;
  logoUri?: string;
  priceUsd?: number;
  change24hPct?: number | null;
  marketCapUsd?: number;
  liquidityUsd?: number;
  verified?: boolean | null;
}

export function resolveHyperliquidSymbolInput(
  raw: string,
  instruments: Instrument[],
): MarketSelection | null {
  const clean = raw.trim();
  if (!clean) return null;
  const lower = clean.toLowerCase();
  const matched = instruments.find(
    (it) =>
      it.symbol.toLowerCase() === lower ||
      it.base.toLowerCase() === lower ||
      (it.coinId && it.coinId.toLowerCase() === lower),
  );
  if (matched) {
    return {
      venue: "hyperliquid",
      symbol: matched.symbol,
      coinId: matched.coinId || matched.symbol,
      label: matched.symbol,
    };
  }
  const sym = /^k[A-Za-z0-9]+$/.test(clean)
    ? `k${clean.slice(1).toUpperCase()}`
    : clean.toUpperCase();
  return {
    venue: "hyperliquid",
    symbol: sym,
    coinId: sym,
    label: sym,
  };
}

export function MarketPickerPopover({
  venues,
  activeVenue,
  activeSymbol,
  hlInstruments = [],
  solanaBalance,
  customFeeds = [],
  onSelect,
  onClose,
}: {
  venues: readonly string[];
  activeVenue: string;
  activeSymbol: string;
  hlInstruments?: Instrument[];
  solanaBalance?: WalletBalanceResult | null;
  customFeeds?: CustomFeedSummary[];
  onSelect: (sel: MarketSelection) => void;
  onClose: () => void;
}) {
  const { t } = useUI();
  const core = useCore();
  const normActiveVenue = activeVenue.trim().toLowerCase();
  const [draftVenue, setDraftVenue] = useState<string>(() =>
    venues.includes(normActiveVenue)
      ? normActiveVenue
      : (venues[0] ?? "hyperliquid"),
  );
  const [query, setQuery] = useState("");
  const [hlFilter, setHlFilter] = useState<"all" | "perp" | "spot">("all");
  const [solanaResults, setSolanaResults] = useState<SolanaTokenMeta[]>([]);
  const [solanaLookupMeta, setSolanaLookupMeta] =
    useState<SolanaTokenMeta | null>(null);
  const [searchingSol, setSearchingSol] = useState(false);

  useEffect(() => {
    if (draftVenue !== "solana" || core.mode !== "ready") {
      setSolanaResults([]);
      setSolanaLookupMeta(null);
      setSearchingSol(false);
      return;
    }
    const q = query.trim();
    if (!q) {
      setSolanaResults([]);
      setSolanaLookupMeta(null);
      setSearchingSol(false);
      return;
    }
    let alive = true;
    if (BASE58_MINT_RE.test(q)) {
      setSearchingSol(true);
      setSolanaResults([]);
      void lookupSolanaTokenMeta(core, [q])
        .then((res) => {
          if (!alive) return;
          setSolanaLookupMeta(res.tokens?.[q] ?? null);
          setSearchingSol(false);
        })
        .catch(() => {
          if (!alive) return;
          setSolanaLookupMeta(null);
          setSearchingSol(false);
        });
      return () => {
        alive = false;
      };
    }
    setSolanaLookupMeta(null);
    if (q.length < 2) {
      setSolanaResults([]);
      setSearchingSol(false);
      return;
    }
    setSearchingSol(true);
    const timer = window.setTimeout(() => {
      void searchSolanaTokens(core, q, 20)
        .then((res) => {
          if (!alive) return;
          setSolanaResults(res.tokens ?? []);
          setSearchingSol(false);
        })
        .catch(() => {
          if (!alive) return;
          setSolanaResults([]);
          setSearchingSol(false);
        });
    }, 220);
    return () => {
      alive = false;
      window.clearTimeout(timer);
    };
  }, [core, draftVenue, query]);

  const filteredHl = useMemo(() => {
    const q = query.trim().toLowerCase();
    return hlInstruments
      .filter((it) => {
        if (hlFilter === "perp" && it.isSpot) return false;
        if (hlFilter === "spot" && !it.isSpot) return false;
        if (!q) return true;
        return (
          it.symbol.toLowerCase().includes(q) ||
          it.base.toLowerCase().includes(q) ||
          (it.coinId ? it.coinId.toLowerCase().includes(q) : false)
        );
      })
      .slice(0, 60);
  }, [hlFilter, hlInstruments, query]);

  const solRows: SolanaListRow[] = useMemo(() => {
    const q = query.trim();
    if (BASE58_MINT_RE.test(q)) {
      if (solanaLookupMeta) {
        return [
          {
            mint: q,
            symbol: solanaLookupMeta.symbol || shortAddress(q),
            name: solanaLookupMeta.name,
            logoUri: solanaLookupMeta.logoUri,
            priceUsd: solanaLookupMeta.priceUsd,
            change24hPct: solanaLookupMeta.change24hPct,
            marketCapUsd: solanaLookupMeta.marketCapUsd,
            liquidityUsd: solanaLookupMeta.liquidityUsd,
            verified: solanaLookupMeta.verified,
          },
        ];
      }
      return [];
    }
    if (q.length >= 2) {
      return solanaResults.map((tk) => ({
        mint: tk.mint,
        symbol: tk.symbol || shortAddress(tk.mint),
        name: tk.name,
        logoUri: tk.logoUri,
        priceUsd: tk.priceUsd,
        change24hPct: tk.change24hPct,
        marketCapUsd: tk.marketCapUsd,
        liquidityUsd: tk.liquidityUsd,
        verified: tk.verified,
      }));
    }
    const byMint = new Map<string, SolanaListRow>();
    for (const tk of SOLANA_COMMON_TOKENS) {
      byMint.set(tk.mint, {
        mint: tk.mint,
        symbol: tk.symbol,
        name: tk.symbol === "SOL" ? "Solana" : tk.symbol,
        verified: true,
      });
    }
    for (const held of solanaBalance?.tokens ?? []) {
      const m = held.mint?.trim();
      if (!m) continue;
      const existing = byMint.get(m);
      byMint.set(m, {
        mint: m,
        symbol: held.symbol || existing?.symbol || shortAddress(m),
        name: held.name || existing?.name,
        logoUri: held.logoUri || existing?.logoUri,
        priceUsd: held.priceUsd || existing?.priceUsd,
        marketCapUsd: existing?.marketCapUsd,
        liquidityUsd: existing?.liquidityUsd,
        verified: existing?.verified ?? held.verified,
      });
    }
    const rows = Array.from(byMint.values());
    if (!q) return rows;
    const ql = q.toLowerCase();
    return rows.filter(
      (r) =>
        r.symbol.toLowerCase().includes(ql) ||
        (r.name && r.name.toLowerCase().includes(ql)) ||
        r.mint.toLowerCase().includes(ql),
    );
  }, [query, solanaBalance?.tokens, solanaLookupMeta, solanaResults]);

  function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    const trimmed = query.trim();
    if (draftVenue === "hyperliquid") {
      if (trimmed) {
        const sel = resolveHyperliquidSymbolInput(trimmed, hlInstruments);
        if (sel) {
          onSelect(sel);
          onClose();
        }
      } else if (filteredHl[0]) {
        const first = filteredHl[0];
        onSelect({
          venue: "hyperliquid",
          symbol: first.symbol,
          coinId: first.coinId || first.symbol,
          label: first.symbol,
        });
        onClose();
      }
      return;
    }
    if (draftVenue === "solana") {
      if (BASE58_MINT_RE.test(trimmed)) {
        onSelect({
          venue: "solana",
          symbol: trimmed,
          label: solanaLookupMeta?.symbol || shortAddress(trimmed),
        });
        onClose();
        return;
      }
      if (solRows[0]) {
        onSelect({
          venue: "solana",
          symbol: solRows[0].mint,
          label: solRows[0].symbol,
        });
        onClose();
      }
      return;
    }
    if (trimmed) {
      onSelect({
        venue: draftVenue,
        symbol: trimmed.toUpperCase(),
        label: trimmed.toUpperCase(),
      });
      onClose();
    }
  }

  return (
    <form
      className="trade-tile-popover trd-market-popover trd-market-picker"
      data-testid="market-picker-popover"
      onSubmit={handleSubmit}
      onClick={(e) => e.stopPropagation()}
    >
      <div className="trd-chip-row" role="group" aria-label={t("Venue")}>
        {venues.map((v) => (
          <button
            key={v}
            type="button"
            className={`trd-chip ${draftVenue === v ? "is-selected" : ""}`}
            aria-pressed={draftVenue === v}
            onClick={() => {
              setDraftVenue(v);
              setQuery("");
            }}
          >
            {venueDisplayName(v)}
          </button>
        ))}
      </div>

      {draftVenue === "hyperliquid" && (
        <div
          className="trd-chip-row"
          role="group"
          aria-label={t("Market type")}
        >
          {(["all", "perp", "spot"] as const).map((kind) => (
            <button
              key={kind}
              type="button"
              className={`trd-chip ${hlFilter === kind ? "is-selected" : ""}`}
              aria-pressed={hlFilter === kind}
              onClick={() => setHlFilter(kind)}
            >
              {kind === "all"
                ? t("All")
                : kind === "perp"
                  ? t("Perps")
                  : t("Spot")}
            </button>
          ))}
        </div>
      )}

      <div className="trd-market-search-row">
        <input
          type="search"
          aria-label={t("Symbol")}
          placeholder={
            draftVenue === "solana"
              ? t("Search token or paste mint")
              : draftVenue === "hyperliquid"
                ? t("Search Hyperliquid markets")
                : t("Symbol")
          }
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          autoFocus
        />
        <button
          type="submit"
          className="wt-btn-rose-sm"
          disabled={
            draftVenue !== "solana" && !query.trim() && filteredHl.length === 0
          }
        >
          {t("Open")}
        </button>
      </div>

      {draftVenue === "hyperliquid" && (
        <div
          className="trd-market-picker-list"
          role="listbox"
          aria-label={t("Hyperliquid")}
        >
          {filteredHl.map((inst) => {
            const selected = Boolean(
              normActiveVenue === "hyperliquid" &&
              (activeSymbol.toLowerCase() === inst.symbol.toLowerCase() ||
                (inst.coinId &&
                  activeSymbol.toLowerCase() === inst.coinId.toLowerCase())),
            );
            const chg = inst.change24hPct ?? 0;
            return (
              <button
                key={`${inst.symbol}:${inst.coinId ?? ""}`}
                type="button"
                role="option"
                aria-selected={selected}
                className={`trd-market-row ${selected ? "is-selected" : ""}`}
                data-symbol={inst.symbol}
                onClick={() => {
                  onSelect({
                    venue: "hyperliquid",
                    symbol: inst.symbol,
                    coinId: inst.coinId || inst.symbol,
                    label: inst.symbol,
                  });
                  onClose();
                }}
              >
                <span className="trd-market-row-main">
                  <strong>{inst.symbol}</strong>
                  {inst.isSpot ? (
                    <span className="trd-market-badge">{t("Spot")}</span>
                  ) : inst.maxLeverage ? (
                    <span className="trd-market-badge mono">
                      {inst.maxLeverage}x
                    </span>
                  ) : null}
                </span>
                <span className="trd-market-row-metrics mono">
                  <span>
                    {(inst.markPrice ?? 0) > 0
                      ? formatMarketPrice(inst.markPrice!)
                      : "—"}
                  </span>
                  <span className={chg >= 0 ? "wt-pos" : "wt-neg"}>
                    {(inst.markPrice ?? 0) > 0
                      ? `${chg >= 0 ? "+" : ""}${chg.toFixed(2)}%`
                      : "—"}
                  </span>
                  <span className="subtle">
                    {(inst.volume24hUsd ?? 0) > 0
                      ? `$${formatCompactVolume(inst.volume24hUsd!)}`
                      : "—"}
                  </span>
                </span>
              </button>
            );
          })}
          {filteredHl.length === 0 && (
            <div className="trd-market-picker-empty">
              <span className="subtle">
                {query.trim()
                  ? t("Press Open to chart custom ticker")
                  : t("Loading markets...")}
              </span>
            </div>
          )}
        </div>
      )}

      {draftVenue === "solana" && (
        <div
          className="trd-market-picker-list"
          role="listbox"
          aria-label={t("Solana")}
        >
          {searchingSol && (
            <div className="trd-market-picker-empty">
              <span className="subtle">{t("Searching Solana tokens...")}</span>
            </div>
          )}
          {BASE58_MINT_RE.test(query.trim()) && (
            <button
              type="button"
              className="trd-market-row trd-market-row-direct"
              onClick={() => {
                const mint = query.trim();
                onSelect({
                  venue: "solana",
                  symbol: mint,
                  label: solanaLookupMeta?.symbol || shortAddress(mint),
                });
                onClose();
              }}
            >
              <span className="trd-market-row-main">
                <strong>
                  {solanaLookupMeta?.symbol || shortAddress(query.trim())}
                </strong>
                <span className="trd-market-badge mono">
                  {shortAddress(query.trim())}
                </span>
              </span>
              <span className="subtle">{t("Open mint")}</span>
            </button>
          )}
          {solRows.map((row) => {
            const selected =
              normActiveVenue === "solana" && activeSymbol === row.mint;
            const chg = row.change24hPct;
            return (
              <button
                key={row.mint}
                type="button"
                role="option"
                aria-selected={selected}
                className={`trd-market-row ${selected ? "is-selected" : ""}`}
                data-symbol={row.mint}
                onClick={() => {
                  onSelect({
                    venue: "solana",
                    symbol: row.mint,
                    label: row.symbol,
                  });
                  onClose();
                }}
              >
                <span className="trd-market-row-main">
                  <TokenAvatar
                    mint={row.mint}
                    symbol={row.symbol}
                    logoUri={row.logoUri}
                    size={20}
                  />
                  <strong>{row.symbol}</strong>
                  {row.verified && (
                    <ShieldCheck
                      size={12}
                      className="wt-pos"
                      aria-label={t("Verified")}
                    />
                  )}
                </span>
                <span className="trd-market-row-metrics mono">
                  <span>
                    {(row.priceUsd ?? 0) > 0
                      ? `$${formatMarketPrice(row.priceUsd!)}`
                      : "—"}
                  </span>
                  <span
                    className={
                      typeof chg === "number"
                        ? chg >= 0
                          ? "wt-pos"
                          : "wt-neg"
                        : "subtle"
                    }
                  >
                    {typeof chg === "number"
                      ? `${chg >= 0 ? "+" : ""}${chg.toFixed(1)}%`
                      : "—"}
                  </span>
                  <span className="subtle">
                    {(row.marketCapUsd ?? 0) > 0
                      ? formatCompactMarketCap(row.marketCapUsd!)
                      : (row.liquidityUsd ?? 0) > 0
                        ? formatCompactMarketCap(row.liquidityUsd!)
                        : "—"}
                  </span>
                </span>
              </button>
            );
          })}
          {!searchingSol &&
            solRows.length === 0 &&
            !BASE58_MINT_RE.test(query.trim()) && (
              <div className="trd-market-picker-empty">
                <span className="subtle">{t("None")}</span>
              </div>
            )}
        </div>
      )}

      {draftVenue === "custom" && customFeeds.length > 0 && (
        <div className="trd-market-picker-list">
          {customFeeds.map((cf) => (
            <button
              key={`${cf.symbol}:${cf.interval}`}
              type="button"
              className="trd-market-row"
              onClick={() => {
                onSelect({
                  venue: "custom",
                  symbol: cf.symbol,
                  label: cf.symbol,
                });
                onClose();
              }}
            >
              <span className="trd-market-row-main">
                <strong>{cf.symbol}</strong>
                <span className="trd-market-badge">{cf.interval}</span>
              </span>
              <span className="subtle mono">{cf.barCount}</span>
            </button>
          ))}
        </div>
      )}

      {isReferenceOnlyVenue(draftVenue) && (
        <div
          className="trd-market-picker-list"
          role="listbox"
          aria-label={venueDisplayName(draftVenue)}
        >
          {(REFERENCE_SYMBOL_PRESETS[draftVenue] ?? [])
            .filter((preset) => {
              const ql = query.trim().toLowerCase();
              if (!ql) return true;
              return (
                preset.symbol.toLowerCase().includes(ql) ||
                preset.label.toLowerCase().includes(ql) ||
                (preset.subtitle?.toLowerCase().includes(ql) ?? false)
              );
            })
            .map((preset) => {
              const selected =
                normActiveVenue === draftVenue &&
                activeSymbol.toUpperCase() === preset.symbol.toUpperCase();
              return (
                <button
                  key={`${draftVenue}:${preset.symbol}`}
                  type="button"
                  role="option"
                  aria-selected={selected}
                  className={`trd-market-row ${selected ? "is-selected" : ""}`}
                  data-symbol={preset.symbol}
                  onClick={() => {
                    onSelect({
                      venue: draftVenue,
                      symbol: preset.symbol,
                      label: preset.label,
                    });
                    onClose();
                  }}
                >
                  <span className="trd-market-row-main">
                    <strong>{preset.label}</strong>
                    <span className="trd-market-badge">{t("Read-only")}</span>
                  </span>
                  <span className="trd-market-row-metrics mono">
                    <span className="subtle">
                      {preset.subtitle || preset.symbol}
                    </span>
                  </span>
                </button>
              );
            })}
        </div>
      )}
    </form>
  );
}
