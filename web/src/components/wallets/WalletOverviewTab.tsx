import { useEffect, useState } from "react";
import {
  ArrowLeftRight,
  ArrowRight,
  ArrowUpRight,
  Pickaxe,
  ShieldCheck,
  TrendingUp,
} from "../../icons";
import {
  SOLANA_COMMON_TOKENS,
  type SolanaWallet,
  type WalletBalanceResult,
  type WalletConnections,
} from "../../wallets";
import { TokenAvatar } from "./TokenAvatar";
import {
  formatPctChange,
  formatSolFromLamports,
  formatUsdValue,
  isMiningWalletReady,
  isTradingWalletReady,
  normalizeClusterChoice,
  shortAddress,
  TRADING_VENUES,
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
  onSaveMining,
  onActivateMining,
  onActivateTrading,
  onSaveConnections,
  onOpenMine,
  onOpenTrade,
  onOpenSafety,
  onQuickSendToken,
  onQuickSwapToken,
  onQuickTradeToken,
}: {
  wallet: SolanaWallet;
  balance?: WalletBalanceResult;
  agents: { id: string; name: string }[];
  busy: boolean;
  t: (key: string) => string;
  onSaveMining: (draft: MiningDraft) => Promise<void>;
  onActivateMining: () => Promise<void>;
  onActivateTrading: (perTxSol: string, dailySol: string) => Promise<void>;
  onSaveConnections: (next: WalletConnections) => Promise<void>;
  onOpenMine: () => void;
  onOpenTrade: () => void;
  onOpenSafety?: () => void;
  onQuickSendToken: (mint: string, decimals: number) => void;
  onQuickSwapToken: (mint: string) => void;
  onQuickTradeToken?: (mint: string, symbol: string) => void;
}) {
  const [miningDraft, setMiningDraft] = useState<MiningDraft>(() => ({
    maxPerRoundSol: "0.5",
    maxDailySol: "5",
    autoClaim: true,
    autoStakeWensat: false,
    allowFallbackCrank: false,
  }));
  const [connDraft, setConnDraft] = useState<WalletConnections>(
    wallet.connections,
  );

  useEffect(() => {
    const mp = wallet.policy.mining;
    setMiningDraft({
      maxPerRoundSol: mp
        ? formatSolFromLamports(mp.maxSolPerRoundLamports) || "0.5"
        : "0.5",
      maxDailySol: mp
        ? formatSolFromLamports(mp.maxDailySolLamports) || "5"
        : "5",
      autoClaim: mp ? mp.autoClaim : true,
      autoStakeWensat: mp ? Boolean(mp.autoStakeWensat) : false,
      allowFallbackCrank: mp ? Boolean(mp.allowFallbackCrank) : false,
    });
    setConnDraft(wallet.connections);
  }, [
    wallet.id,
    wallet.policy.policyHash,
    wallet.updatedAt,
    wallet.connections,
    wallet.policy.mining,
  ]);

  const miningReady = isMiningWalletReady(wallet);
  const tradingReady = isTradingWalletReady(wallet);
  const isVault = wallet.role === "vault";
  const isWatch = wallet.role === "watch";
  const isMining = wallet.role === "mining";
  const isTradingOrAgent = wallet.role === "trading" || wallet.role === "agent";
  const tokens = balance?.tokens ?? [];
  const cluster = normalizeClusterChoice(wallet.rpc.cluster);
  const connDirty =
    JSON.stringify(connDraft) !== JSON.stringify(wallet.connections);

  return (
    <div className="wt-wtab-stack">
      {/* 1. Primary Tokens & Balances Card */}
      <section className="wt-wcard" aria-label={t("Balances")}>
        <div className="wt-wcard-head">
          <div className="wt-wcard-title">
            <h3>{t("Tokens")}</h3>
            <span className="f-pill">{tokens.length + 1}</span>
          </div>
          {balance && (
            <span className="wt-wmeta-note f-mono">
              {`${balance.latencyMs} ms`}
            </span>
          )}
        </div>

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
                <strong>{balance ? `${balance.sol} SOL` : "—"}</strong>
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
                    title={`${t("Send")} SOL`}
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
                        title={`${t("Swap")} SOL`}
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
                          title={`${t("Trade")} SOL`}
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
                <div className="wt-tok-left" title={tok.mint}>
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
                    <strong>{`${tok.amountHuman} ${symbol}`}</strong>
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
                        title={`${t("Send")} ${symbol}`}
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
                            title={`${t("Swap")} ${symbol}`}
                            onClick={() => onQuickSwapToken(tok.mint)}
                          >
                            <ArrowLeftRight size={13} aria-hidden="true" />
                          </button>
                          {onQuickTradeToken && (
                            <button
                              type="button"
                              className="f-icon-btn"
                              aria-label={`${t("Trade")} ${symbol}`}
                              title={`${t("Trade")} ${symbol}`}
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

      {/* 2. WEN Mining Attachment */}
      {isMining && (
        <section className="wt-wcard" aria-label={t("WEN Mining")}>
          <div className="wt-wcard-head">
            <div className="wt-wcard-title">
              <Pickaxe size={15} aria-hidden="true" />
              <h3>{t("WEN Mining")}</h3>
              <span className={`f-pill${miningReady ? " is-ok" : " is-warn"}`}>
                {miningReady ? t("Ready to mine") : t("Setup needed")}
              </span>
            </div>
            <button type="button" className="wt-btn-soft" onClick={onOpenMine}>
              <span>{t("Open Mine")}</span>
              <ArrowRight size={13} aria-hidden="true" />
            </button>
          </div>

          {!miningReady ? (
            <div className="wt-wactivate-bar">
              <div className="wt-wactivate-summary">
                <strong>{t("Activate for WEN Mining")}</strong>
                <span>
                  {cluster === "devnet"
                    ? "0.5 SOL / round · 5 SOL / day · Auto with limits"
                    : "Manual confirmation · Configure limits in Permissions & Safety"}
                </span>
              </div>
              <button
                type="button"
                className="wt-btn-rose-sm"
                disabled={busy || wallet.policy.frozen}
                onClick={() => void onActivateMining()}
              >
                {t("Activate")}
              </button>
            </div>
          ) : (
            <div className="wt-form-stack">
              <div className="wt-toggle-list">
                <label className="wt-toggle-row">
                  <span>{t("Auto-claim settled rewards")}</span>
                  <input
                    type="checkbox"
                    checked={miningDraft.autoClaim}
                    onChange={(e) =>
                      setMiningDraft((prev) => ({
                        ...prev,
                        autoClaim: e.target.checked,
                      }))
                    }
                  />
                </label>
                <label className="wt-toggle-row">
                  <span>{t("Auto-stake claimed WENSAT")}</span>
                  <input
                    type="checkbox"
                    checked={miningDraft.autoStakeWensat}
                    onChange={(e) =>
                      setMiningDraft((prev) => ({
                        ...prev,
                        autoStakeWensat: e.target.checked,
                      }))
                    }
                  />
                </label>
                <label className="wt-toggle-row">
                  <span>{t("Backup round settlement")}</span>
                  <input
                    type="checkbox"
                    checked={miningDraft.allowFallbackCrank}
                    onChange={(e) =>
                      setMiningDraft((prev) => ({
                        ...prev,
                        allowFallbackCrank: e.target.checked,
                      }))
                    }
                  />
                </label>
              </div>

              <div className="wt-wcard-foot">
                <span className="wt-wmeta-note f-mono">
                  {`${miningDraft.maxPerRoundSol} SOL / round · ${miningDraft.maxDailySol} SOL / day`}
                </span>
                <div className="wt-wcard-actions">
                  {onOpenSafety && (
                    <button
                      type="button"
                      className="wt-btn-soft"
                      onClick={onOpenSafety}
                    >
                      {t("Edit limits")}
                    </button>
                  )}
                  <button
                    type="button"
                    className="wt-btn-soft"
                    disabled={busy}
                    onClick={() => void onSaveMining(miningDraft)}
                  >
                    {t("Save mining settings")}
                  </button>
                </div>
              </div>
            </div>
          )}
        </section>
      )}

      {/* 3. Trading & AI Connections */}
      {isTradingOrAgent && (
        <section className="wt-wcard" aria-label={t("Trading & Agents")}>
          <div className="wt-wcard-head">
            <div className="wt-wcard-title">
              <TrendingUp size={15} aria-hidden="true" />
              <h3>{t("Trading & Agents")}</h3>
              <span className={`f-pill${tradingReady ? " is-ok" : " is-warn"}`}>
                {tradingReady ? t("Ready to trade") : t("Setup needed")}
              </span>
            </div>
            <button type="button" className="wt-btn-soft" onClick={onOpenTrade}>
              <span>{t("Open Trade")}</span>
              <ArrowRight size={13} aria-hidden="true" />
            </button>
          </div>

          {!tradingReady && (
            <div className="wt-wactivate-bar">
              <div className="wt-wactivate-summary">
                <strong>{t("Activate for Trading & Swaps")}</strong>
                <span>
                  {t("1 SOL / trade · 5 SOL / day · Jupiter swaps & Trade")}
                </span>
              </div>
              <button
                type="button"
                className="wt-btn-rose-sm"
                disabled={busy || wallet.policy.frozen}
                onClick={() => void onActivateTrading("1", "5")}
              >
                {t("Activate")}
              </button>
            </div>
          )}

          <div className="wt-form-stack">
            <div className="wt-toggle-list">
              <label className="wt-toggle-row">
                <span>{t("Manual Trading")}</span>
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
              <label className="wt-toggle-row">
                <span>{t("Trading Bots & Tasks")}</span>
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
            </div>

            {agents.length > 0 && (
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

            <div className="wt-field">
              <span>{t("Allowed Trading Venues")}</span>
              <div className="wt-preset-chips">
                {TRADING_VENUES.map((v) => {
                  const on = connDraft.allowedVenues.includes(v.id);
                  return (
                    <button
                      key={v.id}
                      type="button"
                      aria-pressed={on}
                      onClick={() =>
                        setConnDraft((prev) => ({
                          ...prev,
                          allowedVenues: on
                            ? prev.allowedVenues.filter((x) => x !== v.id)
                            : [...prev.allowedVenues, v.id],
                        }))
                      }
                    >
                      {v.label}
                    </button>
                  );
                })}
              </div>
            </div>

            <div className="wt-wcard-foot">
              <span className="wt-wmeta-note">
                {connDirty ? t("Unsaved changes") : t("Connections saved")}
              </span>
              <button
                type="button"
                className="wt-btn-soft"
                disabled={busy || !connDirty}
                onClick={() => void onSaveConnections(connDraft)}
              >
                {t("Save connections")}
              </button>
            </div>
          </div>
        </section>
      )}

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
