import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useCore } from "../../core";
import {
  ArrowLeftRight,
  Check,
  ChevronDown,
  Copy,
  ExternalLink,
  RefreshCw,
  Search,
  Shield,
  ShieldCheck,
} from "../../icons";
import { useUI } from "../../ui-preferences";
import {
  BASE58_MINT_RE,
  SOLANA_COMMON_TOKENS,
  lookupSolanaTokenMeta,
  searchSolanaTokens,
  type JupiterSwapQuoteRequest,
  type JupiterSwapQuoteResponse,
  type SolanaTokenMeta,
  type WalletBalanceResult,
} from "../../wallets";
import { TokenAvatar } from "./TokenAvatar";
import {
  formatCompactUsd,
  formatReadableAmount,
  formatUsdValue,
  shortAddress,
  solscanTokenUrl,
} from "./wallet-helpers";

const SOL_MINT = "So11111111111111111111111111111111111111112";
const USDC_MINT = "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v";

export interface SwapTokenChoice {
  mint: string;
  symbol: string;
  name: string;
  decimals: number;
  logoUri?: string;
  tokenProgram?: string;
  balanceHuman?: string;
  balanceNumeric?: number;
  priceUsd?: number;
  change24hPct?: number | null;
  liquidityUsd?: number;
  marketCapUsd?: number;
  valueUsd?: number;
  verified?: boolean | null;
  organicScore?: number | null;
  organicLabel?: string;
  mintAuthorityDisabled?: boolean | null;
  freezeAuthorityDisabled?: boolean | null;
  isSus?: boolean;
}

function defaultChoices(): SwapTokenChoice[] {
  return SOLANA_COMMON_TOKENS.map((t) => ({
    mint: t.mint,
    symbol: t.symbol,
    name: t.symbol === "SOL" ? "Solana" : t.symbol,
    decimals: t.decimals,
    logoUri: t.mint === SOL_MINT ? "/wen/sol-icon.svg" : undefined,
    tokenProgram: t.mint === SOL_MINT ? "native" : "spl",
    verified: true,
  }));
}

function trimDecimalString(val: number, maxDecimals: number): string {
  if (!Number.isFinite(val) || val <= 0) return "";
  const fixed = val.toFixed(Math.min(maxDecimals, 6));
  return fixed.replace(/\.?0+$/, "");
}

