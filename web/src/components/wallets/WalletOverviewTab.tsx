import { useEffect, useMemo, useState } from "react";
import {
  ArrowLeftRight,
  ArrowUpRight,
  Check,
  Copy,
  Crosshair,
  ExternalLink,
  Pickaxe,
  ShieldCheck,
  Trash2,
  TrendingUp,
} from "../../icons";
import {
  SOLANA_COMMON_TOKENS,
  type SolanaWallet,
  type WalletBalanceResult,
  type WalletConnections,
} from "../../wallets";
import { TokenAvatar } from "./TokenAvatar";
import { DONUT_PALETTE, WalletDonutChart } from "./WalletDonutChart";
import {
  defaultLimitsForRole,
  formatPctChange,
  formatReadableAmount,
  formatSolFromLamports,
  formatUsdValue,
  isMiningWalletReady,
  isTradingWalletReady,
  shortAddress,
  solscanTokenUrl,
} from "./wallet-helpers";

export interface MiningDraft {
  maxPerRoundSol: string;
  maxDailySol: string;
  autoClaim: boolean;
  autoStakeWensat: boolean;
  allowFallbackCrank: boolean;
}

export function WalletOverviewTab({
  wallet,
  balance,
  agents,
  busy,
  t,
  onSaveMining: _onSaveMining,
  onActivateMining,
  onActivateTrading,
  onSaveConnections,
  onOpenMine: _onOpenMine,
  onOpenTrade: _onOpenTrade,
  onOpenSafety: _onOpenSafety,
  onQuickSendToken,
  onQuickSwapToken,
  onQuickTradeToken,
  onInspectTokenMint,
  onReclaimRent,
}: {
  wallet: SolanaWallet;
  balance?: WalletBalanceResult;
  agents: { id: string; name: string }[];
  busy: boolean;
  t: (key: string) => string;
  onSaveMining?: (draft: MiningDraft) => Promise<void>;
  onActivateMining: () => Promise<void>;
  onActivateTrading: (perTxSol: string, dailySol: string) => Promise<void>;
  onSaveConnections: (next: WalletConnections) => Promise<void>;
  onOpenMine: () => void;
  onOpenTrade: () => void;
  onOpenSafety?: () => void;
  onQuickSendToken: (mint: string, decimals: number) => void;
  onQuickSwapToken: (mint: string) => void;
  onQuickTradeToken?: (mint: string, symbol: string) => void;
  onInspectTokenMint?: (mint: string) => void;
  onReclaimRent?: () => Promise<void>;
}) {
  const [connDraft, setConnDraft] = useState<WalletConnections>(
    wallet.connections,
  );

  useEffect(() => {
    setConnDraft(wallet.connections);
  }, [
    wallet.id,
    wallet.policy.policyHash,
    wallet.updatedAt,
    wallet.connections,
  ]);

  const miningReady = isMiningWalletReady(wallet);
  const tradingReady = isTradingWalletReady(wallet);
  const isVault = wallet.role === "vault";
  const isWatch = wallet.role === "watch";
  const isMining = wallet.role === "mining";
  const isTradingOrAgent = wallet.role === "trading" || wallet.role === "agent";
  const tokens = balance?.tokens ?? [];
  const [copiedMint, setCopiedMint] = useState("");

  function handleCopyMint(mint: string) {
    void navigator.clipboard?.writeText(mint).catch(() => {});
    setCopiedMint(mint);
    window.setTimeout(() => {
      setCopiedMint((prev) => (prev === mint ? "" : prev));
    }, 1500);
  }
  const connDirty =
    JSON.stringify(connDraft) !== JSON.stringify(wallet.connections);

  const allocSlices = useMemo(() => {
    if (!balance?.totalUsd || balance.totalUsd <= 0) return [];
    const slices: {
      label: string;
      pct: number;
      display: string;
      color: string;
    }[] = [];
    if (balance.solValueUsd && balance.solValueUsd > 0) {
      slices.push({
        label: "SOL",
        pct: (balance.solValueUsd / balance.totalUsd) * 100,
        display: formatUsdValue(balance.solValueUsd),
        color: DONUT_PALETTE[0],
      });
    }
    const sorted = [...(balance.tokens ?? [])]
      .filter((tok) => typeof tok.valueUsd === "number" && tok.valueUsd > 0)
      .sort((a, b) => (b.valueUsd ?? 0) - (a.valueUsd ?? 0));
    sorted.slice(0, 3).forEach((tok, idx) => {
      const sym = tok.symbol || shortAddress(tok.mint, 3, 3);
      const usd = tok.valueUsd ?? 0;
      slices.push({
        label: sym,
        pct: (usd / balance.totalUsd!) * 100,
        display: formatUsdValue(usd),
        color: DONUT_PALETTE[(idx + 1) % DONUT_PALETTE.length],
      });
    });
    const usedPct = slices.reduce((acc, s) => acc + s.pct, 0);
    if (usedPct < 98.5 && sorted.length > 3) {
      const remPct = Math.max(0, 100 - usedPct);
      slices.push({
        label: t("Other"),
        pct: remPct,
        display: formatUsdValue((balance.totalUsd * remPct) / 100),
        color: DONUT_PALETTE[4],
      });
    }
    return slices;
  }, [balance, t]);

  return (
    <div className="wt-wtab-stack">
      {/* 1. Primary Tokens & Balances Card */}
      <section className="wt-wcard" aria-label={t("Balances")}>
        <div className="wt-wcard-head">
          <div className="wt-wcard-title">
            <h3>{t("Tokens")}</h3>
            <span className="f-pill">{tokens.length + 1}</span>
          </div>
          <div className="wt-whero-actions">
            {onReclaimRent && !isWatch && !isVault && (
              <button
                type="button"
                className="wt-btn-soft"
                disabled={busy}
                data-tooltip={t(
                  "Close empty SPL token accounts to recover ~0.002 SOL rent",
                )}
                onClick={() => void onReclaimRent()}
              >
                <Trash2 size={12} aria-hidden="true" />
                <span>{t("Reclaim Rent")}</span>
              </button>
            )}
            {balance && (
              <span className="wt-wmeta-note f-mono">
                {`${balance.latencyMs} ms`}
              </span>
            )}
          </div>
        </div>

        <div className="wt-woverview-kpis">
          <div className="wt-wkpi">
            <span>{t("Total Value")}</span>
            <strong className="f-mono">
              {balance?.totalUsd ? formatUsdValue(balance.totalUsd) : "—"}
            </strong>
          </div>
          <div className="wt-wkpi">
            <span>{t("SOL Balance")}</span>
            <strong
              className="f-mono"
              data-tooltip={balance ? `${balance.sol} SOL` : undefined}
            >
              {balance ? `${formatReadableAmount(balance.sol)} SOL` : "—"}
            </strong>
          </div>
          <div className="wt-wkpi">
            <span>{t("Daily spent")}</span>
            <strong
              className="f-mono"
              data-tooltip={`${formatSolFromLamports(wallet.dailySpentLamports)} SOL`}
            >
              {`${formatReadableAmount(formatSolFromLamports(wallet.dailySpentLamports))} SOL`}
            </strong>
          </div>
        </div>

        {allocSlices.length > 0 && (
          <WalletDonutChart
            slices={allocSlices}
            centerTop={
              balance?.totalUsd ? formatUsdValue(balance.totalUsd) : "—"
            }
            centerSub={t("Total")}
            title={t("Asset allocation")}
          />
        )}

        <div className="wt-hairline-table">
          <div className="wt-hairline-row wt-tok-row">
            <div className="wt-tok-left">
              <TokenAvatar
                mint="So11111111111111111111111111111111111111112"
                symbol="SOL"
                logoUri="/wen/sol-icon.svg"
                size={28}
              />
              <div className="wt-tok-meta">
                <div className="wt-tok-title">
                  <strong>SOL</strong>
                  <span className="wt-wmeta-note">Solana</span>
                </div>
                <div className="wt-tok-mint-row">
                  <button
                    type="button"
                    className="wt-tok-mint-btn"
                    data-tooltip="So11111111111111111111111111111111111111112"
                    onClick={() =>
                      handleCopyMint(
                        "So11111111111111111111111111111111111111112",
                      )
                    }
                  >
                    <span>
                      {shortAddress(
                        "So11111111111111111111111111111111111111112",
                        4,
                        4,
                      )}
                    </span>
                    {copiedMint ===
                    "So11111111111111111111111111111111111111112" ? (
                      <Check size={10} aria-hidden="true" />
                    ) : (
                      <Copy size={10} aria-hidden="true" />
                    )}
                  </button>
                  <a
                    className="wt-tok-ext-link"
                    href={solscanTokenUrl(
                      "So11111111111111111111111111111111111111112",
                      wallet.rpc.cluster,
                    )}
                    target="_blank"
                    rel="noopener noreferrer"
                    data-tooltip={t("View on Solscan")}
                    aria-label={t("View on Solscan")}
                  >
                    <ExternalLink size={10} aria-hidden="true" />
                  </a>
                </div>
                {balance?.solPriceUsd ? (
                  <div className="wt-tok-sub f-mono">
                    <span>{formatUsdValue(balance.solPriceUsd)}</span>
                    {typeof balance.solChange24hPct === "number" && (
                      <span
                        className={`wt-tok-chg${balance.solChange24hPct >= 0 ? " is-up" : " is-down"}`}
                      >
                        {formatPctChange(balance.solChange24hPct)}
                      </span>
                    )}
                  </div>
                ) : null}
              </div>
            </div>
            <div className="wt-wasset-val">
              <div className="wt-tok-val f-mono">
                <strong
                  data-tooltip={balance ? `${balance.sol} SOL` : undefined}
                >
                  {balance ? `${formatReadableAmount(balance.sol)} SOL` : "—"}
                </strong>
                {balance?.solValueUsd ? (
                  <span className="wt-wmeta-note">
                    {formatUsdValue(balance.solValueUsd)}
                  </span>
                ) : null}
              </div>
              {!isWatch && !wallet.policy.frozen && (
                <div className="wt-wasset-actions">
                  <button
                    type="button"
                    className="f-icon-btn"
                    aria-label={`${t("Send")} SOL`}
                    data-tooltip={`${t("Send")} SOL`}
                    data-tooltip-align={!isMining ? undefined : "right"}
                    onClick={() =>
                      onQuickSendToken(
                        "So11111111111111111111111111111111111111112",
                        9,
                      )
                    }
                  >
                    <ArrowUpRight size={13} aria-hidden="true" />
                  </button>
                  {!isMining && (
                    <>
                      <button
                        type="button"
                        className="f-icon-btn"
                        aria-label={`${t("Swap")} SOL`}
                        data-tooltip={`${t("Swap")} SOL`}
                        onClick={() =>
                          onQuickSwapToken(
                            "So11111111111111111111111111111111111111112",
                          )
                        }
                      >
                        <ArrowLeftRight size={13} aria-hidden="true" />
                      </button>
                      {onQuickTradeToken && (
                        <button
                          type="button"
                          className="f-icon-btn"
                          aria-label={`${t("Trade")} SOL`}
                          data-tooltip={`${t("Trade")} SOL`}
                          data-tooltip-align="right"
                          onClick={() =>
                            onQuickTradeToken(
                              "So11111111111111111111111111111111111111112",
                              "SOL",
                            )
                          }
                        >
                          <TrendingUp size={13} aria-hidden="true" />
                        </button>
                      )}
                    </>
                  )}
                </div>
              )}
            </div>
          </div>

          {tokens.map((tok) => {
            const known = SOLANA_COMMON_TOKENS.find((k) => k.mint === tok.mint);
            const symbol =
              tok.symbol || known?.symbol || shortAddress(tok.mint, 4, 4);
            const displayName = tok.name || shortAddress(tok.mint, 4, 4);
            const isT22 = tok.tokenProgram === "token-2022";
            return (
              <div className="wt-hairline-row wt-tok-row" key={tok.mint}>
                <div className="wt-tok-left">
                  <TokenAvatar
                    mint={tok.mint}
                    symbol={symbol}
                    logoUri={tok.logoUri}
                    size={28}
                  />
                  <div className="wt-tok-meta">
                    <div className="wt-tok-title">
                      <strong>{symbol}</strong>
                      {tok.verified ? (
                        <ShieldCheck
                          size={12}
                          className="wt-tok-verified"
                          aria-label={t("Verified token")}
                        />
                      ) : null}
                      {isT22 && <span className="wt-tok-tag">T22</span>}
                      <span className="wt-wmeta-note">{displayName}</span>
                    </div>
                    <div className="wt-tok-mint-row">
                      <button
                        type="button"
                        className="wt-tok-mint-btn"
                        data-tooltip={tok.mint}
                        onClick={() => handleCopyMint(tok.mint)}
                      >
                        <span>{shortAddress(tok.mint, 4, 4)}</span>
                        {copiedMint === tok.mint ? (
                          <Check size={10} aria-hidden="true" />
                        ) : (
                          <Copy size={10} aria-hidden="true" />
                        )}
                      </button>
                      <a
                        className="wt-tok-ext-link"
                        href={solscanTokenUrl(tok.mint, wallet.rpc.cluster)}
                        target="_blank"
                        rel="noopener noreferrer"
                        data-tooltip={t("View on Solscan")}
                        aria-label={t("View on Solscan")}
                      >
                        <ExternalLink size={10} aria-hidden="true" />
                      </a>
                      {onInspectTokenMint && (
                        <button
                          type="button"
                          className="wt-tok-ext-link"
                          data-tooltip={t("Inspect holders")}
                          aria-label={`${t("Inspect holders")} ${symbol}`}
                          onClick={() => onInspectTokenMint(tok.mint)}
                        >
                          <Crosshair size={10} aria-hidden="true" />
                        </button>
                      )}
                    </div>
                    {tok.priceUsd ? (
                      <div className="wt-tok-sub f-mono">
                        <span>{formatUsdValue(tok.priceUsd)}</span>
                        {typeof tok.change24hPct === "number" && (
                          <span
                            className={`wt-tok-chg${tok.change24hPct >= 0 ? " is-up" : " is-down"}`}
                          >
                            {formatPctChange(tok.change24hPct)}
                          </span>
                        )}
                      </div>
                    ) : null}
                  </div>
                </div>
                <div className="wt-wasset-val">
                  <div className="wt-tok-val f-mono">
                    <strong data-tooltip={`${tok.amountHuman} ${symbol}`}>
                      {`${formatReadableAmount(tok.amountHuman)} ${symbol}`}
                    </strong>
                    {tok.valueUsd ? (
                      <span className="wt-wmeta-note">
                        {formatUsdValue(tok.valueUsd)}
                      </span>
                    ) : null}
                  </div>
                  {!isWatch && !wallet.policy.frozen && (
                    <div className="wt-wasset-actions">
                      <button
                        type="button"
                        className="f-icon-btn"
                        aria-label={`${t("Send")} ${symbol}`}
                        data-tooltip={`${t("Send")} ${symbol}`}
                        data-tooltip-align={!isMining ? undefined : "right"}
                        onClick={() => onQuickSendToken(tok.mint, tok.decimals)}
                      >
                        <ArrowUpRight size={13} aria-hidden="true" />
                      </button>
                      {!isMining && (
                        <>
                          <button
                            type="button"
                            className="f-icon-btn"
                            aria-label={`${t("Swap")} ${symbol}`}
                            data-tooltip={`${t("Swap")} ${symbol}`}
                            onClick={() => onQuickSwapToken(tok.mint)}
                          >
                            <ArrowLeftRight size={13} aria-hidden="true" />
                          </button>
                          {onQuickTradeToken && (
                            <button
                              type="button"
                              className="f-icon-btn"
                              aria-label={`${t("Trade")} ${symbol}`}
                              data-tooltip={`${t("Trade")} ${symbol}`}
                              data-tooltip-align="right"
                              onClick={() =>
                                onQuickTradeToken(tok.mint, symbol)
                              }
                            >
                              <TrendingUp size={13} aria-hidden="true" />
                            </button>
                          )}
                        </>
                      )}
                    </div>
                  )}
                </div>
              </div>
            );
          })}
        </div>
      </section>

      {/* 2. One-click activation prompt only when a Mining wallet is not yet activated */}
      {isMining && !miningReady && (
        <section className="wt-wcard" aria-label={t("WEN Mining")}>
          <div className="wt-wcard-head">
            <div className="wt-wcard-title">
              <Pickaxe size={15} aria-hidden="true" />
              <h3>{t("WEN Mining")}</h3>
              <span className="f-pill is-warn">{t("Setup needed")}</span>
            </div>
          </div>
          <div className="wt-wactivate-bar">
            <div className="wt-wactivate-summary">
              <strong>{t("Activate for WEN Mining")}</strong>
              <span>
                {`0.5 SOL / round · 5 SOL / day · ${t("Automatic (Policy-Capped)")}`}
              </span>
            </div>
            <button
              type="button"
              className="wt-btn-rose-sm"
              disabled={busy || wallet.policy.frozen || wallet.policy.archived}
              onClick={() => void onActivateMining()}
            >
              {t("Activate")}
            </button>
          </div>
        </section>
      )}

      {/* 3. Trading & AI Connections */}
      {isTradingOrAgent &&
        (() => {
          const isAgentRole = wallet.role === "agent";
          const roleLimits = defaultLimitsForRole(wallet.role);
          const showAgentControls =
            isAgentRole ||
            connDraft.allowTradeBots ||
            connDraft.defaultAgentWallet ||
            connDraft.agentIds.length > 0;
          const normalizedConnToSave: WalletConnections = {
            ...connDraft,
            allowTradeManual: true,
            allowedVenues: ["solana"],
          };
          return (
            <section className="wt-wcard" aria-label={t("Trading & Agents")}>
              <div className="wt-wcard-head">
                <div className="wt-wcard-title">
                  <TrendingUp size={15} aria-hidden="true" />
                  <h3>
                    {isAgentRole ? t("AI & Automation") : t("Trading & Agents")}
                  </h3>
                  <span
                    className={`f-pill${tradingReady ? " is-ok" : " is-warn"}`}
                  >
                    {tradingReady ? t("Ready to trade") : t("Setup needed")}
                  </span>
                </div>
              </div>

              {!tradingReady && (
                <div className="wt-wactivate-bar">
                  <div className="wt-wactivate-summary">
                    <strong>
                      {isAgentRole
                        ? t("Activate for AI & Bots")
                        : t("Activate for Trading & Swaps")}
                    </strong>
                    <span>
                      {isAgentRole
                        ? `${roleLimits.perTxSol} SOL / trade · ${roleLimits.dailySol} SOL / day · ${t("Swaps & orders only")}`
                        : `${roleLimits.perTxSol} SOL / trade · ${roleLimits.dailySol} SOL / day · ${t("Swaps, DeFi & transfers")}`}
                    </span>
                  </div>
                  <button
                    type="button"
                    className="wt-btn-rose-sm"
                    disabled={busy || wallet.policy.frozen}
                    onClick={() =>
                      void onActivateTrading(
                        roleLimits.perTxSol,
                        roleLimits.dailySol,
                      )
                    }
                  >
                    {t("Activate")}
                  </button>
                </div>
              )}

              <div className="wt-form-stack">
                <div className="wt-toggle-list">
                  <label className="wt-toggle-row">
                    <span>{t("Allow Tasks & Bots")}</span>
                    <input
                      type="checkbox"
                      checked={connDraft.allowTradeBots}
                      onChange={(e) =>
                        setConnDraft((prev) => ({
                          ...prev,
                          allowTradeBots: e.target.checked,
                        }))
                      }
                    />
                  </label>
                  {showAgentControls && (
                    <label className="wt-toggle-row">
                      <span>{t("Default wallet for AI agents")}</span>
                      <input
                        type="checkbox"
                        checked={connDraft.defaultAgentWallet}
                        onChange={(e) =>
                          setConnDraft((prev) => ({
                            ...prev,
                            defaultAgentWallet: e.target.checked,
                          }))
                        }
                      />
                    </label>
                  )}
                </div>

                {showAgentControls && agents.length > 0 && (
                  <div className="wt-field">
                    <span>{t("Assigned Agents")}</span>
                    <div className="wt-preset-chips">
                      {agents.map((ag) => {
                        const on = connDraft.agentIds.includes(ag.id);
                        return (
                          <button
                            key={ag.id}
                            type="button"
                            aria-pressed={on}
                            onClick={() =>
                              setConnDraft((prev) => ({
                                ...prev,
                                agentIds: on
                                  ? prev.agentIds.filter((x) => x !== ag.id)
                                  : [...prev.agentIds, ag.id],
                              }))
                            }
                          >
                            {ag.name}
                          </button>
                        );
                      })}
                    </div>
                  </div>
                )}

                <div className="wt-wcard-foot">
                  <span className="wt-wmeta-note">
                    {connDirty ? t("Unsaved changes") : t("Connections saved")}
                  </span>
                  <button
                    type="button"
                    className="wt-btn-soft"
                    disabled={busy || !connDirty}
                    onClick={() => void onSaveConnections(normalizedConnToSave)}
                  >
                    {t("Save connections")}
                  </button>
                </div>
              </div>
            </section>
          );
        })()}

      {/* 4. Vault / Watch Summary */}
      {(isVault || isWatch) && (
        <section className="wt-wcard" aria-label={t("Wallet mode")}>
          <div className="wt-wcard-head">
            <div className="wt-wcard-title">
              <ShieldCheck size={15} aria-hidden="true" />
              <h3>{isWatch ? t("Watch Only") : t("Vault Storage")}</h3>
            </div>
          </div>
          {isVault ? (
            <div className="wt-form-stack">
              <label className="wt-toggle-row">
                <span>
                  {t("Allow manual Trade orders (with confirmation)")}
                </span>
                <input
                  type="checkbox"
                  checked={connDraft.allowTradeManual}
                  onChange={(e) =>
                    setConnDraft((prev) => ({
                      ...prev,
                      allowTradeManual: e.target.checked,
                    }))
                  }
                />
              </label>
              {connDirty && (
                <div className="wt-wcard-foot">
                  <span className="wt-wmeta-note">{t("Unsaved changes")}</span>
                  <button
                    type="button"
                    className="wt-btn-soft"
                    disabled={busy}
                    onClick={() => void onSaveConnections(connDraft)}
                  >
                    {t("Save connections")}
                  </button>
                </div>
              )}
            </div>
          ) : (
            <span className="wt-wmeta-note">
              {t("Read-only balance tracking")}
            </span>
          )}
        </section>
      )}
    </div>
  );
}
