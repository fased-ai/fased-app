import { useCallback, useEffect, useMemo, useState } from "react";
import {
  ArrowLeftRight,
  ChevronDown,
  Shield,
  SlidersHorizontal,
} from "../../icons";
import { useUI } from "../../ui-preferences";
import { SOLANA_COMMON_TOKENS, type WalletBalanceResult } from "../../wallets";
import type {
  CreateSolanaTriggerRequest,
  SolanaTriggerEngine,
  SolanaTriggerKind,
} from "../../trade-engine";
import {
  SolanaTokenPicker,
  type SwapTokenChoice,
} from "../wallets/SolanaSwapComposer";

const SOL_MINT = "So11111111111111111111111111111111111111112";
const USDC_MINT = "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v";
const USDT_MINT = "Es9vMFrzaCERmJfrF4H2FYD4KCoNkY11McCe8BenwNYB";

function isStableMint(mint: string): boolean {
  return mint === USDC_MINT || mint === USDT_MINT;
}

function isQuoteMint(mint: string): boolean {
  return mint === SOL_MINT || isStableMint(mint);
}

function resolveSolanaTrackMint(inputMint: string, outputMint: string): string {
  const inQuote = isQuoteMint(inputMint);
  const outQuote = isQuoteMint(outputMint);
  if (inQuote && !outQuote) return outputMint;
  if (!inQuote && outQuote) return inputMint;
  if (inputMint === SOL_MINT || outputMint === SOL_MINT) return SOL_MINT;
  return outputMint;
}

function trimSolanaDecimal(val: number, maxDecimals: number): string {
  if (!Number.isFinite(val) || val <= 0) return "";
  return val.toFixed(Math.min(maxDecimals, 6)).replace(/\.?0+$/, "");
}