export function SolanaTokenPicker({
  label,
  selected,
  heldChoices,
  onSelect,
  walletId,
}: {
  label: string;
  selected: SwapTokenChoice;
  heldChoices: SwapTokenChoice[];
  onSelect: (tok: SwapTokenChoice) => void;
  walletId?: string;
}) {
  const { t } = useUI();
  const core = useCore();
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const [remoteResults, setRemoteResults] = useState<SwapTokenChoice[]>([]);
  const [searching, setSearching] = useState(false);
  const wrapRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    if (!open) return;
    const onDown = (e: Event) => {
      if (!wrapRef.current?.contains(e.target as Node)) setOpen(false);
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setOpen(false);
    };
    document.addEventListener("pointerdown", onDown);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("pointerdown", onDown);
      document.removeEventListener("keydown", onKey);
    };
  }, [open]);

  useEffect(() => {
    if (!open || core.mode !== "ready") return;
    const q = query.trim();
    let cancelled = false;
    const timer = window.setTimeout(
      async () => {
        setSearching(true);
        try {
          if (BASE58_MINT_RE.test(q)) {
            const metaRes = await lookupSolanaTokenMeta(core, [q], walletId);
            const m: SolanaTokenMeta | undefined = metaRes.tokens?.[q];
            if (!cancelled) {
              if (m) {
                setRemoteResults([
                  {
                    mint: m.mint,
                    symbol: m.symbol,
                    name: m.name,
                    decimals: m.decimals,
                    logoUri: m.logoUri,
                    tokenProgram: m.tokenProgram,
                    priceUsd: m.priceUsd,
                    change24hPct: m.change24hPct,
                    liquidityUsd: m.liquidityUsd,
                    marketCapUsd: m.marketCapUsd,
                    verified: m.verified,
                    organicScore: m.organicScore,
                    organicLabel: m.organicLabel,
                    mintAuthorityDisabled: m.mintAuthorityDisabled,
                    freezeAuthorityDisabled: m.freezeAuthorityDisabled,
                    isSus: m.isSus,
                  },
                ]);
              } else {
                setRemoteResults([
                  {
                    mint: q,
                    symbol: q.slice(0, 6),
                    name: t("Custom Solana token"),
                    decimals: 6,
                  },
                ]);
              }
            }
            return;
          }
          const res = await searchSolanaTokens(core, q, 24);
          if (!cancelled) {
            setRemoteResults(
              (res.tokens ?? []).map((m) => ({
                mint: m.mint,
                symbol: m.symbol,
                name: m.name,
                decimals: m.decimals,
                logoUri: m.logoUri,
                tokenProgram: m.tokenProgram,
                priceUsd: m.priceUsd,
                change24hPct: m.change24hPct,
                liquidityUsd: m.liquidityUsd,
                marketCapUsd: m.marketCapUsd,
                verified: m.verified,
                organicScore: m.organicScore,
                organicLabel: m.organicLabel,
                mintAuthorityDisabled: m.mintAuthorityDisabled,
                freezeAuthorityDisabled: m.freezeAuthorityDisabled,
                isSus: m.isSus,
              })),
            );
          }
        } catch {
          if (!cancelled) setRemoteResults([]);
        } finally {
          if (!cancelled) setSearching(false);
        }
      },
      q ? 220 : 0,
    );
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [open, query, core.mode, core.request, walletId, t]);

  const mergedOptions = useMemo(() => {
    const byMint = new Map<string, SwapTokenChoice>();
    for (const h of heldChoices) byMint.set(h.mint, h);
    for (const r of remoteResults) {
      const existing = byMint.get(r.mint);
      if (existing) {
        byMint.set(r.mint, {
          ...r,
          ...existing,
          logoUri: existing.logoUri || r.logoUri,
          priceUsd: existing.priceUsd || r.priceUsd,
          verified: existing.verified ?? r.verified,
          organicScore: existing.organicScore ?? r.organicScore,
          freezeAuthorityDisabled:
            existing.freezeAuthorityDisabled ?? r.freezeAuthorityDisabled,
          isSus: existing.isSus || r.isSus,
        });
      } else {
        byMint.set(r.mint, r);
      }
    }
    for (const d of defaultChoices()) {
      if (!byMint.has(d.mint)) byMint.set(d.mint, d);
    }
    const q = query.trim().toLowerCase();
    const heldMints = new Set(heldChoices.map((h) => h.mint));
    const list = Array.from(byMint.values());
    const filtered = !q
      ? (() => {
          const seenSymbol = new Set<string>();
          return list.filter((x) => {
            if (heldMints.has(x.mint)) {
              seenSymbol.add(x.symbol.toLowerCase());
              return true;
            }
            const symKey = x.symbol.toLowerCase();
            if (seenSymbol.has(symKey)) return false;
            seenSymbol.add(symKey);
            return true;
          });
        })()
      : list.filter(
          (x) =>
            x.symbol.toLowerCase().includes(q) ||
            x.name.toLowerCase().includes(q) ||
            x.mint.toLowerCase().includes(q),
        );
    return filtered;
  }, [heldChoices, remoteResults, query]);

  return (
    <div className="wt-asset-select-wrap" ref={wrapRef}>
      <button
        type="button"
        className="wt-swap-tok-pill"
        aria-label={label}
        aria-expanded={open}
        onClick={() => setOpen((v) => !v)}
      >
        <TokenAvatar
          mint={selected.mint}
          symbol={selected.symbol}
          logoUri={selected.logoUri}
          size={20}
        />
        <span className="wt-swap-tok-sym">{selected.symbol}</span>
        {selected.tokenProgram === "token-2022" && (
          <span className="wt-tok-tag">T22</span>
        )}
        <ChevronDown size={13} aria-hidden="true" />
      </button>
      {open && (
        <div className="wt-asset-dropdown wt-swap-tok-menu">
          <div className="wt-asset-search">
            <Search size={13} aria-hidden="true" />
            <input
              type="text"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder={t("Search token or paste mint")}
              autoFocus
            />
            <button
              type="button"
              className={`trade-mini-btn${query.toLowerCase() === "xstock" ? " is-selected" : ""}`}
              onClick={() =>
                setQuery(query.toLowerCase() === "xstock" ? "" : "xStock")
              }
            >
              {t("RWAs")}
            </button>
          </div>
          <div className="wt-asset-list">
            {mergedOptions.slice(0, 30).map((tok) => (
              <button
                key={tok.mint}
                type="button"
                className={`wt-asset-option${tok.mint === selected.mint ? " is-selected" : ""}`}
                onClick={() => {
                  onSelect(tok);
                  setOpen(false);
                  setQuery("");
                }}
              >
                <div className="wt-tok-left">
                  <TokenAvatar
                    mint={tok.mint}
                    symbol={tok.symbol}
                    logoUri={tok.logoUri}
                    size={20}
                  />
                  <div className="wt-tok-meta">
                    <div className="wt-tok-title">
                      <strong>{tok.symbol}</strong>
                      {tok.verified ? (
                        <ShieldCheck
                          size={12}
                          className="wt-tok-verified"
                          aria-label={t("Verified token")}
                          data-tooltip={t("Jupiter Verified")}
                        />
                      ) : tok.isSus ? (
                        <Shield
                          size={12}
                          className="wt-tok-warn"
                          aria-label={t("Flagged token")}
                          data-tooltip={t("Jupiter Shield Warning")}
                        />
                      ) : null}
                      {tok.tokenProgram === "token-2022" && (
                        <span className="wt-tok-tag">T22</span>
                      )}
                      {tok.marketCapUsd && tok.marketCapUsd > 0 ? (
                        <span className="wt-tok-tag f-mono">
                          {`MC ${formatCompactUsd(tok.marketCapUsd)}`}
                        </span>
                      ) : null}
                    </div>
                    <span className="wt-wmeta-note" data-tooltip={tok.mint}>
                      {tok.name
                        ? `${tok.name} · ${shortAddress(tok.mint, 4, 4)}`
                        : shortAddress(tok.mint, 6, 4)}
                    </span>
                  </div>
                </div>
                <div className="wt-tok-val f-mono">
                  {tok.balanceHuman ? (
                    <>
                      <strong>{tok.balanceHuman}</strong>
                      {tok.valueUsd ? (
                        <span className="wt-wmeta-note">
                          {formatUsdValue(tok.valueUsd)}
                        </span>
                      ) : null}
                    </>
                  ) : tok.priceUsd && tok.priceUsd > 0 ? (
                    <span className="wt-wmeta-note">
                      {formatUsdValue(tok.priceUsd)}
                      {tok.liquidityUsd && tok.liquidityUsd > 0
                        ? ` · Liq ${formatCompactUsd(tok.liquidityUsd)}`
                        : ""}
                    </span>
                  ) : null}
                </div>
              </button>
            ))}
            {searching && (
              <div className="wt-wempty-inline">{t("Searching tokens...")}</div>
            )}
            {!searching && mergedOptions.length === 0 && (
              <div className="wt-wempty-inline">{t("No tokens found")}</div>
            )}
          </div>
        </div>
      )}
    </div>
  );
}

