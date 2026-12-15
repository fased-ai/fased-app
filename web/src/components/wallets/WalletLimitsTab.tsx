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
  MainnetLiveStatus,
  SolanaWallet,
  SweepPlan,
  WalletBalanceResult,
  WalletPolicy,
  WalletRemovalPreflight,
  WalletRPCStatus,
} from "../../wallets";
import type { MiningDraft } from "./WalletOverviewTab";
import { WalletRpcTab } from "./WalletRpcTab";
import {
  CORE_SOLANA_PROGRAMS,
  DEFI_SOLANA_PROGRAMS,
  formatSolFromLamports,
  isPublicSolanaRpc,
  JUPITER_V6_PROGRAM_ID,
  normalizeClusterChoice,
  rpcProviderLabel,
  solToLamportsString,
} from "./wallet-helpers";

const CAPABILITY_GROUPS = [
  {
    id: "swaps",
    label: "Swaps & Orders",
    hint: "Allow instant swaps, limit/trigger, and recurring DCA orders",
    ops: [
      "jupiter.swap",
      "jupiter.trigger",
      "jupiter.triggerV1",
      "jupiter.recurringV1",
      "trade.order",
    ],
  },
  {
    id: "defi",
    label: "DeFi & Staking",
    hint: "Allow deposits, withdrawals, LP, and staking",
    ops: [
      "solana.defi.deposit",
      "solana.defi.withdraw",
      "solana.defi.claim",
      "solana.defi.stake",
      "solana.defi.supply",
    ],
  },
  {
    id: "transfers",
    label: "External Transfers",
    hint: "Allow sending SOL and tokens to other addresses",
    ops: ["solana.nativeTransfer", "solana.splTransferChecked"],
  },
] as const;

