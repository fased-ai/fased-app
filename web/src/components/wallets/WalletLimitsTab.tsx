import { useEffect, useState } from "react";
import {
  ArrowRight,
  Download,
  KeyRound,
  LockKeyhole,
  ShieldCheck,
  Trash2,
} from "../../icons";
import type {
  ApprovalMode,
  CoreRequestOnly,
  PrivacyViewingKeyExport,
  SolanaWallet,
  SweepPlan,
  WalletBalanceResult,
  WalletPolicy,
  WalletRPCStatus,
} from "../../wallets";
import { PrivacyRingSection } from "./PrivacyRingSection";
import { WalletRpcTab } from "./WalletRpcTab";
import {
  approvalModeLabel,
  CORE_SOLANA_PROGRAMS,
  formatSolFromLamports,
  JUPITER_V6_PROGRAM_ID,
  solToLamportsString,
  SYSTEM_PROGRAM_ID,
} from "./wallet-helpers";

const MINING_OPS = [
  { id: "mining.wen.commit", label: "Mine" },
  { id: "mining.wen.reveal", label: "Reveal" },
  { id: "mining.wen.claim", label: "Claim SOL" },
  { id: "mining.wen.claim_sat", label: "Claim WENSAT" },
  { id: "mining.wen.claim_btc", label: "Claim BTC" },
  { id: "mining.wen.session", label: "Auto Sessions" },
  { id: "mining.wen.stake", label: "Stake" },
  { id: "mining.wen.activate_stake", label: "Activate Stake" },
  { id: "mining.wen.unstake", label: "Unstake" },
  { id: "mining.wen.claim_staking", label: "Claim Staking" },
  { id: "solana.nativeTransfer", label: "Send SOL" },
  { id: "solana.splTransferChecked", label: "Send Tokens" },
] as const;

const GENERAL_OPS = [
  { id: "solana.nativeTransfer", label: "Send SOL" },
  { id: "solana.splTransferChecked", label: "Send Tokens" },
  { id: "jupiter.swap", label: "Swap" },
  { id: "jupiter.trigger", label: "Limit Orders" },
  { id: "trade.order", label: "Trade" },
  { id: "solana.defi.deposit", label: "Deposit LP" },
  { id: "solana.defi.withdraw", label: "Withdraw LP" },
  { id: "solana.defi.claim", label: "Claim Fees" },
  { id: "solana.defi.stake", label: "Stake LST" },
  { id: "solana.defi.supply", label: "Supply Collateral" },
] as const;