export function SolanaSwapComposer({
  walletId,
  cluster,
  balance,
  minReserveLamports,
  initialInputMint,
  initialOutputMint,
  busy = false,
  compact = false,
  submitLabel,
  onOutputMintChange,
  onFetchQuote,
  onSubmitSwap,
}: {
  walletId: string;
  cluster?: string;
  balance?: WalletBalanceResult | null;
  minReserveLamports?: string;
  initialInputMint?: string;
  initialOutputMint?: string;
  busy?: boolean;
  compact?: boolean;
  submitLabel?: string;
  onOutputMintChange?: (mint: string, symbol?: string) => void;
  onFetchQuote: (
    req: JupiterSwapQuoteRequest,
  ) => Promise<JupiterSwapQuoteResponse | null>;
  onSubmitSwap: (req: JupiterSwapQuoteRequest) => Promise<void> | void;
}) {
  const { t } = useUI();
  const core = useCore();
  const [copiedMint, setCopiedMint] = useState("");

  function copyMintAddr(mint: string) {
    void navigator.clipboard?.writeText(mint).catch(() => {});
    setCopiedMint(mint);
    window.setTimeout(() => {
      setCopiedMint((prev) => (prev === mint ? "" : prev));
    }, 1500);
  }

  const heldChoices = useMemo<SwapTokenChoice[]>(() => {
    const out: SwapTokenChoice[] = [];
    if (balance) {
      const solNum = Number(balance.sol || "0");
      out.push({
        mint: SOL_MINT,
        symbol: "SOL",
        name: "Solana",
        decimals: 9,
        logoUri: "/wen/sol-icon.svg",
        tokenProgram: "native",
        balanceHuman: balance.sol || "0",
        balanceNumeric: Number.isFinite(solNum) ? solNum : 0,
        priceUsd: balance.solPriceUsd,
        valueUsd: balance.solValueUsd,
        verified: true,
      });
      for (const tok of balance.tokens ?? []) {
        const num = Number(tok.amountHuman || "0");
        out.push({
          mint: tok.mint,
          symbol: tok.symbol || tok.mint.slice(0, 6),
          name: tok.name || tok.symbol || tok.mint.slice(0, 6),
          decimals: tok.decimals || 6,
          logoUri: tok.logoUri,
          tokenProgram: tok.tokenProgram || "spl",
          balanceHuman: tok.amountHuman,
          balanceNumeric: Number.isFinite(num) ? num : 0,
          priceUsd: tok.priceUsd,
          valueUsd: tok.valueUsd,
          verified: tok.verified,
          organicScore: tok.organicScore,
          freezeAuthorityDisabled: tok.freezeAuthorityDisabled,
        });
      }
    }
    return out;
  }, [balance]);

  const resolveInitial = useCallback(
    (mint: string, fallbackMint: string): SwapTokenChoice => {
      const target = mint || fallbackMint;
      return (
        heldChoices.find((x) => x.mint === target) ??
        defaultChoices().find((x) => x.mint === target) ?? {
          mint: target,
          symbol: target.slice(0, 6),
          name: target.slice(0, 6),
          decimals: 6,
        }
      );
    },
    [heldChoices],
  );

  const [payToken, setPayToken] = useState<SwapTokenChoice>(() =>
    resolveInitial(initialInputMint || SOL_MINT, SOL_MINT),
  );
  const [receiveToken, setReceiveToken] = useState<SwapTokenChoice>(() =>
    resolveInitial(initialOutputMint || USDC_MINT, USDC_MINT),
  );
  const metaFetchedRef = useRef<Set<string>>(new Set());

  const coreMode = core.mode;
  const coreRequest = core.request;
  useEffect(() => {
    if (coreMode !== "ready" || !receiveToken.mint) return;
    if (
      (receiveToken.marketCapUsd && receiveToken.marketCapUsd > 0) ||
      metaFetchedRef.current.has(receiveToken.mint)
    ) {
      return;
    }
    metaFetchedRef.current.add(receiveToken.mint);
    let cancelled = false;
    void lookupSolanaTokenMeta(
      { request: coreRequest },
      [receiveToken.mint],
      walletId,
    )
      .then((res) => {
        const m = res.tokens?.[receiveToken.mint];
        if (!m || cancelled) return;
        setReceiveToken((cur) =>
          cur.mint !== m.mint
            ? cur
            : {
                ...cur,
                verified: m.verified ?? cur.verified,
                organicScore: m.organicScore ?? cur.organicScore,
                organicLabel: m.organicLabel || cur.organicLabel,
                liquidityUsd: m.liquidityUsd ?? cur.liquidityUsd,
                marketCapUsd: m.marketCapUsd ?? cur.marketCapUsd,
                change24hPct: m.change24hPct ?? cur.change24hPct,
                mintAuthorityDisabled:
                  m.mintAuthorityDisabled ?? cur.mintAuthorityDisabled,
                freezeAuthorityDisabled:
                  m.freezeAuthorityDisabled ?? cur.freezeAuthorityDisabled,
                isSus: cur.isSus || m.isSus,
              },
        );
      })
      .catch(() => {
        // optional enrichment
      });
    return () => {
      cancelled = true;
    };
  }, [
    coreMode,
    coreRequest,
    receiveToken.mint,
    receiveToken.marketCapUsd,
    walletId,
  ]);
  const [amount, setAmount] = useState("0.1");
  const [slippageBps, setSlippageBps] = useState(50);
  const [mevProtectMode, setMevProtectMode] = useState<
    "standard" | "jito_turbo" | "helius_sender"
  >("standard");
  const [quote, setQuote] = useState<JupiterSwapQuoteResponse | null>(null);
  const [quoting, setQuoting] = useState(false);
  const [quoteError, setQuoteError] = useState("");
  const quoteSeqRef = useRef(0);

  // Keep held balances & prices fresh on selected tokens.
  useEffect(() => {
    const updatedPay = heldChoices.find((x) => x.mint === payToken.mint);
    if (updatedPay) setPayToken((prev) => ({ ...prev, ...updatedPay }));
    const updatedRec = heldChoices.find((x) => x.mint === receiveToken.mint);
    if (updatedRec) setReceiveToken((prev) => ({ ...prev, ...updatedRec }));
  }, [heldChoices, payToken.mint, receiveToken.mint]);

  useEffect(() => {
    if (initialInputMint && initialInputMint !== payToken.mint) {
      setPayToken(resolveInitial(initialInputMint, SOL_MINT));
    }
  }, [initialInputMint]);

  useEffect(() => {
    if (initialOutputMint && initialOutputMint !== receiveToken.mint) {
      setReceiveToken(resolveInitial(initialOutputMint, USDC_MINT));
    }
  }, [initialOutputMint]);

  const onFetchQuoteRef = useRef(onFetchQuote);
  onFetchQuoteRef.current = onFetchQuote;
  const tRef = useRef(t);
  tRef.current = t;

  const runQuote = useCallback(
    async (amtStr: string) => {
      const num = Number(amtStr);
      if (
        !walletId ||
        !payToken.mint ||
        !receiveToken.mint ||
        payToken.mint === receiveToken.mint ||
        !Number.isFinite(num) ||
        num <= 0
      ) {
        setQuote(null);
        setQuoteError("");
        return;
      }
      const seq = ++quoteSeqRef.current;
      setQuoting(true);
      setQuoteError("");
      try {
        const res = await onFetchQuoteRef.current({
          walletId,
          inputMint: payToken.mint,
          outputMint: receiveToken.mint,
          amountHuman: amtStr.trim(),
          inputDecimals: payToken.decimals,
          outputDecimals: receiveToken.decimals,
          slippageBps,
          mevProtectMode,
          prepareReview: false,
        });
        if (seq === quoteSeqRef.current) {
          setQuote(res);
          if (res) {
            setReceiveToken((prev) =>
              prev.mint === res.outputMint
                ? {
                    ...prev,
                    symbol: res.outputSymbol || prev.symbol,
                    name: res.outputName || prev.name,
                    logoUri: res.outputLogoUri || prev.logoUri,
                    priceUsd: res.outputPriceUsd || prev.priceUsd,
                    verified: res.outputVerified ?? prev.verified,
                    organicScore: res.outputOrganicScore ?? prev.organicScore,
                    isSus: res.outputIsSus || prev.isSus,
                  }
                : prev,
            );
          }
        }
      } catch (err) {
        if (seq === quoteSeqRef.current) {
          setQuote(null);
          setQuoteError(
            err instanceof Error
              ? err.message
              : tRef.current("Could not fetch quote"),
          );
        }
      } finally {
        if (seq === quoteSeqRef.current) setQuoting(false);
      }
    },
    [
      walletId,
      payToken.mint,
      payToken.decimals,
      receiveToken.mint,
      receiveToken.decimals,
      slippageBps,
      mevProtectMode,
    ],
  );

  // 400ms debounced auto-quote (skip while hidden; re-quote on tab return).
  useEffect(() => {
    if (typeof document !== "undefined" && document.hidden) return;
    const timer = window.setTimeout(() => {
      void runQuote(amount);
    }, 400);
    return () => window.clearTimeout(timer);
  }, [amount, runQuote]);

  useEffect(() => {
    const onVis = () => {
      if (!document.hidden && amount.trim()) {
        void runQuote(amount);
      }
    };
    document.addEventListener("visibilitychange", onVis);
    return () => document.removeEventListener("visibilitychange", onVis);
  }, [amount, runQuote]);

  function applyPercent(pct: number) {
    const bal = payToken.balanceNumeric ?? 0;
    if (bal <= 0) return;
    let maxAvail = bal;
    if (payToken.mint === SOL_MINT) {
      const policyFloorSol = Number(minReserveLamports || "0") / 1e9;
      const reserve = Math.max(0.002, policyFloorSol);
      maxAvail = Math.max(0, bal - reserve);
    }
    const target = pct === 100 ? maxAvail : (maxAvail * pct) / 100;
    setAmount(trimDecimalString(target, payToken.decimals));
  }

  function flipPair() {
    const prevPay = payToken;
    const prevRec = receiveToken;
    setPayToken(prevRec);
    setReceiveToken(prevPay);
    setQuote(null);
    if (prevPay.mint !== USDC_MINT) {
      onOutputMintChange?.(prevPay.mint, prevPay.symbol);
    }
  }

  const impactNum = Number(quote?.priceImpactPct || "0");
  const highImpact = Number.isFinite(impactNum) && impactNum >= 1;
  const hasShieldWarn = Boolean(quote?.outputIsSus || receiveToken.isSus);

  const payUsd =
    quote?.inputValueUsd && quote.inputValueUsd > 0
      ? quote.inputValueUsd
      : payToken.priceUsd && Number(amount) > 0
        ? payToken.priceUsd * Number(amount)
        : 0;

  return (
    <div
      className={`wt-swap-composer${compact ? " is-compact" : ""}`}
      data-testid="solana-swap-composer"
    >
      {/* Pay box */}
      <div className="wt-swap-box">
        <div className="wt-swap-box-head">
          <div className="wt-tok-mint-row">
            <span className="wt-field-label">{t("Pay")}</span>
            <button
              type="button"
              className="wt-tok-mint-btn"
              data-tooltip={payToken.mint}
              onClick={() => copyMintAddr(payToken.mint)}
            >
              <span>{shortAddress(payToken.mint, 4, 4)}</span>
              {copiedMint === payToken.mint ? (
                <Check size={10} aria-hidden="true" />
              ) : (
                <Copy size={10} aria-hidden="true" />
              )}
            </button>
            <a
              className="wt-tok-ext-link"
              href={solscanTokenUrl(payToken.mint, cluster)}
              target="_blank"
              rel="noopener noreferrer"
              data-tooltip={t("View on Solscan")}
              aria-label={t("View on Solscan")}
            >
              <ExternalLink size={10} aria-hidden="true" />
            </a>
          </div>
          {payToken.balanceHuman && (
            <span
              className="wt-wmeta-note f-mono"
              data-tooltip={`${payToken.balanceHuman} ${payToken.symbol}`}
              data-tooltip-align="right"
            >
              {`${t("Balance")}: ${formatReadableAmount(payToken.balanceHuman)} ${payToken.symbol}`}
            </span>
          )}
        </div>
        <div className="wt-swap-box-row">
          <SolanaTokenPicker
            label={t("Pay token")}
            selected={payToken}
            heldChoices={heldChoices}
            walletId={walletId}
            onSelect={(tok) => {
              if (tok.mint === receiveToken.mint) {
                flipPair();
                return;
              }
              setPayToken(tok);
              setQuote(null);
            }}
          />
          <input
            aria-label={t("Pay amount")}
            type="text"
            inputMode="decimal"
            className="wt-swap-num-input f-mono"
            placeholder="0.00"
            value={amount}
            onChange={(e) => setAmount(e.target.value)}
          />
        </div>
        <div className="wt-swap-box-foot">
          <div className="wt-preset-chips">
            {[25, 50, 75, 100].map((pct) => (
              <button
                key={pct}
                type="button"
                disabled={!payToken.balanceNumeric}
                onClick={() => applyPercent(pct)}
              >
                {pct === 100 ? t("Max") : `${pct}%`}
              </button>
            ))}
          </div>
          {payUsd > 0 && (
            <span className="wt-wmeta-note f-mono">
              {`≈ ${formatUsdValue(payUsd)}`}
            </span>
          )}
        </div>
      </div>

      {/* Flip button */}
      <div className="wt-swap-flip-row">
        <button
          type="button"
          className="icon-button wt-swap-flip-btn"
          aria-label={t("Flip tokens")}
          data-tooltip={t("Flip tokens")}
          onClick={flipPair}
        >
          <ArrowLeftRight size={13} aria-hidden="true" />
        </button>
      </div>

      {/* Receive box */}
      <div className="wt-swap-box">
        <div className="wt-swap-box-head">
          <div className="wt-tok-mint-row">
            <span className="wt-field-label">{t("Receive")}</span>
            <button
              type="button"
              className="wt-tok-mint-btn"
              data-tooltip={receiveToken.mint}
              onClick={() => copyMintAddr(receiveToken.mint)}
            >
              <span>{shortAddress(receiveToken.mint, 4, 4)}</span>
              {copiedMint === receiveToken.mint ? (
                <Check size={10} aria-hidden="true" />
              ) : (
                <Copy size={10} aria-hidden="true" />
              )}
            </button>
            <a
              className="wt-tok-ext-link"
              href={solscanTokenUrl(receiveToken.mint, cluster)}
              target="_blank"
              rel="noopener noreferrer"
              data-tooltip={t("View on Solscan")}
              aria-label={t("View on Solscan")}
            >
              <ExternalLink size={10} aria-hidden="true" />
            </a>
          </div>
          <div className="wt-swap-slip-group">
            {[10, 50, 100].map((bps) => (
              <button
                key={bps}
                type="button"
                className={`trade-mini-btn${slippageBps === bps ? " is-selected" : ""}`}
                aria-pressed={slippageBps === bps}
                onClick={() => setSlippageBps(bps)}
              >
                {`${bps / 100}%`}
              </button>
            ))}
            <button
              type="button"
              className="icon-button"
              aria-label={t("Refresh quote")}
              data-tooltip={t("Refresh quote")}
              data-tooltip-align="right"
              disabled={quoting}
              onClick={() => void runQuote(amount)}
            >
              <RefreshCw
                size={12}
                className={quoting ? "is-spinning" : ""}
                aria-hidden="true"
              />
            </button>
          </div>
        </div>
        <div className="wt-swap-box-row">
          <SolanaTokenPicker
            label={t("Receive token")}
            selected={receiveToken}
            heldChoices={heldChoices}
            walletId={walletId}
            onSelect={(tok) => {
              if (tok.mint === payToken.mint) {
                flipPair();
                return;
              }
              setReceiveToken(tok);
              setQuote(null);
              onOutputMintChange?.(tok.mint, tok.symbol);
            }}
          />
          <div className="wt-swap-out-val f-mono">
            {quoting ? "…" : quote ? quote.outAmountHuman : "0.00"}
          </div>
        </div>
        {quote?.outputValueUsd && quote.outputValueUsd > 0 ? (
          <div className="wt-swap-box-foot">
            <span />
            <span className="wt-wmeta-note f-mono">
              {`≈ ${formatUsdValue(quote.outputValueUsd)}`}
            </span>
          </div>
        ) : null}
      </div>

      {/* Warnings */}
      {hasShieldWarn && (
        <div className="wt-swap-warn" role="status">
          <Shield size={13} aria-hidden="true" />
          <span>{t("Flagged by Jupiter Shield safety check")}</span>
        </div>
      )}

      {quoteError && (
        <div className="wt-notice-err" role="alert">
          {quoteError}
        </div>
      )}

      {/* Quote details & selected token mint line above MEV protection */}
      <div className="wt-kv-rows">
        {quote && (
          <>
            <div>
              <span>{t("Minimum received")}</span>
              <strong className="f-mono">
                {`${quote.minOutAmountHuman} ${quote.outputSymbol}`}
              </strong>
            </div>
            {highImpact && (
              <div>
                <span>{t("Price impact")}</span>
                <strong className="f-mono wt-neg">
                  {`${quote.priceImpactPct}%`}
                </strong>
              </div>
            )}
            {quote.platformFeeBps && quote.platformFeeBps > 0 ? (
              <div>
                <span>{t("Fased fee")}</span>
                <strong className="f-mono">
                  {`${(quote.platformFeeBps / 100).toFixed(2)}%${quote.platformFeeHuman && quote.platformFeeSymbol ? ` (${quote.platformFeeHuman} ${quote.platformFeeSymbol})` : ""}`}
                </strong>
              </div>
            ) : null}
            {quote.routeHops.length > 0 && (
              <div>
                <span>{t("Route")}</span>
                <strong className="f-mono">
                  {quote.routeHops.join(" → ")}
                </strong>
              </div>
            )}
          </>
        )}
        <div>
          <span>{t("Token status")}</span>
          <span className="wt-addr-actions-inline f-mono">
            {receiveToken.verified ? (
              <span className="wt-tok-status-ok">
                <ShieldCheck size={11} aria-hidden="true" />
                <span>{t("Verified")}</span>
              </span>
            ) : (
              <span className="wt-wmeta-note">{t("Unverified")}</span>
            )}
            {receiveToken.organicLabel && (
              <span className="f-pill">{`Org: ${receiveToken.organicLabel}`}</span>
            )}
            {receiveToken.liquidityUsd && receiveToken.liquidityUsd > 0 ? (
              <span>{`Liq ${formatCompactUsd(receiveToken.liquidityUsd)}`}</span>
            ) : null}
            {receiveToken.marketCapUsd && receiveToken.marketCapUsd > 0 ? (
              <span>{`MCap ${formatCompactUsd(receiveToken.marketCapUsd)}`}</span>
            ) : null}
            {receiveToken.freezeAuthorityDisabled === false && (
              <span className="wt-neg">{t("Freezable")}</span>
            )}
          </span>
        </div>
        <div>
          <span>{t("Token mint")}</span>
          <span className="wt-addr-actions-inline">
            <button
              type="button"
              className="wt-tok-mint-btn"
              data-tooltip={receiveToken.mint}
              onClick={() => copyMintAddr(receiveToken.mint)}
            >
              <strong className="f-mono">
                {shortAddress(receiveToken.mint, 6, 6)}
              </strong>
              {copiedMint === receiveToken.mint ? (
                <Check size={10} aria-hidden="true" />
              ) : (
                <Copy size={10} aria-hidden="true" />
              )}
            </button>
            <a
              className="wt-tok-ext-link"
              href={solscanTokenUrl(receiveToken.mint, cluster)}
              target="_blank"
              rel="noopener noreferrer"
              data-tooltip={t("View on Solscan")}
              aria-label={t("View on Solscan")}
            >
              <ExternalLink size={10} aria-hidden="true" />
            </a>
          </span>
        </div>
      </div>

      <div className="wt-swap-mev-row">
        <span className="wt-field-label">{t("MEV protection")}</span>
        <div className="wt-swap-slip-group">
          {(
            [
              { id: "standard", label: "Standard" },
              { id: "helius_sender", label: "Helius" },
            ] as const
          ).map((m) => (
            <button
              key={m.id}
              type="button"
              className={`trade-mini-btn${mevProtectMode === m.id ? " is-selected" : ""}`}
              aria-pressed={mevProtectMode === m.id}
              onClick={() => setMevProtectMode(m.id)}
            >
              {m.label}
            </button>
          ))}
        </div>
      </div>

      <button
        type="button"
        className="wt-btn-rose"
        disabled={
          busy ||
          quoting ||
          !amount.trim() ||
          Number(amount) <= 0 ||
          payToken.mint === receiveToken.mint
        }
        onClick={() =>
          void onSubmitSwap({
            walletId,
            inputMint: payToken.mint,
            outputMint: receiveToken.mint,
            amountHuman: amount.trim(),
            inputDecimals: payToken.decimals,
            outputDecimals: receiveToken.decimals,
            slippageBps,
            mevProtectMode,
            prepareReview: true,
          })
        }
      >
        {submitLabel ||
          `${t("Swap")} ${payToken.symbol} → ${receiveToken.symbol}`}
      </button>
    </div>
  );
}