export function SolanaTriggersComposer({
  walletId,
  mode,
  balance,
  minReserveLamports,
  maxSlippageBps,
  initialInputMint,
  initialOutputMint,
  busy = false,
  onCreateTrigger,
}: {
  walletId: string;
  mode:
    | "limit"
    | "ladder"
    | "trailing_stop"
    | "oco"
    | "dca"
    | "twap"
    | "grid"
    | "ratio_gate"
    | "ejector";
  balance?: WalletBalanceResult | null;
  minReserveLamports?: string;
  maxSlippageBps?: number;
  initialInputMint?: string;
  initialOutputMint?: string;
  busy?: boolean;
  onCreateTrigger: (req: CreateSolanaTriggerRequest) => Promise<void> | void;
}) {
  const { t } = useUI();

  const heldChoices = useMemo<SwapTokenChoice[]>(() => {
    const out: SwapTokenChoice[] = [];
    if (balance) {
      out.push({
        mint: SOL_MINT,
        symbol: "SOL",
        name: "Solana",
        decimals: 9,
        logoUri: "/wen/sol-icon.svg",
        tokenProgram: "native",
        balanceHuman: balance.sol || "0",
        balanceNumeric: Number(balance.sol || "0") || 0,
        priceUsd: balance.solPriceUsd,
        valueUsd: balance.solValueUsd,
        verified: true,
      });
      for (const tok of balance.tokens ?? []) {
        out.push({
          mint: tok.mint,
          symbol: tok.symbol || tok.mint.slice(0, 6),
          name: tok.name || tok.symbol || tok.mint.slice(0, 6),
          decimals: tok.decimals || 6,
          logoUri: tok.logoUri,
          tokenProgram: tok.tokenProgram || "spl",
          balanceHuman: tok.amountHuman,
          balanceNumeric: Number(tok.amountHuman || "0") || 0,
          priceUsd: tok.priceUsd,
          valueUsd: tok.valueUsd,
          verified: tok.verified,
        });
      }
    }
    return out;
  }, [balance]);

  const pickDefault = (mint: string, fallback: string): SwapTokenChoice => {
    const target = mint || fallback;
    const held = heldChoices.find((x) => x.mint === target);
    if (held) return held;
    const common = SOLANA_COMMON_TOKENS.find((x) => x.mint === target);
    if (common) {
      return {
        mint: common.mint,
        symbol: common.symbol,
        name: common.symbol === "SOL" ? "Solana" : common.symbol,
        decimals: common.decimals,
        logoUri: common.mint === SOL_MINT ? "/wen/sol-icon.svg" : undefined,
        verified: true,
      };
    }
    return {
      mint: target,
      symbol: target.slice(0, 6),
      name: target.slice(0, 6),
      decimals: 6,
    };
  };

  const [payToken, setPayToken] = useState<SwapTokenChoice>(() =>
    pickDefault(
      initialInputMint ||
        (mode === "trailing_stop" || mode === "oco" ? SOL_MINT : USDC_MINT),
      USDC_MINT,
    ),
  );
  const [receiveToken, setReceiveToken] = useState<SwapTokenChoice>(() =>
    pickDefault(
      initialOutputMint ||
        (mode === "trailing_stop" || mode === "oco" ? USDC_MINT : SOL_MINT),
      SOL_MINT,
    ),
  );
  const [amount, setAmount] = useState("1");
  const [slippageBps, setSlippageBps] = useState(50);
  const [engine, setEngine] = useState<SolanaTriggerEngine>("local_sovereign");
  const [targetMode, setTargetMode] = useState<"price_usd" | "market_cap_usd">(
    "price_usd",
  );
  const [direction, setDirection] = useState<"below" | "above">("below");
  const [targetValue, setTargetValue] = useState("");
  const [trailPct, setTrailPct] = useState("5");
  const [entryPrice, setEntryPrice] = useState("");
  const [takeProfit, setTakeProfit] = useState("");
  const [stopLoss, setStopLoss] = useState("");
  const [slices, setSlices] = useState("4");
  const [intervalSec, setIntervalSec] = useState("3600");
  const [dcaMinPrice, setDcaMinPrice] = useState("");
  const [dcaMaxPrice, setDcaMaxPrice] = useState("");
  const [jitterPct, setJitterPct] = useState("20");
  const [maxImpactBps, setMaxImpactBps] = useState("100");
  const [customSlippagePct, setCustomSlippagePct] = useState("0.5");
  const [dynamicSlippage, setDynamicSlippage] = useState(false);
  const [mevProtectMode, setMevProtectMode] = useState<
    "standard" | "jito_turbo" | "helius_sender"
  >("standard");
  const [jitoTipSol, setJitoTipSol] = useState("0.0001");
  const [priorityFeeSol, setPriorityFeeSol] = useState("0.00005");
  const [execSettingsOpen, setExecSettingsOpen] = useState(false);
  const [expirySec, setExpirySec] = useState("0");
  const [rung1Price, setRung1Price] = useState("");
  const [rung1Pct, setRung1Pct] = useState("50");
  const [rung2Price, setRung2Price] = useState("");
  const [rung2Pct, setRung2Pct] = useState("50");
  const [moveStopBreakeven, setMoveStopBreakeven] = useState(true);
  const [gridLower, setGridLower] = useState("");
  const [gridUpper, setGridUpper] = useState("");
  const [gridLevels, setGridLevels] = useState("6");
  const [gatePrice, setGatePrice] = useState("95000");
  const [gateDir, setGateDir] = useState<"above" | "below">("above");
  const [liqDropPct, setLiqDropPct] = useState("25");
  const [flashDropPct, setFlashDropPct] = useState("15");
  const [ejectFreeze, setEjectFreeze] = useState(true);
  const [localError, setLocalError] = useState("");

  const flipPair = useCallback(() => {
    setPayToken((prevPay) => {
      setReceiveToken(prevPay);
      return receiveToken;
    });
  }, [receiveToken]);

  useEffect(() => {
    if (initialInputMint && initialInputMint !== payToken.mint) {
      setPayToken(pickDefault(initialInputMint, SOL_MINT));
    }
  }, [initialInputMint]);

  useEffect(() => {
    if (initialOutputMint && initialOutputMint !== receiveToken.mint) {
      setReceiveToken(pickDefault(initialOutputMint, USDC_MINT));
    }
  }, [initialOutputMint]);

  // Auto-align pair direction for sell-side exit orders when switching from a buy pair.
  useEffect(() => {
    if (
      (mode === "trailing_stop" || mode === "oco" || mode === "ejector") &&
      isStableMint(payToken.mint) &&
      !isStableMint(receiveToken.mint)
    ) {
      setPayToken(receiveToken);
      setReceiveToken(payToken);
    }
  }, [mode]);

  // Ensure DCA interval never carries a sub-60s TWAP option value.
  useEffect(() => {
    if (mode === "dca" && Number.parseInt(intervalSec, 10) < 60) {
      setIntervalSec("3600");
    }
  }, [mode, intervalSec]);

  useEffect(() => {
    if (heldChoices.length === 0) return;
    setPayToken((cur) => {
      const fresh = heldChoices.find((x) => x.mint === cur.mint);
      return fresh ? { ...cur, ...fresh } : cur;
    });
    setReceiveToken((cur) => {
      const fresh = heldChoices.find((x) => x.mint === cur.mint);
      return fresh ? { ...cur, ...fresh } : cur;
    });
  }, [heldChoices]);

  const isOnChainEngine =
    (mode === "limit" && engine === "onchain_jupiter_v1") ||
    (mode === "dca" && engine === "onchain_jupiter_recurring");

  function applyPercent(pct: number) {
    const bal = payToken.balanceNumeric ?? 0;
    if (bal <= 0) return;
    let maxAvail = bal;
    if (payToken.mint === SOL_MINT) {
      const policyFloorSol = Number(minReserveLamports || "0") / 1e9;
      const reserve = Math.max(
        0.002,
        Number.isFinite(policyFloorSol) ? policyFloorSol : 0,
      );
      maxAvail = Math.max(0, bal - reserve);
    }
    const target = pct === 100 ? maxAvail : (maxAvail * pct) / 100;
    setAmount(trimSolanaDecimal(target, payToken.decimals));
  }

  const perSlicePreview = useMemo(() => {
    if (mode !== "dca" && mode !== "twap") return "";
    const amt = Number(amount);
    const sl = Number.parseInt(slices, 10);
    if (!Number.isFinite(amt) || amt <= 0 || !Number.isFinite(sl) || sl < 2) {
      return "";
    }
    const each = trimSolanaDecimal(amt / sl, payToken.decimals);
    return each
      ? `~${each} ${payToken.symbol} / ${t("order")} · ${sl} ${t("orders")}`
      : "";
  }, [mode, amount, slices, payToken.decimals, payToken.symbol, t]);

  async function handleCreate() {
    setLocalError("");
    const amtNum = Number(amount);
    if (!Number.isFinite(amtNum) || amtNum <= 0) {
      setLocalError(t("Enter an amount greater than 0"));
      return;
    }
    if (payToken.mint === receiveToken.mint) {
      setLocalError(t("Choose two different tokens"));
      return;
    }
    const kind: SolanaTriggerKind = mode;
    const tipNum = Number(jitoTipSol);
    const prioNum = Number(priorityFeeSol);
    const req: CreateSolanaTriggerRequest = {
      walletId,
      kind,
      engine:
        mode === "limit"
          ? engine === "onchain_jupiter_v1"
            ? "onchain_jupiter_v1"
            : "local_sovereign"
          : mode === "dca" && engine === "onchain_jupiter_recurring"
            ? "onchain_jupiter_recurring"
            : "local_sovereign",
      inputMint: payToken.mint,
      inputDecimals: payToken.decimals,
      outputMint: receiveToken.mint,
      outputDecimals: receiveToken.decimals,
      trackMint: resolveSolanaTrackMint(payToken.mint, receiveToken.mint),
      amountHuman: amount.trim(),
      slippageBps,
      dynamicSlippage,
      mevProtectMode,
      ...(mevProtectMode !== "standard" && Number.isFinite(tipNum) && tipNum > 0
        ? { mevTipLamports: Math.min(5_000_000, Math.round(tipNum * 1e9)) }
        : {}),
      ...(Number.isFinite(prioNum) && prioNum > 0
        ? {
            maxPriorityFeeLamports: Math.min(
              4_950_000,
              Math.round(prioNum * 1e9),
            ),
          }
        : {}),
    };

    if (mode === "limit") {
      const v = Number(targetValue);
      if (!Number.isFinite(v) || v <= 0) {
        setLocalError(t("Enter a valid trigger target"));
        return;
      }
      req.direction = direction;
      req.targetMode =
        engine === "onchain_jupiter_v1" ? "price_usd" : targetMode;
      if (req.targetMode === "market_cap_usd") {
        req.targetMarketCapUsd = v;
      } else {
        req.targetPriceUsd = v;
      }
      if (engine === "onchain_jupiter_v1") {
        const exp = Number.parseInt(expirySec, 10);
        if (Number.isFinite(exp) && exp > 0) {
          req.expiresAt = Math.floor(Date.now() / 1000) + exp;
        }
      }
    } else if (mode === "ladder") {
      const p1 = Number(rung1Price);
      const a1 = Number(rung1Pct);
      const p2 = Number(rung2Price);
      const a2 = Number(rung2Pct);
      if (
        !Number.isFinite(p1) ||
        p1 <= 0 ||
        !Number.isFinite(p2) ||
        p2 <= 0 ||
        !Number.isFinite(a1) ||
        a1 <= 0 ||
        !Number.isFinite(a2) ||
        a2 <= 0 ||
        a1 + a2 > 100
      ) {
        setLocalError(
          t("Enter valid ladder rung prices and % totaling ≤ 100%"),
        );
        return;
      }
      req.direction = direction;
      req.ladderRungs = [
        { targetPriceUsd: p1, allocationPct: a1 },
        { targetPriceUsd: p2, allocationPct: a2 },
      ];
      req.moveStopToBreakeven = moveStopBreakeven;
      const ep = Number(entryPrice);
      const sl = Number(stopLoss);
      if (Number.isFinite(ep) && ep > 0) req.entryPriceUsd = ep;
      if (Number.isFinite(sl) && sl > 0) req.stopLossPriceUsd = sl;
    } else if (mode === "trailing_stop") {
      const pct = Number(trailPct);
      if (!Number.isFinite(pct) || pct < 0.25 || pct > 50) {
        setLocalError(t("Trail percentage must be between 0.25% and 50%"));
        return;
      }
      req.trailBps = Math.round(pct * 100);
    } else if (mode === "oco") {
      const tp = Number(takeProfit);
      const sl = Number(stopLoss);
      const ep = Number(entryPrice);
      if (!Number.isFinite(tp) || tp <= 0 || !Number.isFinite(sl) || sl <= 0) {
        setLocalError(t("Enter both Take Profit and Stop Loss prices"));
        return;
      }
      if (sl >= tp) {
        setLocalError(t("Stop Loss must be below Take Profit"));
        return;
      }
      req.takeProfitPriceUsd = tp;
      req.stopLossPriceUsd = sl;
      if (Number.isFinite(ep) && ep > 0) {
        req.kind = "otoco";
        req.direction = direction;
        req.targetPriceUsd = ep;
      }
    } else if (mode === "dca" || mode === "twap") {
      const sl = Number.parseInt(slices, 10);
      const iv = Number.parseInt(intervalSec, 10);
      const minIv = mode === "twap" ? 15 : 60;
      if (!Number.isFinite(sl) || sl < 2 || sl > 100) {
        setLocalError(t("Slices must be between 2 and 100"));
        return;
      }
      if (!Number.isFinite(iv) || iv < minIv) {
        setLocalError(
          mode === "twap"
            ? t("Interval must be at least 15 seconds")
            : t("Interval must be at least 60 seconds"),
        );
        return;
      }
      req.totalSlices = sl;
      req.intervalSeconds = iv;
      if (mode === "dca") {
        const minP = Number(dcaMinPrice);
        const maxP = Number(dcaMaxPrice);
        if (Number.isFinite(minP) && minP > 0) req.minPriceUsd = minP;
        if (Number.isFinite(maxP) && maxP > 0) {
          if (req.minPriceUsd && maxP <= req.minPriceUsd) {
            setLocalError(t("Max price must exceed Min price"));
            return;
          }
          req.maxPriceUsd = maxP;
        }
      }
      if (mode === "twap") {
        const jit = Math.max(
          0,
          Math.min(40, Number.parseInt(jitterPct, 10) || 0),
        );
        const imp = Math.max(0, Number.parseInt(maxImpactBps, 10) || 0);
        req.jitterPct = jit;
        if (imp > 0) req.maxPriceImpactBps = imp;
      }
    } else if (mode === "grid") {
      const lo = Number(gridLower);
      const hi = Number(gridUpper);
      const lv = Number.parseInt(gridLevels, 10);
      if (!Number.isFinite(lo) || lo <= 0 || !Number.isFinite(hi) || hi <= lo) {
        setLocalError(t("Enter valid lower and upper grid prices"));
        return;
      }
      if (!Number.isFinite(lv) || lv < 3 || lv > 20) {
        setLocalError(t("Grid levels must be between 3 and 20"));
        return;
      }
      req.gridLowerUsd = lo;
      req.gridUpperUsd = hi;
      req.gridLevels = lv;
    } else if (mode === "ratio_gate") {
      const tv = Number(targetValue);
      const gv = Number(gatePrice);
      if (!Number.isFinite(tv) || tv <= 0 || !Number.isFinite(gv) || gv <= 0) {
        setLocalError(t("Enter both token target and BTC gate price"));
        return;
      }
      req.direction = direction;
      req.targetPriceUsd = tv;
      req.gateMint = "BTC";
      req.gateSymbol = "BTC";
      req.gateDirection = gateDir;
      req.gatePriceUsd = gv;
    } else if (mode === "ejector") {
      const ld = Number(liqDropPct);
      const fd = Number(flashDropPct);
      if (ld > 0) req.liquidityDropPct = Math.min(95, ld);
      if (fd > 0) req.flashDropBps = Math.min(9000, Math.round(fd * 100));
      req.ejectOnFreezeAuthority = ejectFreeze;
      req.ejectOnSus = true;
    }

    try {
      await onCreateTrigger(req);
    } catch (err) {
      setLocalError(
        err instanceof Error ? err.message : t("Failed to arm trigger"),
      );
    }
  }

  return (
    <div
      className="wt-swap-composer is-compact"
      data-testid="solana-triggers-composer"
    >
      {mode === "limit" && (
        <div
          className="wt-seg-bar"
          role="group"
          aria-label={t("Trigger engine")}
        >
          <button
            type="button"
            className={engine === "local_sovereign" ? "is-selected" : ""}
            aria-pressed={engine === "local_sovereign"}
            onClick={() => setEngine("local_sovereign")}
          >
            {t("Local Sovereign")}
          </button>
          <button
            type="button"
            className={engine === "onchain_jupiter_v1" ? "is-selected" : ""}
            aria-pressed={engine === "onchain_jupiter_v1"}
            onClick={() => {
              setEngine("onchain_jupiter_v1");
              setTargetMode("price_usd");
            }}
          >
            {t("On-Chain Escrow")}
          </button>
        </div>
      )}

      {mode === "dca" && (
        <div
          className="wt-seg-bar"
          role="group"
          aria-label={t("Trigger engine")}
        >
          <button
            type="button"
            className={
              engine !== "onchain_jupiter_recurring" ? "is-selected" : ""
            }
            aria-pressed={engine !== "onchain_jupiter_recurring"}
            onClick={() => setEngine("local_sovereign")}
          >
            {t("Local Sovereign")}
          </button>
          <button
            type="button"
            data-testid="sol-dca-engine-onchain"
            className={
              engine === "onchain_jupiter_recurring" ? "is-selected" : ""
            }
            aria-pressed={engine === "onchain_jupiter_recurring"}
            onClick={() => setEngine("onchain_jupiter_recurring")}
          >
            {t("On-Chain Jupiter DCA")}
          </button>
        </div>
      )}

      <div className="wt-swap-box">
        <div className="wt-swap-box-head">
          <span className="wt-field-label">{t("Sell / Pay")}</span>
          {payToken.balanceHuman && (
            <span className="wt-wmeta-note f-mono">
              {`${payToken.balanceHuman} ${payToken.symbol}`}
            </span>
          )}
        </div>
        <div className="wt-swap-box-row">
          <SolanaTokenPicker
            label={t("Trigger pay token")}
            selected={payToken}
            heldChoices={heldChoices}
            walletId={walletId}
            onSelect={(tok) => {
              if (tok.mint === receiveToken.mint) {
                flipPair();
                return;
              }
              setPayToken(tok);
            }}
          />
          <input
            aria-label={t("Trigger amount")}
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
          {perSlicePreview && (
            <span className="wt-wmeta-note f-mono">{perSlicePreview}</span>
          )}
        </div>
      </div>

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

      <div className="wt-swap-box">
        <div className="wt-swap-box-head">
          <span className="wt-field-label">{t("Buy / Receive")}</span>
        </div>
        <div className="wt-swap-box-row">
          <SolanaTokenPicker
            label={t("Trigger receive token")}
            selected={receiveToken}
            heldChoices={heldChoices}
            walletId={walletId}
            onSelect={(tok) => {
              if (tok.mint === payToken.mint) {
                flipPair();
                return;
              }
              setReceiveToken(tok);
            }}
          />
        </div>
      </div>

      {mode === "limit" && (
        <div className="wt-inline-fields">
          {engine === "local_sovereign" && (
            <div className="wt-chip-group">
              <button
                type="button"
                className={`trade-mini-btn${targetMode === "price_usd" ? " is-selected" : ""}`}
                onClick={() => setTargetMode("price_usd")}
              >
                {t("USD Price")}
              </button>
              <button
                type="button"
                className={`trade-mini-btn${targetMode === "market_cap_usd" ? " is-selected" : ""}`}
                onClick={() => setTargetMode("market_cap_usd")}
              >
                {t("Market Cap")}
              </button>
              <button
                type="button"
                className={`trade-mini-btn${direction === "below" ? " is-selected" : ""}`}
                onClick={() => setDirection("below")}
              >
                {"≤"}
              </button>
              <button
                type="button"
                className={`trade-mini-btn${direction === "above" ? " is-selected" : ""}`}
                onClick={() => setDirection("above")}
              >
                {"≥"}
              </button>
            </div>
          )}
          <label>
            <span>
              {targetMode === "market_cap_usd"
                ? t("Target market cap (USD)")
                : t("Target price (USD)")}
            </span>
            <input
              aria-label={t("Target trigger value")}
              type="number"
              step="any"
              min="0"
              placeholder={
                targetMode === "market_cap_usd" ? "100000000" : "150"
              }
              value={targetValue}
              onChange={(e) => setTargetValue(e.target.value)}
            />
          </label>
          {engine === "onchain_jupiter_v1" && (
            <label>
              <span>{t("Expiry")}</span>
              <select
                aria-label={t("Expiry")}
                data-testid="sol-trigger-expiry-select"
                value={expirySec}
                onChange={(e) => setExpirySec(e.target.value)}
              >
                <option value="0">{t("Never")}</option>
                <option value="3600">{t("1 hour")}</option>
                <option value="86400">{t("24 hours")}</option>
                <option value="604800">{t("7 days")}</option>
                <option value="2592000">{t("30 days")}</option>
              </select>
            </label>
          )}
        </div>
      )}

      {mode === "trailing_stop" && (
        <div className="wt-inline-fields">
          <div className="wt-chip-group">
            {["2", "5", "10", "15"].map((p) => (
              <button
                key={p}
                type="button"
                className={`trade-mini-btn${trailPct === p ? " is-selected" : ""}`}
                onClick={() => setTrailPct(p)}
              >
                {`${p}%`}
              </button>
            ))}
          </div>
          <label>
            <span>{t("Trail drop (%)")}</span>
            <input
              aria-label={t("Trail drop (%)")}
              type="number"
              step="0.25"
              min="0.25"
              max="50"
              value={trailPct}
              onChange={(e) => setTrailPct(e.target.value)}
            />
          </label>
        </div>
      )}

      {mode === "oco" && (
        <div className="wt-inline-fields">
          <div className="trade-ticket-pair">
            <label>
              <span>{t("Take Profit (USD)")}</span>
              <input
                aria-label={t("Take Profit (USD)")}
                type="number"
                step="any"
                min="0"
                placeholder="220"
                value={takeProfit}
                onChange={(e) => setTakeProfit(e.target.value)}
              />
            </label>
            <label>
              <span>{t("Stop Loss (USD)")}</span>
              <input
                aria-label={t("Stop Loss (USD)")}
                type="number"
                step="any"
                min="0"
                placeholder="140"
                value={stopLoss}
                onChange={(e) => setStopLoss(e.target.value)}
              />
            </label>
          </div>
          <label>
            <span>{t("Entry price (optional OTOCO)")}</span>
            <input
              aria-label={t("Entry price (optional OTOCO)")}
              type="number"
              step="any"
              min="0"
              placeholder={t("Leave empty for immediate OCO")}
              value={entryPrice}
              onChange={(e) => setEntryPrice(e.target.value)}
            />
          </label>
          {entryPrice.trim() !== "" && (
            <div className="wt-chip-group">
              <button
                type="button"
                className={`trade-mini-btn${direction === "below" ? " is-selected" : ""}`}
                onClick={() => setDirection("below")}
              >
                {`${t("Entry")} ≤`}
              </button>
              <button
                type="button"
                className={`trade-mini-btn${direction === "above" ? " is-selected" : ""}`}
                onClick={() => setDirection("above")}
              >
                {`${t("Entry")} ≥`}
              </button>
            </div>
          )}
        </div>
      )}

      {(mode === "dca" || mode === "twap") && (
        <div className="wt-inline-fields">
          <div className="trade-ticket-pair">
            <label>
              <span>{t("Orders")}</span>
              <input
                aria-label={t("Orders")}
                type="number"
                min="2"
                max="100"
                value={slices}
                onChange={(e) => setSlices(e.target.value)}
              />
            </label>
            <label>
              <span>{t("Every")}</span>
              <select
                aria-label={t("Every")}
                value={intervalSec}
                onChange={(e) => setIntervalSec(e.target.value)}
              >
                {mode === "twap" && <option value="15">15s</option>}
                {mode === "twap" && <option value="60">1 min</option>}
                <option value="300">{t("5 min")}</option>
                <option value="3600">{t("1 hour")}</option>
                <option value="14400">{t("4 hours")}</option>
                <option value="86400">{t("1 day")}</option>
                <option value="604800">{t("1 week")}</option>
              </select>
            </label>
          </div>
          {mode === "dca" && (
            <div className="trade-ticket-pair">
              <label>
                <span>{t("Min price ($)")}</span>
                <input
                  aria-label={t("Min price ($)")}
                  data-testid="sol-dca-min-price"
                  type="number"
                  min="0"
                  step="any"
                  placeholder={t("Optional")}
                  value={dcaMinPrice}
                  onChange={(e) => setDcaMinPrice(e.target.value)}
                />
              </label>
              <label>
                <span>{t("Max price ($)")}</span>
                <input
                  aria-label={t("Max price ($)")}
                  data-testid="sol-dca-max-price"
                  type="number"
                  min="0"
                  step="any"
                  placeholder={t("Optional")}
                  value={dcaMaxPrice}
                  onChange={(e) => setDcaMaxPrice(e.target.value)}
                />
              </label>
            </div>
          )}
          {mode === "twap" && (
            <div className="trade-ticket-pair">
              <label>
                <span>{t("Jitter (%)")}</span>
                <input
                  aria-label={t("Jitter (%)")}
                  type="number"
                  min="0"
                  max="40"
                  value={jitterPct}
                  onChange={(e) => setJitterPct(e.target.value)}
                />
              </label>
              <label>
                <span>{t("Max impact (bps)")}</span>
                <input
                  aria-label={t("Max impact (bps)")}
                  type="number"
                  min="0"
                  max="1000"
                  value={maxImpactBps}
                  onChange={(e) => setMaxImpactBps(e.target.value)}
                />
              </label>
            </div>
          )}
        </div>
      )}

      {mode === "ladder" && (
        <div className="wt-inline-fields">
          <div className="wt-chip-group">
            <button
              type="button"
              className={`trade-mini-btn${direction === "below" ? " is-selected" : ""}`}
              onClick={() => setDirection("below")}
            >
              {`${t("Trigger")} ≤`}
            </button>
            <button
              type="button"
              className={`trade-mini-btn${direction === "above" ? " is-selected" : ""}`}
              onClick={() => setDirection("above")}
            >
              {`${t("Trigger")} ≥`}
            </button>
          </div>
          <div className="trade-ticket-pair">
            <label>
              <span>{t("Rung 1 (USD)")}</span>
              <input
                aria-label={t("Rung 1 (USD)")}
                type="number"
                step="any"
                min="0"
                placeholder="2.00"
                value={rung1Price}
                onChange={(e) => setRung1Price(e.target.value)}
              />
            </label>
            <label>
              <span>{t("Size 1 (%)")}</span>
              <input
                aria-label={t("Size 1 (%)")}
                type="number"
                min="1"
                max="99"
                value={rung1Pct}
                onChange={(e) => setRung1Pct(e.target.value)}
              />
            </label>
          </div>
          <div className="trade-ticket-pair">
            <label>
              <span>{t("Rung 2 (USD)")}</span>
              <input
                aria-label={t("Rung 2 (USD)")}
                type="number"
                step="any"
                min="0"
                placeholder="4.00"
                value={rung2Price}
                onChange={(e) => setRung2Price(e.target.value)}
              />
            </label>
            <label>
              <span>{t("Size 2 (%)")}</span>
              <input
                aria-label={t("Size 2 (%)")}
                type="number"
                min="1"
                max="99"
                value={rung2Pct}
                onChange={(e) => setRung2Pct(e.target.value)}
              />
            </label>
          </div>
          <div className="trade-ticket-pair">
            <label>
              <span>{t("Entry price")}</span>
              <input
                aria-label={t("Entry price")}
                type="number"
                step="any"
                min="0"
                placeholder="1.00"
                value={entryPrice}
                onChange={(e) => setEntryPrice(e.target.value)}
              />
            </label>
            <label>
              <span>{t("Stop Loss (USD)")}</span>
              <input
                aria-label={t("Stop Loss (USD)")}
                type="number"
                step="any"
                min="0"
                placeholder="0.80"
                value={stopLoss}
                onChange={(e) => setStopLoss(e.target.value)}
              />
            </label>
          </div>
          <label className="wt-check-inline">
            <input
              type="checkbox"
              checked={moveStopBreakeven}
              onChange={(e) => setMoveStopBreakeven(e.target.checked)}
            />
            <span>{t("Move stop to breakeven after Rung 1")}</span>
          </label>
        </div>
      )}

      {mode === "grid" && (
        <div className="wt-inline-fields">
          <div className="trade-ticket-pair">
            <label>
              <span>{t("Lower bound (USD)")}</span>
              <input
                aria-label={t("Lower bound (USD)")}
                type="number"
                step="any"
                min="0"
                placeholder="120"
                value={gridLower}
                onChange={(e) => setGridLower(e.target.value)}
              />
            </label>
            <label>
              <span>{t("Upper bound (USD)")}</span>
              <input
                aria-label={t("Upper bound (USD)")}
                type="number"
                step="any"
                min="0"
                placeholder="200"
                value={gridUpper}
                onChange={(e) => setGridUpper(e.target.value)}
              />
            </label>
          </div>
          <label>
            <span>{t("Grid levels")}</span>
            <input
              aria-label={t("Grid levels")}
              type="number"
              min="3"
              max="20"
              value={gridLevels}
              onChange={(e) => setGridLevels(e.target.value)}
            />
          </label>
        </div>
      )}

      {mode === "ratio_gate" && (
        <div className="wt-inline-fields">
          <div className="wt-chip-group">
            <button
              type="button"
              className={`trade-mini-btn${direction === "below" ? " is-selected" : ""}`}
              onClick={() => setDirection("below")}
            >
              {`${t("Token")} ≤`}
            </button>
            <button
              type="button"
              className={`trade-mini-btn${direction === "above" ? " is-selected" : ""}`}
              onClick={() => setDirection("above")}
            >
              {`${t("Token")} ≥`}
            </button>
          </div>
          <label>
            <span>{t("Token target (USD)")}</span>
            <input
              aria-label={t("Token target (USD)")}
              type="number"
              step="any"
              min="0"
              placeholder="1.00"
              value={targetValue}
              onChange={(e) => setTargetValue(e.target.value)}
            />
          </label>
          <div className="trade-ticket-pair">
            <label>
              <span>{t("BTC gate")}</span>
              <select
                aria-label={t("BTC gate")}
                value={gateDir}
                onChange={(e) =>
                  setGateDir(e.target.value as "above" | "below")
                }
              >
                <option value="above">{t("BTC ≥")}</option>
                <option value="below">{t("BTC ≤")}</option>
              </select>
            </label>
            <label>
              <span>{t("BTC price (USD)")}</span>
              <input
                aria-label={t("BTC price (USD)")}
                type="number"
                step="any"
                min="0"
                value={gatePrice}
                onChange={(e) => setGatePrice(e.target.value)}
              />
            </label>
          </div>
        </div>
      )}

      {mode === "ejector" && (
        <div className="wt-inline-fields">
          <div className="trade-ticket-pair">
            <label>
              <span>{t("LP drop (%)")}</span>
              <input
                aria-label={t("LP drop (%)")}
                type="number"
                min="5"
                max="95"
                value={liqDropPct}
                onChange={(e) => setLiqDropPct(e.target.value)}
              />
            </label>
            <label>
              <span>{t("Flash dump (%)")}</span>
              <input
                aria-label={t("Flash dump (%)")}
                type="number"
                min="5"
                max="90"
                value={flashDropPct}
                onChange={(e) => setFlashDropPct(e.target.value)}
              />
            </label>
          </div>
          <label className="wt-check-inline">
            <input
              type="checkbox"
              checked={ejectFreeze}
              onChange={(e) => setEjectFreeze(e.target.checked)}
            />
            <span>
              {t("Exit immediately on freeze authority or Shield flag")}
            </span>
          </label>
        </div>
      )}

      {!isOnChainEngine && (
        <>
          <button
            type="button"
            className={`trd-sol-exec-bar${execSettingsOpen ? " is-open" : ""}`}
            data-testid="sol-trigger-exec-settings-toggle"
            aria-expanded={execSettingsOpen}
            onClick={() => setExecSettingsOpen((v) => !v)}
          >
            <span className="trd-sol-exec-bar-left f-mono">
              <SlidersHorizontal size={12} aria-hidden="true" />
              <span>
                {`${t("Slip")} ${dynamicSlippage ? t("Dyn") : `${(slippageBps / 100).toFixed(slippageBps % 100 === 0 ? 1 : 2).replace(/\.0$/, "")}%`} · ${mevProtectMode === "jito_turbo" ? "Jito" : mevProtectMode === "helius_sender" ? "Helius" : t("Standard")}`}
              </span>
            </span>
            <ChevronDown size={12} aria-hidden="true" />
          </button>
          {execSettingsOpen && (
            <div className="trd-sol-exec-drawer">
              <div className="trd-sol-exec-row">
                <span className="wt-field-label">{t("Slippage")}</span>
                <div className="wt-swap-slip-group">
                  {[10, 50, 100].map((bps) => (
                    <button
                      key={bps}
                      type="button"
                      className={`trade-mini-btn${slippageBps === bps && !dynamicSlippage ? " is-selected" : ""}`}
                      onClick={() => {
                        setSlippageBps(bps);
                        setCustomSlippagePct(String(bps / 100));
                        setDynamicSlippage(false);
                      }}
                    >
                      {`${bps / 100}%`}
                    </button>
                  ))}
                  <input
                    aria-label={t("Custom slippage (%)")}
                    data-testid="sol-trigger-custom-slippage"
                    type="number"
                    min="0.05"
                    max="25"
                    step="0.1"
                    className="trd-mini-num-input mono"
                    value={customSlippagePct}
                    onChange={(e) => {
                      setCustomSlippagePct(e.target.value);
                      const pct = Number(e.target.value);
                      if (Number.isFinite(pct) && pct >= 0.05 && pct <= 25) {
                        setSlippageBps(Math.round(pct * 100));
                        setDynamicSlippage(false);
                      }
                    }}
                  />
                  <button
                    type="button"
                    className={`trade-mini-btn${dynamicSlippage ? " is-selected" : ""}`}
                    aria-pressed={dynamicSlippage}
                    onClick={() => setDynamicSlippage((v) => !v)}
                  >
                    {t("Dyn")}
                  </button>
                </div>
              </div>
              <div className="wt-swap-mev-row">
                <span className="wt-field-label">{t("MEV protection")}</span>
                <div className="wt-swap-slip-group">
                  {(
                    [
                      { id: "standard", label: "Standard" },
                      { id: "jito_turbo", label: "Jito" },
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
              <div className="trade-ticket-pair">
                <label>
                  <span>{t("Jito / MEV tip (SOL)")}</span>
                  <input
                    aria-label={t("Jito / MEV tip (SOL)")}
                    type="number"
                    min="0"
                    max="0.005"
                    step="0.0001"
                    value={jitoTipSol}
                    onChange={(e) => setJitoTipSol(e.target.value)}
                  />
                </label>
                <label>
                  <span>{t("Priority fee (SOL)")}</span>
                  <input
                    aria-label={t("Priority fee (SOL)")}
                    type="number"
                    min="0"
                    max="0.00495"
                    step="0.00005"
                    value={priorityFeeSol}
                    onChange={(e) => setPriorityFeeSol(e.target.value)}
                  />
                </label>
              </div>
            </div>
          )}
        </>
      )}

      {!isOnChainEngine &&
        maxSlippageBps &&
        maxSlippageBps > 0 &&
        slippageBps > maxSlippageBps && (
          <div className="wt-swap-warn" role="status">
            <Shield size={13} aria-hidden="true" />
            <span>
              {`${t("Slippage exceeds wallet cap")} (${(maxSlippageBps / 100).toFixed(2)}%)`}
            </span>
          </div>
        )}

      {localError && (
        <div className="wt-notice-err" role="alert">
          {localError}
        </div>
      )}

      {isOnChainEngine && (
        <div role="status" className="wt-wmeta-note wt-swap-custody-note">
          <Shield size={12} aria-hidden="true" />
          <span>
            {t(
              "Jupiter V1 · Legacy escrow. Check availability before signing.",
            )}
          </span>
        </div>
      )}

      <div className="wt-swap-cta-sticky">
        <button
          type="button"
          className="wt-btn-rose"
          disabled={busy}
          onClick={() => void handleCreate()}
        >
          {mode === "limit"
            ? t("Arm limit order")
            : mode === "ladder"
              ? t("Arm ladder order")
              : mode === "trailing_stop"
                ? t("Arm trailing stop")
                : mode === "oco"
                  ? entryPrice.trim()
                    ? t("Arm OTOCO bracket")
                    : t("Arm OCO TP/SL")
                  : mode === "twap"
                    ? t("Start TWAP iceberg")
                    : mode === "grid"
                      ? t("Start spot grid")
                      : mode === "ratio_gate"
                        ? t("Arm BTC-gated order")
                        : mode === "ejector"
                          ? t("Arm emergency ejector")
                          : t("Start recurring DCA")}
        </button>
      </div>
    </div>
  );
}