export function WalletLimitsTab({
  core,
  wallet,
  wallets,
  defaultRpc,
  balance,
  rawKeyExportAllowed = false,
  busy,
  t,
  onSavePolicy,
  onSaveRpc,
  onResetToDefaultRpc,
  onOpenGlobalRpc,
  onTestConnection,
  onPlanSweep,
  onPrepareSweep,
  onToggleFreeze,
  onOpenBackup,
  onOpenExportKey,
  onExportViewingKey,
  onDeleteWallet,
}: {
  core?: CoreRequestOnly;
  wallet: SolanaWallet;
  wallets: SolanaWallet[];
  defaultRpc?: WalletRPCStatus | null;
  balance?: WalletBalanceResult;
  rawKeyExportAllowed?: boolean;
  busy: boolean;
  t: (key: string) => string;
  onSavePolicy: (nextPolicy: WalletPolicy) => Promise<void>;
  onSaveRpc: (primaryUrl: string, fallbackUrl: string) => Promise<boolean>;
  onResetToDefaultRpc?: () => Promise<boolean>;
  onOpenGlobalRpc?: () => void;
  onTestConnection: () => Promise<void>;
  onPlanSweep?: () => Promise<SweepPlan | null>;
  onPrepareSweep?: () => Promise<void>;
  onToggleFreeze: () => Promise<void>;
  onOpenBackup: () => void;
  onOpenExportKey?: () => void;
  onExportViewingKey?: (
    walletId: string,
  ) => Promise<PrivacyViewingKeyExport | null>;
  onDeleteWallet: () => Promise<void>;
}) {
  const [draft, setDraft] = useState<WalletPolicy>(wallet.policy);
  const [maxPerTxSol, setMaxPerTxSol] = useState("0");
  const [minPerTxSol, setMinPerTxSol] = useState("");
  const [maxDailySol, setMaxDailySol] = useState("0");
  const [minReserveSol, setMinReserveSol] = useState("");
  const [autoMaxUsd, setAutoMaxUsd] = useState("");
  const [maxDailyUsd, setMaxDailyUsd] = useState("");
  const [maxWeeklyUsd, setMaxWeeklyUsd] = useState("");
  const [autoConfirmManual, setAutoConfirmManual] = useState(false);
  const [dailyLossUsd, setDailyLossUsd] = useState("");
  const [maxTxHour, setMaxTxHour] = useState("");
  const [maxTxDay, setMaxTxDay] = useState("");
  const [slippagePct, setSlippagePct] = useState("0.5");
  const [blockFreezeAuth, setBlockFreezeAuth] = useState(false);
  const [allowAnySwapToken, setAllowAnySwapToken] = useState(false);
  const [minOrganicScore, setMinOrganicScore] = useState("");

  // Auto-Sweep state
  const [sweepEnabled, setSweepEnabled] = useState(false);
  const [sweepDest, setSweepDest] = useState("");
  const [sweepTriggerSol, setSweepTriggerSol] = useState("2");
  const [sweepReserveSol, setSweepReserveSol] = useState("0.1");
  const [sweepPct, setSweepPct] = useState(100);
  const [sweepTokens, setSweepTokens] = useState(false);
  const [sweepShieldZk, setSweepShieldZk] = useState(false);
  const [sweepCustomRingId, setSweepCustomRingId] = useState("");
  const [sweepPreview, setSweepPreview] = useState<SweepPlan | null>(null);

  const [destText, setDestText] = useState("");
  const [progText, setProgText] = useState("");
  const [confirmRemove, setConfirmRemove] = useState(false);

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
    setAutoConfirmManual(Boolean(p.autoConfirmManual));
    setMaxDailyUsd(p.maxDailyUsd ? String(p.maxDailyUsd) : "");
    setMaxWeeklyUsd(p.maxWeeklyUsd ? String(p.maxWeeklyUsd) : "");
    setDailyLossUsd(p.dailyLossCapUsd ? String(p.dailyLossCapUsd) : "");
    setMaxTxHour(p.maxTxPerHour ? String(p.maxTxPerHour) : "");
    setMaxTxDay(p.maxTxPerDay ? String(p.maxTxPerDay) : "");
    setSlippagePct(p.maxSlippageBps ? String(p.maxSlippageBps / 100) : "0.5");
    setBlockFreezeAuth(Boolean(p.blockFreezeAuthority));
    setAllowAnySwapToken(Boolean(p.allowAnySwapToken));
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
    setSweepShieldZk(Boolean(sw?.shieldViaPrivacyRing));
    setSweepCustomRingId(sw?.customRingId ?? "");
    setSweepPreview(null);

    setDestText((p.destinations ?? []).join("\n"));
    setProgText((p.programs ?? []).join("\n"));
    setConfirmRemove(false);
  }, [wallet.id, wallet.policy.policyHash, wallet.updatedAt, wallet.policy]);

  const vaultLocked = wallet.role === "vault" || wallet.role === "watch";
  const isMining = wallet.role === "mining";
  const opsList = isMining ? MINING_OPS : GENERAL_OPS;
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
    const next: WalletPolicy = {
      ...draft,
      autoApproveMaxUsd:
        draft.approvalMode === "bounded_auto" ? parsePosNum(autoMaxUsd) : 0,
      autoConfirmManual:
        wallet.role === "vault"
          ? wallet.custody === "native_signer"
            ? autoConfirmManual
            : false
          : draft.approvalMode === "bounded_auto"
            ? autoConfirmManual
            : false,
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
      minOrganicScore: Math.min(100, parsePosNum(minOrganicScore)),
      sweep: sweepEnabled
        ? {
            enabled: true,
            destination: sweepDest.trim(),
            triggerAboveLamports: solToLamportsString(sweepTriggerSol || "2"),
            keepReserveLamports: solToLamportsString(sweepReserveSol || "0.1"),
            sweepPercent: sweepPct,
            sweepTokens,
            shieldViaPrivacyRing: sweepShieldZk,
            customRingId: sweepCustomRingId.trim() || undefined,
          }
        : undefined,
      destinations: destText
        .split(/[\n,]+/)
        .map((s) => s.trim())
        .filter(Boolean),
      programs: progText
        .split(/[\n,]+/)
        .map((s) => s.trim())
        .filter(Boolean),
    };
    void onSavePolicy(next);
  }

  return (
    <div className="wt-wtab-stack">
      {/* 1. Approval & Spending Quotas */}
      <section className="wt-wcard" aria-label={t("Spending limits")}>
        <div className="wt-wcard-head">
          <div className="wt-wcard-title">
            <ShieldCheck size={15} aria-hidden="true" />
            <h3>{t("Approval & Limits")}</h3>
          </div>
        </div>

        <div className="wt-form-stack">
          <div className="wt-field">
            <span>{t("Approval mode")}</span>
            <div
              className="wt-seg"
              role="group"
              aria-label={t("Approval mode")}
            >
              {(
                ["manual_review", "semi_auto", "bounded_auto"] as ApprovalMode[]
              ).map((mode) => (
                <button
                  key={mode}
                  type="button"
                  aria-pressed={draft.approvalMode === mode}
                  disabled={vaultLocked && mode !== "manual_review"}
                  onClick={() => {
                    setDraft((prev) => ({ ...prev, approvalMode: mode }));
                    if (mode === "bounded_auto" && !vaultLocked) {
                      if (!parsePosNum(autoMaxUsd)) setAutoMaxUsd("250");
                      setAutoConfirmManual(true);
                    }
                  }}
                >
                  {t(approvalModeLabel(mode, wallet.role))}
                </button>
              ))}
            </div>
          </div>

          <div className="wt-policy-grid">
            <label className="wt-field">
              <span>
                {isMining ? t("Max per round (SOL)") : t("Max per trade (SOL)")}
              </span>
              <input
                value={maxPerTxSol}
                disabled={wallet.role === "watch"}
                onChange={(e) => setMaxPerTxSol(e.target.value)}
              />
            </label>
            <label className="wt-field">
              <span>{t("Daily limit (SOL)")}</span>
              <input
                value={maxDailySol}
                disabled={wallet.role === "watch"}
                onChange={(e) => setMaxDailySol(e.target.value)}
              />
            </label>
            <label className="wt-field">
              <span>{t("Min SOL reserve floor")}</span>
              <input
                value={minReserveSol}
                disabled={wallet.role === "watch"}
                onChange={(e) => setMinReserveSol(e.target.value)}
                placeholder="0.05"
              />
            </label>
            <label className="wt-field">
              <span>{t("Min per tx (SOL)")}</span>
              <input
                value={minPerTxSol}
                disabled={wallet.role === "watch"}
                onChange={(e) => setMinPerTxSol(e.target.value)}
                placeholder="0"
              />
            </label>
          </div>

          {draft.approvalMode === "bounded_auto" && !vaultLocked && (
            <>
              <label className="wt-field">
                <span>{t("Auto-approve ceiling (USD)")}</span>
                <input
                  type="number"
                  min={0}
                  step="1"
                  value={autoMaxUsd}
                  onChange={(e) => setAutoMaxUsd(e.target.value)}
                  placeholder="250"
                />
              </label>
              <label className="wt-toggle-row">
                <span>{t("Auto-confirm manual actions within limits")}</span>
                <input
                  type="checkbox"
                  checked={autoConfirmManual}
                  onChange={(e) => setAutoConfirmManual(e.target.checked)}
                />
              </label>
            </>
          )}

          {wallet.role === "vault" && wallet.custody === "native_signer" && (
            <label className="wt-toggle-row">
              <span>{t("Skip confirmation popup for manual transfers")}</span>
              <input
                type="checkbox"
                checked={autoConfirmManual}
                onChange={(e) => setAutoConfirmManual(e.target.checked)}
              />
            </label>
          )}

          <details className="wt-wadv">
            <summary>{t("Risk Quotas & Token Guardrails")}</summary>
            <div className="wt-form-stack wt-wadv-body">
              <div className="wt-policy-grid">
                <label className="wt-field">
                  <span>{t("Daily USD cap")}</span>
                  <input
                    type="number"
                    min={0}
                    step="10"
                    value={maxDailyUsd}
                    disabled={wallet.role === "watch"}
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
                    disabled={wallet.role === "watch"}
                    onChange={(e) => setMaxWeeklyUsd(e.target.value)}
                    placeholder="2500"
                  />
                </label>
                <label className="wt-field">
                  <span>{t("Max tx / hour")}</span>
                  <input
                    type="number"
                    min={0}
                    step="1"
                    value={maxTxHour}
                    disabled={wallet.role === "watch"}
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
                    disabled={wallet.role === "watch"}
                    onChange={(e) => setMaxTxDay(e.target.value)}
                    placeholder="100"
                  />
                </label>
                <label className="wt-field">
                  <span>{t("Daily loss breaker (USD)")}</span>
                  <input
                    type="number"
                    min={0}
                    step="10"
                    value={dailyLossUsd}
                    disabled={wallet.role === "watch"}
                    onChange={(e) => setDailyLossUsd(e.target.value)}
                    placeholder="250"
                  />
                </label>
                <label className="wt-field">
                  <span>{t("Max slippage (%)")}</span>
                  <input
                    type="number"
                    min={0.01}
                    max={50}
                    step="0.1"
                    value={slippagePct}
                    disabled={wallet.role === "watch"}
                    onChange={(e) => setSlippagePct(e.target.value)}
                  />
                </label>
              </div>
              <div className="wt-toggle-list">
                <label className="wt-toggle-row">
                  <span>{t("Allow swapping any Solana token (Jupiter)")}</span>
                  <input
                    type="checkbox"
                    checked={allowAnySwapToken}
                    disabled={wallet.role === "watch"}
                    onChange={(e) => setAllowAnySwapToken(e.target.checked)}
                  />
                </label>
                <label className="wt-toggle-row">
                  <span>{t("Block tokens with active freeze authority")}</span>
                  <input
                    type="checkbox"
                    checked={blockFreezeAuth}
                    disabled={wallet.role === "watch"}
                    onChange={(e) => setBlockFreezeAuth(e.target.checked)}
                  />
                </label>
              </div>
              <label className="wt-field">
                <span>{t("Minimum Shield organic score (0-100)")}</span>
                <input
                  type="number"
                  min={0}
                  max={100}
                  step="5"
                  value={minOrganicScore}
                  disabled={wallet.role === "watch"}
                  onChange={(e) => setMinOrganicScore(e.target.value)}
                  placeholder="0"
                />
              </label>
            </div>
          </details>

          <details className="wt-wadv">
            <summary>{t("Advanced controls")}</summary>
            <div className="wt-form-stack wt-wadv-body">
              <div className="wt-field">
                <span>{t("Allowed actions")}</span>
                <div className="wt-preset-chips">
                  {opsList.map(({ id: op, label }) => {
                    const on = draft.operations.includes(op);
                    return (
                      <button
                        key={op}
                        type="button"
                        aria-pressed={on}
                        disabled={vaultLocked && op === "trade.order"}
                        onClick={() =>
                          setDraft((prev) => ({
                            ...prev,
                            operations: on
                              ? prev.operations.filter((x) => x !== op)
                              : [...prev.operations, op],
                          }))
                        }
                      >
                        {t(label)}
                      </button>
                    );
                  })}
                </div>
              </div>

              <div className="wt-policy-grid">
                <label className="wt-field">
                  <span>{t("Allowed recipients")}</span>
                  <textarea
                    rows={2}
                    value={destText}
                    onChange={(e) => setDestText(e.target.value)}
                    placeholder={t("Paste Solana address or choose a wallet")}
                  />
                </label>
                <label className="wt-field">
                  <span>{t("Allowed programs")}</span>
                  <textarea
                    rows={2}
                    value={progText}
                    onChange={(e) => setProgText(e.target.value)}
                    placeholder={SYSTEM_PROGRAM_ID}
                  />
                </label>
              </div>

              <div className="wt-preset-chips">
                <button
                  type="button"
                  onClick={() => setProgText(CORE_SOLANA_PROGRAMS.join("\n"))}
                >
                  {`+ ${t("Standard Solana")}`}
                </button>
                {!isMining && (
                  <button
                    type="button"
                    onClick={() =>
                      setProgText((prev) =>
                        prev.includes(JUPITER_V6_PROGRAM_ID)
                          ? prev
                          : [
                              prev || CORE_SOLANA_PROGRAMS.join("\n"),
                              JUPITER_V6_PROGRAM_ID,
                            ]
                              .filter(Boolean)
                              .join("\n"),
                      )
                    }
                  >
                    {`+ ${t("Jupiter Swaps")}`}
                  </button>
                )}
                {otherWallets.map((w) => (
                  <button
                    key={w.id}
                    type="button"
                    onClick={() =>
                      setDestText((prev) =>
                        prev.includes(w.publicKey)
                          ? prev
                          : [prev, w.publicKey].filter(Boolean).join("\n"),
                      )
                    }
                  >
                    {`+ ${w.name}`}
                  </button>
                ))}
              </div>
            </div>
          </details>

          <div className="wt-wcard-foot">
            <span className="wt-wmeta-note">
              {t("Increasing limits asks for owner confirmation")}
            </span>
            <button
              type="button"
              className="wt-btn-rose-sm"
              disabled={busy || wallet.role === "watch"}
              onClick={handleSave}
            >
              {t("Save limits")}
            </button>
          </div>
        </div>
      </section>

      {/* 2. Auto-Sweep to Vault / Cold Address */}
      {wallet.role !== "watch" && (
        <section className="wt-wcard" aria-label={t("Auto-Sweep")}>
          <div className="wt-wcard-head">
            <div className="wt-wcard-title">
              <ArrowRight size={15} aria-hidden="true" />
              <h3>{t("Auto-Sweep to Vault")}</h3>
              {wallet.policy.sweep?.enabled && (
                <span className="f-pill is-ok">{t("Active")}</span>
              )}
            </div>
            {wallet.policy.sweep?.enabled && onPlanSweep && (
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
            )}
          </div>

          <div className="wt-form-stack">
            <label className="wt-toggle-row">
              <span>
                {t(
                  "Automatically sweep excess SOL or tokens to a Vault or cold address",
                )}
              </span>
              <input
                type="checkbox"
                checked={sweepEnabled}
                onChange={(e) => setSweepEnabled(e.target.checked)}
              />
            </label>

            {sweepEnabled && (
              <>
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

                <div className="wt-policy-grid">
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

                <label className="wt-toggle-row">
                  <span>
                    {t(
                      "Shield auto-sweep via Helius Privacy Rings (ZK confidential vault hop)",
                    )}
                  </span>
                  <input
                    type="checkbox"
                    checked={sweepShieldZk}
                    onChange={(e) => setSweepShieldZk(e.target.checked)}
                  />
                </label>

                {sweepShieldZk && (
                  <label className="wt-field">
                    <span>{t("Custom Ring ID (optional)")}</span>
                    <input
                      value={sweepCustomRingId}
                      onChange={(e) => setSweepCustomRingId(e.target.value)}
                      placeholder="permissionless-mainnet-v1"
                    />
                  </label>
                )}
              </>
            )}

            {sweepPreview && (
              <div className="wt-review-box">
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

            <div className="wt-wcard-foot">
              <span className="wt-wmeta-note">
                {t("Destination changes require owner confirmation")}
              </span>
              <button
                type="button"
                className="wt-btn-soft"
                disabled={busy}
                onClick={handleSave}
              >
                {t("Save sweep policy")}
              </button>
            </div>
          </div>
        </section>
      )}

      {/* 3. Per-Wallet RPC Connection (consolidated cleanly under Permissions & Safety) */}
      <WalletRpcTab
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

      {/* 4. Security, Backup & Danger Zone */}
      <section className="wt-wcard" aria-label={t("Wallet Safety")}>
        <div className="wt-wcard-head">
          <div className="wt-wcard-title">
            <LockKeyhole size={15} aria-hidden="true" />
            <h3>{t("Security & Backup")}</h3>
          </div>
        </div>

        <div className="wt-wsafety-actions">
          {wallet.custody === "native_signer" && (
            <button
              type="button"
              className="wt-btn-soft"
              disabled={busy}
              onClick={onOpenBackup}
            >
              <Download size={13} aria-hidden="true" />
              <span>{t("Encrypted backup")}</span>
            </button>
          )}

          {rawKeyExportAllowed &&
            wallet.custody === "native_signer" &&
            onOpenExportKey && (
              <button
                type="button"
                className="wt-btn-soft"
                disabled={busy}
                onClick={onOpenExportKey}
              >
                <KeyRound size={13} aria-hidden="true" />
                <span>{t("Export Private Key")}</span>
              </button>
            )}

          <button
            type="button"
            className={`wt-btn-soft${wallet.policy.frozen ? "" : " is-danger"}`}
            disabled={busy}
            onClick={() => void onToggleFreeze()}
          >
            <LockKeyhole size={13} aria-hidden="true" />
            <span>
              {t(wallet.policy.frozen ? "Unfreeze wallet" : "Freeze wallet")}
            </span>
          </button>

          {!confirmRemove ? (
            <button
              type="button"
              className="wt-btn-soft is-danger"
              disabled={busy}
              onClick={() => setConfirmRemove(true)}
            >
              <Trash2 size={13} aria-hidden="true" />
              <span>{t("Remove wallet")}</span>
            </button>
          ) : (
            <div className="wt-wconfirm-inline">
              <button
                type="button"
                className="wt-btn-rose-sm"
                disabled={busy}
                onClick={() => void onDeleteWallet()}
              >
                {t("Confirm remove")}
              </button>
              <button
                type="button"
                className="wt-btn-soft"
                disabled={busy}
                onClick={() => setConfirmRemove(false)}
              >
                {t("Cancel")}
              </button>
            </div>
          )}
        </div>
      </section>

      {core && wallet.custody === "native_signer" && (
        <PrivacyRingSection
          core={core}
          wallet={wallet}
          wallets={wallets}
          busy={busy}
          t={t}
          onExportViewingKey={onExportViewingKey}
        />
      )}
    </div>
  );
}
