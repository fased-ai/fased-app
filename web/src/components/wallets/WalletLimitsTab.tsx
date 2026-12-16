import { useEffect, useState } from "react";
import {
  ChevronRight,
  CircleHelp,
  ShieldCheck,
  Trash2,
  Zap,
} from "../../icons";
import type {
  ApprovalMode,
  SolanaWallet,
  SweepPlan,
  WalletBalanceResult,
  WalletConnections,
  WalletPolicy,
  WalletRemovalPreflight,
  WalletRPCStatus,
} from "../../wallets";
import type { MiningDraft } from "./WalletOverviewTab";
import { WalletRpcTab } from "./WalletRpcTab";
import {
  canRemoveWallet,
  formatSolFromLamports,
  isPublicSolanaRpc,
  normalizeClusterChoice,
  rpcProviderLabel,
  solToLamportsString,
} from "./wallet-helpers";

export function WalletLimitsTab({
  wallet,
  wallets,
  agents = [],
  defaultRpc,
  balance,
  rawKeyExportAllowed: _rawKeyExportAllowed = false,
  busy,
  t,
  onSavePolicy,
  onSaveConnections,
  onSaveMining,
  onSaveRpc,
  onResetToDefaultRpc,
  onOpenGlobalRpc,
  onTestConnection,
  onPlanSweep,
  onPrepareSweep,
  onToggleFreeze: _onToggleFreeze,
  onOpenBackup,
  onOpenExportKey: _onOpenExportKey,
  onFetchRemovalPreflight,
  onDrainWallet,
  onArchiveWallet,
  onUnarchiveWallet,
  onDeleteWallet,
}: {
  wallet: SolanaWallet;
  wallets: SolanaWallet[];
  agents?: { id: string; name: string }[];
  defaultRpc?: WalletRPCStatus | null;
  balance?: WalletBalanceResult;
  rawKeyExportAllowed?: boolean;
  busy: boolean;
  t: (key: string) => string;
  onSavePolicy: (nextPolicy: WalletPolicy) => Promise<void>;
  onSaveConnections?: (next: WalletConnections) => Promise<void>;
  onSaveMining?: (draft: MiningDraft) => Promise<void>;
  onSaveRpc: (primaryUrl: string, fallbackUrl: string) => Promise<boolean>;
  onResetToDefaultRpc?: () => Promise<boolean>;
  onOpenGlobalRpc?: () => void;
  onTestConnection: () => Promise<void>;
  onPlanSweep?: () => Promise<SweepPlan | null>;
  onPrepareSweep?: () => Promise<void>;
  onToggleFreeze: () => Promise<void>;
  onOpenBackup: () => void;
  onOpenExportKey?: () => void;
  onFetchRemovalPreflight?: (
    walletId: string,
  ) => Promise<WalletRemovalPreflight | null>;
  onDrainWallet?: (
    target: SolanaWallet,
  ) => Promise<WalletRemovalPreflight | null>;
  onArchiveWallet?: (target: SolanaWallet) => Promise<boolean>;
  onUnarchiveWallet?: (target: SolanaWallet) => Promise<boolean>;
  onDeleteWallet: (
    ackFundedDelete?: boolean,
    removalDigest?: string,
  ) => Promise<void>;
}) {
  const [maxPerTxSol, setMaxPerTxSol] = useState("5");
  const [maxDailySol, setMaxDailySol] = useState("25");
  const [autoClaim, setAutoClaim] = useState(true);
  const [autoStakeWensat, setAutoStakeWensat] = useState(false);

  // Tasks & AI automation bindings (Trading / AI & Bots)
  const [connDraft, setConnDraft] = useState<WalletConnections>(
    wallet.connections,
  );

  // Auto-Sweep state
  const [sweepEnabled, setSweepEnabled] = useState(false);
  const [sweepDest, setSweepDest] = useState("");
  const [sweepTriggerSol, setSweepTriggerSol] = useState("2");
  const [sweepReserveSol, setSweepReserveSol] = useState("0.1");
  const [sweepPct, setSweepPct] = useState(100);
  const [sweepTokens, setSweepTokens] = useState(false);
  const [sweepPreview, setSweepPreview] = useState<SweepPlan | null>(null);

  // Vault-only optional recipient allowlist
  const [destText, setDestText] = useState("");

  // Manage Wallet / Remove preflight
  const [confirmRemove, setConfirmRemove] = useState(false);
  const [preflight, setPreflight] = useState<WalletRemovalPreflight | null>(
    null,
  );
  const [preflightLoading, setPreflightLoading] = useState(false);
  const [backupConfirmed, setBackupConfirmed] = useState(false);
  const [ackFundedDelete, setAckFundedDelete] = useState(false);

  useEffect(() => {
    const p = wallet.policy;
    setMaxPerTxSol(formatSolFromLamports(p.solCap.maxPerTxRaw));
    setMaxDailySol(formatSolFromLamports(p.solCap.maxDailyRaw));
    setAutoClaim(p.mining?.autoClaim ?? true);
    setAutoStakeWensat(Boolean(p.mining?.autoStakeWensat));
    setConnDraft(wallet.connections);

    const sw = p.sweep;
    setSweepEnabled(Boolean(sw?.enabled));
    setSweepDest(sw?.destination ?? "");
    setSweepTriggerSol(
      sw?.triggerAboveLamports && Number(sw.triggerAboveLamports) > 0
        ? formatSolFromLamports(sw.triggerAboveLamports)
        : "2",
    );
    setSweepReserveSol(
      sw?.keepReserveLamports && Number(sw.keepReserveLamports) > 0
        ? formatSolFromLamports(sw.keepReserveLamports)
        : "0.1",
    );
    setSweepPct(sw?.sweepPercent || 100);
    setSweepTokens(Boolean(sw?.sweepTokens));
    setSweepPreview(null);

    setDestText((p.destinations ?? []).join("\n"));
    setConfirmRemove(false);
    setPreflight(null);
    setPreflightLoading(false);
    setAckFundedDelete(false);
    setBackupConfirmed(false);
  }, [
    wallet.id,
    wallet.policy.policyHash,
    wallet.updatedAt,
    wallet.policy,
    wallet.connections,
  ]);

  const isWatch = wallet.role === "watch";
  const isVault = wallet.role === "vault";
  const isMining = wallet.role === "mining";
  const mining = wallet.policy.mining;
  const passwordless = !!mining?.allowPasswordlessSessions;
  const isAgent = wallet.role === "agent";
  const isTrading = wallet.role === "trading";
  const isPolicyCappedAuto = !isVault && !isWatch;
  const otherWallets = wallets.filter((w) => w.id !== wallet.id);

  function buildCleanPolicy(opts?: { destinations?: string[] }): WalletPolicy {
    const p = wallet.policy;
    const effectiveApproval: ApprovalMode = isPolicyCappedAuto
      ? "bounded_auto"
      : "manual_review";
    return {
      ...p,
      approvalMode: effectiveApproval,
      autoApproveMaxUsd: 0,
      autoConfirmManual: isPolicyCappedAuto,
      allowAnySwapToken: true,
      allowBridgeDeposits: isTrading,
      allowOwnerAnyDestination: true,
      allowOwnerCapOverride: true,
      minReserveLamports: "0",
      maxDailyUsd: 0,
      maxWeeklyUsd: 0,
      dailyLossCapUsd: 0,
      maxSlippageBps: Math.max(2500, p.maxSlippageBps || 0),
      blockFreezeAuthority: false,
      solCap: {
        ...p.solCap,
        maxPerTxRaw: isVault ? "0" : solToLamportsString(maxPerTxSol),
        maxDailyRaw: isVault ? "0" : solToLamportsString(maxDailySol),
      },
      mining: isMining
        ? {
            cluster:
              p.mining?.cluster ?? normalizeClusterChoice(wallet.rpc.cluster),
            maxSolPerRoundLamports: solToLamportsString(maxPerTxSol || "0.5"),
            maxDailySolLamports: solToLamportsString(maxDailySol || "5"),
            allowedStrategies: p.mining?.allowedStrategies ?? [],
            allowPasswordlessSessions: p.mining?.allowPasswordlessSessions,
            autoClaim,
            autoStakeWensat,
            allowFallbackCrank: Boolean(p.mining?.allowFallbackCrank),
            allowMainnet: Boolean(p.mining?.allowMainnet),
          }
        : p.mining,
      sweep: sweepEnabled
        ? {
            enabled: true,
            destination: sweepDest.trim(),
            triggerAboveLamports: solToLamportsString(sweepTriggerSol || "2"),
            keepReserveLamports: solToLamportsString(sweepReserveSol || "0.1"),
            sweepPercent: sweepPct,
            sweepTokens,
          }
        : undefined,
      destinations:
        opts?.destinations ??
        (isVault
          ? destText
              .split(/[\n,]+/)
              .map((s) => s.trim())
              .filter(Boolean)
          : p.destinations),
    };
  }

  async function handleSaveLimits() {
    if (isMining && onSaveMining) {
      await onSaveMining({
        maxPerRoundSol: maxPerTxSol || "0.5",
        maxDailySol: maxDailySol || "5",
        autoClaim,
        autoStakeWensat,
        allowFallbackCrank: Boolean(wallet.policy.mining?.allowFallbackCrank),
      });
      return;
    }
    await onSavePolicy(buildCleanPolicy());
  }

  async function handleSaveAutomation() {
    if (!onSaveConnections) return;
    await onSaveConnections({
      ...connDraft,
      allowTradeManual: true,
      allowedVenues: ["solana"],
    });
  }

  async function refreshPreflight() {
    if (!onFetchRemovalPreflight) return;
    setAckFundedDelete(false);
    setBackupConfirmed(false);
    setPreflight(null);
    setPreflightLoading(true);
    try {
      const pf = await onFetchRemovalPreflight(wallet.id);
      if (pf?.walletId === wallet.id) setPreflight(pf);
    } finally {
      setPreflightLoading(false);
    }
  }

  const connDirty =
    JSON.stringify(connDraft) !== JSON.stringify(wallet.connections);
  const rpcHostShort = wallet.rpc.configured
    ? rpcProviderLabel(wallet.rpc.host).includes("helius")
      ? "Helius"
      : isPublicSolanaRpc(wallet.rpc.host)
        ? t("Public RPC")
        : rpcProviderLabel(wallet.rpc.host)
    : t("Not set");
  const rpcSummaryText = wallet.rpc.usingDefaultRpc
    ? `${t("Default")} · ${rpcHostShort}`
    : `${t("Custom")} · ${rpcHostShort}`;
  const sweepDirty =
    sweepEnabled !== Boolean(wallet.policy.sweep?.enabled) || sweepEnabled;
  const allowlistCount = destText
    .split(/[\n,]+/)
    .map((s) => s.trim())
    .filter(Boolean).length;

  return (
    <div className="wt-wtab-stack">
      {/* 1. Primary Role Card */}
      {isVault ? (
        <section className="wt-wcard" aria-label={t("Vault Protection")}>
          <div className="wt-wcard-head">
            <div className="wt-wcard-title">
              <ShieldCheck size={15} aria-hidden="true" />
              <h3>{t("Vault Protection")}</h3>
            </div>
            <span className="f-pill f-mono">{t("Manual")}</span>
          </div>
          <p className="wt-wmeta-note">
            {t(
              "Cold storage · Owner password required for every send · Blocked from bots.",
            )}
          </p>
        </section>
      ) : !isWatch ? (
        <section className="wt-wcard" aria-label={t("Spending limits")}>
          <div className="wt-wcard-head">
            <div className="wt-wcard-title">
              <ShieldCheck size={15} aria-hidden="true" />
              <h3>
                {isMining
                  ? t("Mining Caps")
                  : isAgent
                    ? t("Bot Spend Caps")
                    : t("Quick-Trade Caps")}
              </h3>
            </div>
            <span
              className="wt-exec-badge"
              aria-label={t("Automatic (Policy-Capped)")}
              data-tooltip={`${t("Execution")}: ${t("Automatic (Policy-Capped)")}`}
              data-tooltip-align="right"
            >
              <Zap size={13} aria-hidden="true" />
            </span>
          </div>

          <div className="wt-form-stack">
            <div className="wt-limits-pair">
              <label className="wt-field">
                <span>
                  {isMining
                    ? t("Max per round (SOL)")
                    : isAgent
                      ? t("Max per trade (SOL)")
                      : t("1-click max (SOL)")}
                </span>
                <input
                  value={maxPerTxSol}
                  onChange={(e) => setMaxPerTxSol(e.target.value)}
                />
              </label>
              <label className="wt-field">
                <span>{t("Daily limit (SOL)")}</span>
                <input
                  value={maxDailySol}
                  onChange={(e) => setMaxDailySol(e.target.value)}
                />
              </label>
            </div>

            {isMining && (
              <div className="wt-toggle-list">
                <label className="wt-toggle-row">
                  <span>{t("Auto-claim settled rewards")}</span>
                  <input
                    type="checkbox"
                    checked={autoClaim}
                    onChange={(e) => setAutoClaim(e.target.checked)}
                  />
                </label>
                <label className="wt-toggle-row">
                  <span>{t("Auto-stake mined rewards")}</span>
                  <input
                    type="checkbox"
                    checked={autoStakeWensat}
                    onChange={(e) => setAutoStakeWensat(e.target.checked)}
                  />
                </label>
                {mining?.cluster === "devnet" &&
                  wallet.custody === "native_signer" && (
                    <label className="wt-toggle-row">
                      <span>
                        {t("Passwordless mining schedules")}
                        <small style={{ display: "block" }}>
                          {t(
                            "Devnet only. Start schedules within saved limits. Changing the policy stops future entries in these schedules.",
                          )}
                        </small>
                      </span>
                      <input
                        type="checkbox"
                        aria-label={t("Passwordless mining schedules")}
                        checked={passwordless}
                        disabled={
                          busy ||
                          (!passwordless &&
                            (wallet.policy.approvalMode !== "bounded_auto" ||
                              wallet.policy.frozen ||
                              wallet.policy.draining ||
                              wallet.policy.archived))
                        }
                        onChange={(e) =>
                          void onSavePolicy({
                            ...wallet.policy,
                            mining: {
                              ...mining,
                              allowPasswordlessSessions: e.target.checked,
                            },
                          })
                        }
                      />
                    </label>
                  )}
              </div>
            )}

            <div className="wt-wcard-foot">
              <span className="wt-wmeta-note">
                {isAgent
                  ? t("Swaps & orders only · Bots cannot withdraw")
                  : isTrading
                    ? t("Larger trades prompt password")
                    : t("Applied to autonomous rounds")}
              </span>
              <button
                type="button"
                className="wt-btn-rose-sm"
                disabled={busy}
                onClick={() => void handleSaveLimits()}
              >
                {t("Save limits")}
              </button>
            </div>
          </div>
        </section>
      ) : null}

      {/* 2. Compact Controls & Drawers */}
      <section
        className="wt-wcard wt-wcontrols-card"
        aria-label={t("Wallet Safety")}
      >
        <div className="wt-form-stack">
          {/* Tasks & AI Automation (Trading / AI & Bots) */}
          {(isTrading || isAgent) && onSaveConnections && (
            <div className="wt-wdrawer-box">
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

              {(isAgent || connDraft.allowTradeBots || connDirty) && (
                <div className="wt-form-stack wt-wadv-body">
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

                  {connDirty && (
                    <div className="wt-wcard-foot">
                      <span className="wt-wmeta-note">
                        {t("Unsaved changes")}
                      </span>
                      <button
                        type="button"
                        className="wt-btn-soft"
                        disabled={busy}
                        onClick={() => void handleSaveAutomation()}
                      >
                        {t("Save")}
                      </button>
                    </div>
                  )}
                </div>
              )}
            </div>
          )}

          {/* Auto-Sweep to Vault (non-Vault, non-Watch) */}
          {!isWatch && !isVault && (
            <div className="wt-wdrawer-box">
              <label className="wt-toggle-row">
                <span>{t("Auto-sweep excess to Vault")}</span>
                <input
                  type="checkbox"
                  checked={sweepEnabled}
                  onChange={(e) => setSweepEnabled(e.target.checked)}
                />
              </label>

              {sweepEnabled && (
                <div className="wt-form-stack wt-wadv-body">
                  <label className="wt-field">
                    <span>{t("Sweep destination")}</span>
                    <input
                      value={sweepDest}
                      onChange={(e) => setSweepDest(e.target.value)}
                      placeholder={t("Choose a Vault wallet or paste address")}
                    />
                  </label>

                  {otherWallets.length > 0 && (
                    <div className="wt-preset-chips">
                      {otherWallets.map((w) => (
                        <button
                          key={w.id}
                          type="button"
                          aria-pressed={
                            sweepDest === w.handle || sweepDest === w.publicKey
                          }
                          onClick={() => setSweepDest(w.handle || w.publicKey)}
                        >
                          {`${w.name}${w.role === "vault" ? " (Vault)" : ""}`}
                        </button>
                      ))}
                    </div>
                  )}

                  <div className="wt-limits-pair">
                    <label className="wt-field">
                      <span>{t("Trigger above (SOL)")}</span>
                      <input
                        value={sweepTriggerSol}
                        onChange={(e) => setSweepTriggerSol(e.target.value)}
                        placeholder="2"
                      />
                    </label>
                    <label className="wt-field">
                      <span>{t("Keep in wallet (SOL)")}</span>
                      <input
                        value={sweepReserveSol}
                        onChange={(e) => setSweepReserveSol(e.target.value)}
                        placeholder="0.1"
                      />
                    </label>
                  </div>

                  <div className="wt-field">
                    <span>{`${t("Sweep amount")}: ${sweepPct}%`}</span>
                    <div className="wt-preset-chips">
                      {[25, 50, 75, 100].map((pct) => (
                        <button
                          key={pct}
                          type="button"
                          aria-pressed={sweepPct === pct}
                          onClick={() => setSweepPct(pct)}
                        >
                          {`${pct}%`}
                        </button>
                      ))}
                    </div>
                  </div>

                  <label className="wt-toggle-row">
                    <span>{t("Also sweep earned tokens (WENSAT / USDC)")}</span>
                    <input
                      type="checkbox"
                      checked={sweepTokens}
                      onChange={(e) => setSweepTokens(e.target.checked)}
                    />
                  </label>

                  {sweepPreview && (
                    <div className="wt-review-box">
                      <div className="wt-review-kv">
                        <span>{t("Eligible")}</span>
                        <strong>
                          {sweepPreview.eligible
                            ? `${sweepPreview.sweepSol} SOL`
                            : t("Below trigger")}
                        </strong>
                      </div>
                      {sweepPreview.destinationLabel && (
                        <div className="wt-review-kv">
                          <span>{t("Destination")}</span>
                          <strong>{sweepPreview.destinationLabel}</strong>
                        </div>
                      )}
                      {sweepPreview.reason && (
                        <span className="wt-wmeta-note">
                          {sweepPreview.reason}
                        </span>
                      )}
                    </div>
                  )}

                  <div className="wt-wcard-foot">
                    <div className="wt-wcard-actions">
                      {onPlanSweep && (
                        <button
                          type="button"
                          className="wt-btn-soft"
                          disabled={busy || !wallet.policy.sweep?.enabled}
                          onClick={async () => {
                            const plan = await onPlanSweep();
                            if (plan) setSweepPreview(plan);
                          }}
                        >
                          {t("Preview sweep")}
                        </button>
                      )}
                      {onPrepareSweep && sweepPreview?.eligible && (
                        <button
                          type="button"
                          className="wt-btn-rose-sm"
                          disabled={busy}
                          onClick={() => void onPrepareSweep()}
                        >
                          {t("Sweep now")}
                        </button>
                      )}
                    </div>
                    <button
                      type="button"
                      className="wt-btn-soft"
                      disabled={busy}
                      onClick={() => void onSavePolicy(buildCleanPolicy())}
                    >
                      {t("Save")}
                    </button>
                  </div>
                </div>
              )}
              {!sweepEnabled && sweepDirty && (
                <div className="wt-wcard-foot wt-wadv-body">
                  <span className="wt-wmeta-note">
                    {t("Auto-sweep disabled")}
                  </span>
                  <button
                    type="button"
                    className="wt-btn-soft"
                    disabled={busy}
                    onClick={() => void onSavePolicy(buildCleanPolicy())}
                  >
                    {t("Save")}
                  </button>
                </div>
              )}
            </div>
          )}

          {/* Optional Recipient Allowlist — Vault Cold Storage ONLY */}
          {isVault && (
            <details className="wt-wadv">
              <summary className="wt-wadv-summary">
                <span className="wt-wadv-title">
                  <ChevronRight
                    size={13}
                    className="wt-wadv-chev"
                    aria-hidden="true"
                  />
                  <span>{t("Recipient Allowlist")}</span>
                </span>
                <span className="wt-wadv-meta">
                  {allowlistCount > 0 ? `${allowlistCount}` : t("Open")}
                </span>
              </summary>
              <div className="wt-form-stack wt-wadv-body">
                <label className="wt-field">
                  <span className="wt-field-help-head">
                    <span>{t("Allowed recipients")}</span>
                    <span
                      className="wt-help-icon"
                      role="img"
                      aria-label={t(
                        "Optional: leave empty to allow owner-confirmed sends to any address, or list addresses to restrict Vault withdrawals.",
                      )}
                      data-tooltip={t(
                        "Optional: leave empty to allow owner-confirmed sends to any address, or list addresses to restrict Vault withdrawals.",
                      )}
                    >
                      <CircleHelp size={12} aria-hidden="true" />
                    </span>
                  </span>
                  <textarea
                    rows={2}
                    value={destText}
                    onChange={(e) => setDestText(e.target.value)}
                    placeholder={t("Paste @wallet:handle or Solana address")}
                  />
                </label>
                {otherWallets.length > 0 && (
                  <div className="wt-preset-chips">
                    {otherWallets.map((w) => {
                      const token = w.handle || w.publicKey;
                      return (
                        <button
                          key={w.id}
                          type="button"
                          onClick={() =>
                            setDestText((prev) =>
                              prev.includes(token) || prev.includes(w.publicKey)
                                ? prev
                                : [prev, token].filter(Boolean).join("\n"),
                            )
                          }
                        >
                          {`+ ${w.handle || w.name}`}
                        </button>
                      );
                    })}
                  </div>
                )}
                <div className="wt-wcard-foot">
                  <span />
                  <button
                    type="button"
                    className="wt-btn-soft"
                    disabled={busy}
                    onClick={() => void onSavePolicy(buildCleanPolicy())}
                  >
                    {t("Save")}
                  </button>
                </div>
              </div>
            </details>
          )}

          {/* RPC Endpoint (collapsed by default) */}
          <details className="wt-wadv">
            <summary className="wt-wadv-summary">
              <span className="wt-wadv-title">
                <ChevronRight
                  size={13}
                  className="wt-wadv-chev"
                  aria-hidden="true"
                />
                <span>{t("RPC Endpoint")}</span>
              </span>
              <span className="wt-wadv-meta f-mono">{rpcSummaryText}</span>
            </summary>
            <div className="wt-wadv-body">
              <WalletRpcTab
                compact
                wallet={wallet}
                defaultRpc={defaultRpc}
                balance={balance}
                busy={busy}
                t={t}
                onSaveRpc={onSaveRpc}
                onResetToDefaultRpc={onResetToDefaultRpc}
                onOpenGlobalRpc={onOpenGlobalRpc}
                onTestConnection={onTestConnection}
              />
            </div>
          </details>

          {/* Manage Wallet (Drain / Archive / Remove — open automatically when draining or archived) */}
          <details
            className="wt-wadv"
            open={
              wallet.policy.draining ||
              wallet.policy.archived ||
              confirmRemove ||
              undefined
            }
          >
            <summary className="wt-wadv-summary">
              <span className="wt-wadv-title">
                <ChevronRight
                  size={13}
                  className="wt-wadv-chev"
                  aria-hidden="true"
                />
                <span>{t("Manage Wallet")}</span>
              </span>
              {wallet.policy.draining ? (
                <span className="f-pill is-warn">{t("Draining")}</span>
              ) : wallet.policy.archived ? (
                <span className="f-pill">{t("Archived")}</span>
              ) : null}
            </summary>

            <div className="wt-form-stack wt-wadv-body">
              {wallet.policy.draining && !wallet.policy.archived && (
                <div className="wt-preflight-box" role="status">
                  <strong>{t("Draining")}</strong>
                  <p>
                    {t(
                      "New rounds paused while active claims and rent reclaim finish.",
                    )}
                  </p>
                  {preflight && (
                    <p className="wt-wmeta-note">
                      {(preflight.deleteBlockingReasons ?? []).length > 0
                        ? preflight.deleteBlockingReasons.join(" · ")
                        : t(
                            "Before permanent removal, confirm you can restore this wallet from your backup.",
                          )}
                    </p>
                  )}
                  <div className="wt-wsafety-actions">
                    <button
                      type="button"
                      className="wt-btn-soft"
                      data-testid="wallet-resume-drain-btn"
                      disabled={busy}
                      onClick={() =>
                        void onSavePolicy({ ...wallet.policy, draining: false })
                      }
                    >
                      <span>{t("Resume")}</span>
                    </button>
                    {onFetchRemovalPreflight && (
                      <button
                        type="button"
                        className="wt-btn-soft"
                        disabled={busy || preflightLoading}
                        onClick={() => void refreshPreflight()}
                      >
                        {preflightLoading ? t("Checking…") : t("Check")}
                      </button>
                    )}
                  </div>
                </div>
              )}

              <div className="wt-wsafety-actions">
                {wallet.role === "mining" &&
                  !wallet.policy.draining &&
                  !wallet.policy.archived &&
                  onDrainWallet && (
                    <button
                      type="button"
                      className="wt-btn-soft"
                      title={t("Retire / Drain")}
                      disabled={busy}
                      onClick={() =>
                        void onDrainWallet(wallet).then((pf) => {
                          if (pf?.walletId === wallet.id) setPreflight(pf);
                        })
                      }
                    >
                      <span>{t("Drain")}</span>
                    </button>
                  )}

                {wallet.policy.archived && onUnarchiveWallet && (
                  <button
                    type="button"
                    className="wt-btn-soft"
                    title={t("Restore wallet")}
                    disabled={busy}
                    onClick={() => void onUnarchiveWallet(wallet)}
                  >
                    <span>{t("Restore")}</span>
                  </button>
                )}

                {!confirmRemove ? (
                  <button
                    type="button"
                    className="wt-btn-soft is-danger"
                    title={t("Remove wallet")}
                    disabled={busy}
                    onClick={() => {
                      setConfirmRemove(true);
                      setAckFundedDelete(false);
                      setBackupConfirmed(false);
                      void refreshPreflight();
                    }}
                  >
                    <Trash2 size={13} aria-hidden="true" />
                    <span>{t("Remove")}</span>
                  </button>
                ) : (
                  <div className="wt-preflight-box wt-wconfirm-stack">
                    {preflightLoading ? (
                      <p className="wt-wmeta-note">
                        {t("Checking wallet status…")}
                      </p>
                    ) : preflight ? (
                      <>
                        {(preflight.deleteBlockingReasons ?? []).length > 0 ? (
                          <ul className="wt-preflight-reasons">
                            {(preflight.deleteBlockingReasons ?? []).map(
                              (reason) => (
                                <li key={reason}>{reason}</li>
                              ),
                            )}
                          </ul>
                        ) : null}
                        {wallet.custody === "native_signer" &&
                          preflight.balanceVerified &&
                          (preflight.recoveryExported &&
                          preflight.removalDigest ? (
                            <label className="wt-toggle-row">
                              <span>
                                {t("I can restore this wallet from my backup")}
                              </span>
                              <input
                                type="checkbox"
                                checked={backupConfirmed}
                                onChange={(e) =>
                                  setBackupConfirmed(e.target.checked)
                                }
                              />
                            </label>
                          ) : (
                            <button
                              type="button"
                              className="wt-btn-soft-sm"
                              onClick={onOpenBackup}
                            >
                              {t("Export encrypted backup")}
                            </button>
                          ))}
                        {preflight.balanceVerified &&
                          preflight.removalDigest &&
                          preflight.canArchive &&
                          !preflight.canDelete && (
                            <label className="wt-toggle-row">
                              <span>
                                {t(
                                  "Confirm permanent remove despite remaining SOL/token balance",
                                )}
                              </span>
                              <input
                                type="checkbox"
                                checked={ackFundedDelete}
                                onChange={(e) =>
                                  setAckFundedDelete(e.target.checked)
                                }
                              />
                            </label>
                          )}
                      </>
                    ) : null}

                    <div className="wt-wconfirm-inline">
                      {!wallet.policy.archived && onArchiveWallet && (
                        <button
                          type="button"
                          className="wt-btn-soft"
                          disabled={
                            busy || (preflight ? !preflight.canArchive : false)
                          }
                          onClick={() => void onArchiveWallet(wallet)}
                        >
                          {t("Archive wallet")}
                        </button>
                      )}
                      <button
                        type="button"
                        className="wt-btn-rose-sm"
                        disabled={
                          busy ||
                          preflightLoading ||
                          !canRemoveWallet(wallet, preflight, {
                            backupConfirmed,
                            ackFundedDelete,
                          })
                        }
                        onClick={() =>
                          void onDeleteWallet(
                            ackFundedDelete,
                            preflight?.removalDigest,
                          )
                        }
                      >
                        {t("Confirm remove")}
                      </button>
                      <button
                        type="button"
                        className="wt-btn-soft"
                        disabled={busy}
                        onClick={() => {
                          setConfirmRemove(false);
                          setAckFundedDelete(false);
                          setBackupConfirmed(false);
                        }}
                      >
                        {t("Cancel")}
                      </button>
                    </div>
                  </div>
                )}
              </div>
            </div>
          </details>
        </div>
      </section>
    </div>
  );
}
