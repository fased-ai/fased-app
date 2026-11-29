import { useEffect, useState } from "react";
import { Download, LockKeyhole, ShieldCheck, Trash2 } from "../../icons";
import type { ApprovalMode, SolanaWallet, WalletPolicy } from "../../wallets";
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
] as const;

const GENERAL_OPS = [
  { id: "solana.nativeTransfer", label: "Send SOL" },
  { id: "solana.splTransferChecked", label: "Send Tokens" },
  { id: "jupiter.swap", label: "Swap" },
  { id: "jupiter.trigger", label: "Limit Orders" },
  { id: "trade.order", label: "Trade" },
] as const;

export function WalletLimitsTab({
  wallet,
  wallets,
  busy,
  t,
  onSavePolicy,
  onToggleFreeze,
  onOpenBackup,
  onDeleteWallet,
}: {
  wallet: SolanaWallet;
  wallets: SolanaWallet[];
  busy: boolean;
  t: (key: string) => string;
  onSavePolicy: (nextPolicy: WalletPolicy) => Promise<void>;
  onToggleFreeze: () => Promise<void>;
  onOpenBackup: () => void;
  onDeleteWallet: () => Promise<void>;
}) {
  const [draft, setDraft] = useState<WalletPolicy>(wallet.policy);
  const [maxPerTxSol, setMaxPerTxSol] = useState("0");
  const [maxDailySol, setMaxDailySol] = useState("0");
  const [autoMaxUsd, setAutoMaxUsd] = useState("");
  const [destText, setDestText] = useState("");
  const [progText, setProgText] = useState("");
  const [confirmRemove, setConfirmRemove] = useState(false);

  useEffect(() => {
    setDraft(wallet.policy);
    setMaxPerTxSol(formatSolFromLamports(wallet.policy.solCap.maxPerTxRaw));
    setMaxDailySol(formatSolFromLamports(wallet.policy.solCap.maxDailyRaw));
    setAutoMaxUsd(
      wallet.policy.autoApproveMaxUsd
        ? String(wallet.policy.autoApproveMaxUsd)
        : "",
    );
    setDestText((wallet.policy.destinations ?? []).join("\n"));
    setProgText((wallet.policy.programs ?? []).join("\n"));
    setConfirmRemove(false);
  }, [wallet.id, wallet.policy.policyHash, wallet.updatedAt, wallet.policy]);

  const vaultLocked = wallet.role === "vault" || wallet.role === "watch";
  const isMining = wallet.role === "mining";
  const opsList = isMining ? MINING_OPS : GENERAL_OPS;

  function handleSave() {
    const parsedUsd = Number(autoMaxUsd);
    const next: WalletPolicy = {
      ...draft,
      autoApproveMaxUsd:
        draft.approvalMode === "bounded_auto" &&
        Number.isFinite(parsedUsd) &&
        parsedUsd > 0
          ? parsedUsd
          : 0,
      solCap: {
        ...draft.solCap,
        maxPerTxRaw: solToLamportsString(maxPerTxSol),
        maxDailyRaw: solToLamportsString(maxDailySol),
      },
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
                  onClick={() =>
                    setDraft((prev) => ({ ...prev, approvalMode: mode }))
                  }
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
          </div>

          {draft.approvalMode === "bounded_auto" && !vaultLocked && (
            <label className="wt-field">
              <span>{t("Auto-approve ceiling (USD)")}</span>
              <input
                type="number"
                min={0}
                step="1"
                value={autoMaxUsd}
                onChange={(e) => setAutoMaxUsd(e.target.value)}
                placeholder="100"
              />
            </label>
          )}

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
                {wallets
                  .filter((w) => w.id !== wallet.id)
                  .map((w) => (
                    <button
                      key={w.id}
                      type="button"
                      onClick={() =>
                        setDestText((prev) =>
                          prev ? `${prev}\n${w.handle}` : w.handle,
                        )
                      }
                    >
                      {`+ ${w.name}`}
                    </button>
                  ))}
              </div>

              <div className="wt-wmeta-row f-mono">
                <span>{`v${wallet.policy.version}`}</span>
                <span>{wallet.policy.policyHash.slice(0, 12)}</span>
              </div>
            </div>
          </details>

          <div className="wt-wcard-foot">
            <span className="wt-wmeta-note">
              {wallet.policy.frozen
                ? t("Wallet is frozen")
                : t("Changes require owner confirmation")}
            </span>
            <button
              type="button"
              className="wt-btn-soft"
              disabled={busy || wallet.role === "watch"}
              onClick={handleSave}
            >
              {t("Save limits")}
            </button>
          </div>
        </div>
      </section>

      <section className="wt-wcard" aria-label={t("Wallet security")}>
        <div className="wt-wcard-head">
          <div className="wt-wcard-title">
            <h3>{t("Security & Recovery")}</h3>
          </div>
        </div>

        <div className="wt-wsafety-actions">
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
                className="wt-btn-soft"
                disabled={busy}
                onClick={() => setConfirmRemove(false)}
              >
                {t("Cancel")}
              </button>
              <button
                type="button"
                className="wt-btn-soft is-danger"
                disabled={busy}
                onClick={() => void onDeleteWallet()}
              >
                {t("Confirm remove")}
              </button>
            </div>
          )}
        </div>
      </section>
    </div>
  );
}