export function WalletLimitsTab({
  wallet,
  wallets,
  defaultRpc,
  balance,
  rawKeyExportAllowed: _rawKeyExportAllowed = false,
  mainnetLive: _mainnetLive = null,
  busy,
  t,
  onEnableMainnetLive: _onEnableMainnetLive,
  onSavePolicy,
  onSaveMining,
  onSaveRpc,
  onResetToDefaultRpc,
  onOpenGlobalRpc,
  onTestConnection,
  onPlanSweep,
  onPrepareSweep,
  onToggleFreeze: _onToggleFreeze,
  onOpenBackup: _onOpenBackup,
  onOpenExportKey: _onOpenExportKey,
  onFetchRemovalPreflight,
  onDrainWallet,
  onArchiveWallet,
  onUnarchiveWallet,
  onDeleteWallet,
}: {
  wallet: SolanaWallet;
  wallets: SolanaWallet[];
  defaultRpc?: WalletRPCStatus | null;
  balance?: WalletBalanceResult;
  rawKeyExportAllowed?: boolean;
  mainnetLive?: MainnetLiveStatus | null;
  busy: boolean;
  t: (key: string) => string;
  onEnableMainnetLive?: () => Promise<void>;
  onSavePolicy: (nextPolicy: WalletPolicy) => Promise<void>;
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
  onDeleteWallet: (ackFundedDelete?: boolean) => Promise<void>;
}) {
  const [draft, setDraft] = useState<WalletPolicy>(wallet.policy);
  const [maxPerTxSol, setMaxPerTxSol] = useState("0");
  const [minPerTxSol, setMinPerTxSol] = useState("");
  const [maxDailySol, setMaxDailySol] = useState("0");
  const [minReserveSol, setMinReserveSol] = useState("");
  const [autoMaxUsd, setAutoMaxUsd] = useState("");
  const [maxDailyUsd, setMaxDailyUsd] = useState("");
  const [maxWeeklyUsd, setMaxWeeklyUsd] = useState("");
  const [dailyLossUsd, setDailyLossUsd] = useState("");
  const [maxTxHour, setMaxTxHour] = useState("");
  const [maxTxDay, setMaxTxDay] = useState("");
  const [slippagePct, setSlippagePct] = useState("0.5");
  const [blockFreezeAuth, setBlockFreezeAuth] = useState(false);
  const [allowAnySwapToken, setAllowAnySwapToken] = useState(false);
  const [allowBridgeDeposits, setAllowBridgeDeposits] = useState(false);
  const [minOrganicScore, setMinOrganicScore] = useState("");

  // Auto-Sweep state
  const [sweepEnabled, setSweepEnabled] = useState(false);
  const [sweepDest, setSweepDest] = useState("");
  const [sweepTriggerSol, setSweepTriggerSol] = useState("2");
  const [sweepReserveSol, setSweepReserveSol] = useState("0.1");
  const [sweepPct, setSweepPct] = useState(100);
  const [sweepTokens, setSweepTokens] = useState(false);
  const [sweepPreview, setSweepPreview] = useState<SweepPlan | null>(null);

  const [destText, setDestText] = useState("");
  const [autoClaim, setAutoClaim] = useState(true);
  const [autoStakeWensat, setAutoStakeWensat] = useState(false);
  const [confirmRemove, setConfirmRemove] = useState(false);
  const [preflight, setPreflight] = useState<WalletRemovalPreflight | null>(
    null,
  );
  const [preflightLoading, setPreflightLoading] = useState(false);
  const [ackFundedDelete, setAckFundedDelete] = useState(false);

  useEffect(() => {
    const p = wallet.policy;
    setDraft(p);
    setMaxPerTxSol(formatSolFromLamports(p.solCap.maxPerTxRaw));
    setMinPerTxSol(
      p.minPerTxLamports && Number(p.minPerTxLamports) > 0
        ? formatSolFromLamports(p.minPerTxLamports)
        : "",
    );
    setMaxDailySol(formatSolFromLamports(p.solCap.maxDailyRaw));
    setMinReserveSol(
      p.minReserveLamports && Number(p.minReserveLamports) > 0
        ? formatSolFromLamports(p.minReserveLamports)
        : "",
    );
    setAutoMaxUsd(p.autoApproveMaxUsd ? String(p.autoApproveMaxUsd) : "");
    setMaxDailyUsd(p.maxDailyUsd ? String(p.maxDailyUsd) : "");
    setMaxWeeklyUsd(p.maxWeeklyUsd ? String(p.maxWeeklyUsd) : "");
    setDailyLossUsd(p.dailyLossCapUsd ? String(p.dailyLossCapUsd) : "");
    setMaxTxHour(p.maxTxPerHour ? String(p.maxTxPerHour) : "");
    setMaxTxDay(p.maxTxPerDay ? String(p.maxTxPerDay) : "");
    setSlippagePct(p.maxSlippageBps ? String(p.maxSlippageBps / 100) : "0.5");
    setBlockFreezeAuth(Boolean(p.blockFreezeAuthority));
    setAllowAnySwapToken(Boolean(p.allowAnySwapToken));
    setAllowBridgeDeposits(Boolean(p.allowBridgeDeposits));
    setMinOrganicScore(p.minOrganicScore ? String(p.minOrganicScore) : "");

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
    setAutoClaim(p.mining?.autoClaim ?? true);
    setAutoStakeWensat(Boolean(p.mining?.autoStakeWensat));
    setConfirmRemove(false);
    setPreflight(null);
    setPreflightLoading(false);
    setAckFundedDelete(false);
  }, [wallet.id, wallet.policy.policyHash, wallet.updatedAt, wallet.policy]);

  const vaultLocked = wallet.role === "vault" || wallet.role === "watch";
  const isMining = wallet.role === "mining";
  const isPolicyCappedAuto = !vaultLocked;
  const otherWallets = wallets.filter((w) => w.id !== wallet.id);

  function parsePosNum(raw: string): number {
    const n = Number(raw);
    return Number.isFinite(n) && n > 0 ? n : 0;
  }

  function handleSave() {
    const slipBps = Math.max(
      1,
      Math.min(5000, Math.round((parsePosNum(slippagePct) || 0.5) * 100)),
    );
    const roundSolNum = Math.max(0.01, parsePosNum(maxPerTxSol) || 0.5);
    const effectiveApproval: ApprovalMode = isPolicyCappedAuto
      ? "bounded_auto"
      : "manual_review";
    const next: WalletPolicy = {
      ...draft,
      approvalMode: effectiveApproval,
      autoApproveMaxUsd: isPolicyCappedAuto
        ? Math.max(
            250,
            parsePosNum(autoMaxUsd),
            parsePosNum(maxDailyUsd),
            Math.round(roundSolNum * 1000),
          )
        : 0,
      autoConfirmManual: isPolicyCappedAuto,
      solCap: {
        ...draft.solCap,
        maxPerTxRaw: solToLamportsString(maxPerTxSol),
        maxDailyRaw: solToLamportsString(maxDailySol),
      },
      minPerTxLamports: minPerTxSol.trim()
        ? solToLamportsString(minPerTxSol)
        : "0",
      minReserveLamports: minReserveSol.trim()
        ? solToLamportsString(minReserveSol)
        : "0",
      maxDailyUsd: parsePosNum(maxDailyUsd),
      maxWeeklyUsd: parsePosNum(maxWeeklyUsd),
      dailyLossCapUsd: parsePosNum(dailyLossUsd),
      maxTxPerHour: Math.floor(parsePosNum(maxTxHour)),
      maxTxPerDay: Math.floor(parsePosNum(maxTxDay)),
      maxSlippageBps: slipBps,
      blockFreezeAuthority: blockFreezeAuth,
      allowAnySwapToken,
      allowBridgeDeposits,
      minOrganicScore: Math.min(100, parsePosNum(minOrganicScore)),
      mining: isMining
        ? {
            cluster:
              draft.mining?.cluster ??
              normalizeClusterChoice(wallet.rpc.cluster),
            maxSolPerRoundLamports: solToLamportsString(maxPerTxSol || "0.5"),
            maxDailySolLamports: solToLamportsString(maxDailySol || "5"),
            allowedStrategies: draft.mining?.allowedStrategies ?? [],
            autoClaim,
            autoStakeWensat,
            allowFallbackCrank: Boolean(draft.mining?.allowFallbackCrank),
            allowMainnet: Boolean(draft.mining?.allowMainnet),
          }
        : draft.mining,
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
      destinations: destText
        .split(/[\n,]+/)
        .map((s) => s.trim())
        .filter(Boolean),
      programs: (() => {
        const nextPrograms = new Set(draft.programs);
        const hasSwaps = CAPABILITY_GROUPS[0].ops.some((op) =>
          draft.operations.includes(op),
        );
        const hasDefi = CAPABILITY_GROUPS[1].ops.some((op) =>
          draft.operations.includes(op),
        );
        const hasTransfers = CAPABILITY_GROUPS[2].ops.some((op) =>
          draft.operations.includes(op),
        );
        if (hasSwaps || hasDefi || hasTransfers) {
          for (const p of CORE_SOLANA_PROGRAMS) nextPrograms.add(p);
        }
        if (hasSwaps) {
          nextPrograms.add(JUPITER_V6_PROGRAM_ID);
        }
        if (hasDefi) {
          for (const p of DEFI_SOLANA_PROGRAMS) nextPrograms.add(p);
        }
        return Array.from(nextPrograms);
      })(),
    };
    void onSavePolicy(next);
  }

  async function handleSaveLimits() {
    if (isMining && onSaveMining) {
      const prevReserve = wallet.policy.minReserveLamports ?? "0";
      const nextReserve = minReserveSol.trim()
        ? solToLamportsString(minReserveSol)
        : "0";
      if (nextReserve !== prevReserve) {
        handleSave();
        return;
      }
      await onSaveMining({
        maxPerRoundSol: maxPerTxSol || "0.5",
        maxDailySol: maxDailySol || "5",
        autoClaim,
        autoStakeWensat,
        allowFallbackCrank: Boolean(wallet.policy.mining?.allowFallbackCrank),
      });
      return;
    }
    handleSave();
  }

  async function refreshPreflight() {
    if (!onFetchRemovalPreflight) return;
    setPreflightLoading(true);
    try {
      const pf = await onFetchRemovalPreflight(wallet.id);
      if (pf) setPreflight(pf);
    } finally {
      setPreflightLoading(false);
    }
  }

  const enabledCapLabels = CAPABILITY_GROUPS.filter((g) =>
    g.ops.some((op) => draft.operations.includes(op)),
  ).map((g) =>
    g.id === "swaps"
      ? t("Swaps")
      : g.id === "defi"
        ? t("DeFi")
        : t("Transfers"),
  );
  const capSummaryText =
    enabledCapLabels.length > 0 ? enabledCapLabels.join(" · ") : t("None");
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

  return (
    <div className="wt-wtab-stack">
      {/* 1. Primary Spend Caps */}
      <section className="wt-wcard" aria-label={t("Spending limits")}>
        <div className="wt-wcard-head">
          <div className="wt-wcard-title">
            <ShieldCheck size={15} aria-hidden="true" />
            <h3>{t("Spend Caps")}</h3>
          </div>
          {isPolicyCappedAuto ? (
            <span
              className="wt-exec-badge"
              aria-label={t("Automatic (Policy-Capped)")}
              data-tooltip={`${t("Execution")}: ${t("Automatic (Policy-Capped)")}`}
              data-tooltip-align="right"
            >
              <Zap size={13} aria-hidden="true" />
            </span>
          ) : (
            <span className="f-pill f-mono">{t("Manual")}</span>
          )}
        </div>

        <div className="wt-form-stack">
          <div className={!vaultLocked ? "wt-limits-pair" : "wt-form-stack"}>
            {!vaultLocked && (
              <label className="wt-field">
                <span>
                  {isMining
                    ? t("Max per round (SOL)")
                    : t("Max per trade (SOL)")}
                </span>
                <input
                  value={maxPerTxSol}
                  onChange={(e) => setMaxPerTxSol(e.target.value)}
                />
              </label>
            )}
            <label className="wt-field">
              <span>{t("Daily limit (SOL)")}</span>
              <input
                value={maxDailySol}
                disabled={wallet.role === "watch"}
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
            </div>
          )}

          <div className="wt-wcard-foot">
            <span
              className="wt-help-icon"
              role="img"
              aria-label={t("Increasing limits asks for owner confirmation")}
              data-tooltip={t("Increasing limits asks for owner confirmation")}
            >
              <CircleHelp size={14} aria-hidden="true" />
            </span>
            <button
              type="button"
              className="wt-btn-rose-sm"
              disabled={busy || wallet.role === "watch"}
              onClick={() => void handleSaveLimits()}
            >
              {t("Save limits")}
            </button>
          </div>
        </div>
      </section>

      {/* 2. Collapsible Controls & Safety Drawers */}
      <section
        className="wt-wcard wt-wcontrols-card"
        aria-label={t("Wallet Safety")}
      >
        <div className="wt-form-stack">
          {/* Auto-Sweep to Vault */}
          {wallet.role !== "watch" && (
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
                          key={`sw-${w.id}`}
                          type="button"
                          aria-pressed={
                            sweepDest === w.handle || sweepDest === w.publicKey
                          }
                          onClick={() => setSweepDest(w.handle)}
                        >
                          {w.custody === "hardware_standard"
                            ? `${w.name} (${t("Hardware")})`
                            : w.name}
                        </button>
                      ))}
                    </div>
                  )}

                  <div className="wt-limits-pair">
                    <label className="wt-field">
                      <span>{t("Sweep SOL when above")}</span>
                      <input
                        value={sweepTriggerSol}
                        onChange={(e) => setSweepTriggerSol(e.target.value)}
                        placeholder="2"
                      />
                    </label>
                    <label className="wt-field">
                      <span>{t("Keep SOL reserve")}</span>
                      <input
                        value={sweepReserveSol}
                        onChange={(e) => setSweepReserveSol(e.target.value)}
                        placeholder="0.1"
                      />
                    </label>
                  </div>

                  <div className="wt-field">
                    <span>{t("Sweep percentage")}</span>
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
                    <span>
                      {t(
                        "Also sweep earned SPL / Token-2022 tokens (WENSAT, cbBTC, USDC)",
                      )}
                    </span>
                    <input
                      type="checkbox"
                      checked={sweepTokens}
                      onChange={(e) => setSweepTokens(e.target.checked)}
                    />
                  </label>
                </div>
              )}

              {sweepPreview && (
                <div className="wt-review-box wt-wadv-body">
                  <div className="wt-review-kv">
                    <span>{t("Destination")}</span>
                    <strong>{sweepPreview.destinationLabel || "—"}</strong>
                  </div>
                  <div className="wt-review-kv">
                    <span>{t("SOL to sweep")}</span>
                    <strong className="f-mono">{`${sweepPreview.sweepSol} SOL`}</strong>
                  </div>
                  {sweepPreview.tokenSweeps &&
                    sweepPreview.tokenSweeps.length > 0 && (
                      <div className="wt-review-kv">
                        <span>{t("Tokens to sweep")}</span>
                        <span className="f-mono">
                          {sweepPreview.tokenSweeps
                            .map(
                              (ts) =>
                                `${ts.amountHuman} ${ts.symbol || ts.mint.slice(0, 4)}`,
                            )
                            .join(", ")}
                        </span>
                      </div>
                    )}
                  {!sweepPreview.eligible && sweepPreview.reason && (
                    <span className="wt-wmeta-note">{sweepPreview.reason}</span>
                  )}
                  {sweepPreview.eligible && onPrepareSweep && (
                    <button
                      type="button"
                      className="wt-btn-rose-sm"
                      disabled={busy}
                      onClick={() => void onPrepareSweep()}
                    >
                      {t("Prepare Sweep")}
                    </button>
                  )}
                </div>
              )}

              {sweepDirty && (
                <div className="wt-wcard-foot wt-wadv-body">
                  {wallet.policy.sweep?.enabled && onPlanSweep ? (
                    <button
                      type="button"
                      className="wt-btn-soft"
                      disabled={busy}
                      onClick={() =>
                        void onPlanSweep().then((p) => setSweepPreview(p))
                      }
                    >
                      {t("Preview sweep")}
                    </button>
                  ) : (
                    <span />
                  )}
                  <button
                    type="button"
                    className="wt-btn-soft"
                    disabled={busy}
                    onClick={handleSave}
                  >
                    {t("Save")}
                  </button>
                </div>
              )}
            </div>
          )}

          {/* Permissions & Guardrails (collapsed by default) */}
          {wallet.role !== "watch" && (
            <details className="wt-wadv">
              <summary className="wt-wadv-summary">
                <span className="wt-wadv-title">
                  <ChevronRight
                    size={13}
                    className="wt-wadv-chev"
                    aria-hidden="true"
                  />
                  <span>{t("Permissions & Guardrails")}</span>
                </span>
                <span className="wt-wadv-meta">
                  {!isMining && !vaultLocked
                    ? capSummaryText
                    : `${minReserveSol || "0.05"} SOL`}
                </span>
              </summary>
              <div className="wt-form-stack wt-wadv-body">
                <label className="wt-field">
                  <span>{t("Min SOL reserve floor")}</span>
                  <input
                    value={minReserveSol}
                    onChange={(e) => setMinReserveSol(e.target.value)}
                    placeholder="0.05"
                  />
                </label>

                {!isMining && !vaultLocked && (
                  <>
                    <div className="wt-toggle-list">
                      {CAPABILITY_GROUPS.map((group) => {
                        const enabled = group.ops.some((op) =>
                          draft.operations.includes(op),
                        );
                        return (
                          <label key={group.id} className="wt-toggle-row">
                            <span className="wt-field-help-head">
                              <span>{t(group.label)}</span>
                              <span
                                className="wt-help-icon"
                                role="img"
                                aria-label={t(group.hint)}
                                data-tooltip={t(group.hint)}
                              >
                                <CircleHelp size={12} aria-hidden="true" />
                              </span>
                            </span>
                            <input
                              type="checkbox"
                              checked={enabled}
                              onChange={(e) => {
                                const checked = e.target.checked;
                                setDraft((prev) => ({
                                  ...prev,
                                  operations: checked
                                    ? Array.from(
                                        new Set([
                                          ...prev.operations,
                                          ...group.ops,
                                        ]),
                                      )
                                    : prev.operations.filter(
                                        (op) =>
                                          !(
                                            group.ops as readonly string[]
                                          ).includes(op),
                                      ),
                                }));
                              }}
                            />
                          </label>
                        );
                      })}
                      <label className="wt-toggle-row">
                        <span className="wt-field-help-head">
                          <span>{t("Bridge & private deposits")}</span>
                          <span
                            className="wt-help-icon"
                            role="img"
                            aria-label={t(
                              "OFF: allowlisted addresses only · ON: permit ephemeral quoted bridge and private-send deposit addresses (owner step-up still required)",
                            )}
                            data-tooltip={t(
                              "OFF: allowlisted addresses only · ON: permit ephemeral quoted bridge and private-send deposit addresses (owner step-up still required)",
                            )}
                          >
                            <CircleHelp size={12} aria-hidden="true" />
                          </span>
                        </span>
                        <input
                          type="checkbox"
                          checked={allowBridgeDeposits}
                          onChange={(e) =>
                            setAllowBridgeDeposits(e.target.checked)
                          }
                        />
                      </label>
                      <label className="wt-toggle-row">
                        <span className="wt-field-help-head">
                          <span>{t("Unverified tokens")}</span>
                          <span
                            className="wt-help-icon"
                            role="img"
                            aria-label={t(
                              "OFF: verified tokens only · ON: allow swapping any Solana mint",
                            )}
                            data-tooltip={t(
                              "OFF: verified tokens only · ON: allow swapping any Solana mint",
                            )}
                          >
                            <CircleHelp size={12} aria-hidden="true" />
                          </span>
                        </span>
                        <input
                          type="checkbox"
                          checked={allowAnySwapToken}
                          onChange={(e) =>
                            setAllowAnySwapToken(e.target.checked)
                          }
                        />
                      </label>
                      <label className="wt-toggle-row">
                        <span className="wt-field-help-head">
                          <span>{t("Block freezable tokens")}</span>
                          <span
                            className="wt-help-icon"
                            role="img"
                            aria-label={t(
                              "Blocks buying tokens whose creator can freeze your token account",
                            )}
                            data-tooltip={t(
                              "Blocks buying tokens whose creator can freeze your token account",
                            )}
                          >
                            <CircleHelp size={12} aria-hidden="true" />
                          </span>
                        </span>
                        <input
                          type="checkbox"
                          checked={blockFreezeAuth}
                          onChange={(e) => setBlockFreezeAuth(e.target.checked)}
                        />
                      </label>
                    </div>

                    <div className="wt-policy-grid">
                      <label className="wt-field">
                        <span>{t("Max slippage (%)")}</span>
                        <input
                          type="number"
                          min={0.01}
                          max={50}
                          step="0.1"
                          value={slippagePct}
                          onChange={(e) => setSlippagePct(e.target.value)}
                        />
                      </label>
                      <label className="wt-field">
                        <span>{t("Daily USD cap")}</span>
                        <input
                          type="number"
                          min={0}
                          step="10"
                          value={maxDailyUsd}
                          onChange={(e) => setMaxDailyUsd(e.target.value)}
                          placeholder="500"
                        />
                      </label>
                      <label className="wt-field">
                        <span>{t("Weekly USD cap")}</span>
                        <input
                          type="number"
                          min={0}
                          step="50"
                          value={maxWeeklyUsd}
                          onChange={(e) => setMaxWeeklyUsd(e.target.value)}
                          placeholder="2500"
                        />
                      </label>
                      <label className="wt-field">
                        <span>{t("Daily spend cap (USD)")}</span>
                        <input
                          type="number"
                          min={0}
                          step="10"
                          value={dailyLossUsd}
                          onChange={(e) => setDailyLossUsd(e.target.value)}
                          placeholder="250"
                        />
                      </label>
                      <label className="wt-field">
                        <span>{t("Max tx / hour")}</span>
                        <input
                          type="number"
                          min={0}
                          step="1"
                          value={maxTxHour}
                          onChange={(e) => setMaxTxHour(e.target.value)}
                          placeholder="20"
                        />
                      </label>
                      <label className="wt-field">
                        <span>{t("Max tx / day")}</span>
                        <input
                          type="number"
                          min={0}
                          step="1"
                          value={maxTxDay}
                          onChange={(e) => setMaxTxDay(e.target.value)}
                          placeholder="100"
                        />
                      </label>
                      <label className="wt-field">
                        <span>{t("Min per tx (SOL)")}</span>
                        <input
                          value={minPerTxSol}
                          onChange={(e) => setMinPerTxSol(e.target.value)}
                          placeholder="0"
                        />
                      </label>
                      <label className="wt-field">
                        <span>{t("Minimum Shield organic score (0-100)")}</span>
                        <input
                          type="number"
                          min={0}
                          max={100}
                          step="5"
                          value={minOrganicScore}
                          onChange={(e) => setMinOrganicScore(e.target.value)}
                          placeholder="0"
                        />
                      </label>
                    </div>

                    <label className="wt-field">
                      <span>{t("Allowed recipients")}</span>
                      <textarea
                        rows={2}
                        value={destText}
                        onChange={(e) => setDestText(e.target.value)}
                        placeholder={t(
                          "Paste @wallet:handle or Solana address",
                        )}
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
                                  prev.includes(token) ||
                                  prev.includes(w.publicKey)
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
                  </>
                )}

                <div className="wt-wcard-foot">
                  <span />
                  <button
                    type="button"
                    className="wt-btn-soft"
                    disabled={busy}
                    onClick={() => void handleSaveLimits()}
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
                        : t("Clear to archive or remove permanently.")}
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
                          if (pf) setPreflight(pf);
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
                        ) : (
                          <p className="wt-wmeta-note">
                            {t("Clear to archive or remove permanently.")}
                          </p>
                        )}
                        {preflight.canArchive && !preflight.canDelete && (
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
                          (preflight
                            ? !preflight.canDelete &&
                              !(preflight.canArchive && ackFundedDelete)
                            : false)
                        }
                        onClick={() => void onDeleteWallet(ackFundedDelete)}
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
