import { useEffect, useState, type FormEvent } from "react";
import { Eye, LockKeyhole, Shield, ShieldCheck } from "../../icons";
import {
  getWalletPrivacyStatus,
  planWalletPrivacyAction,
  updateWalletPrivacyConfig,
  type CoreRequestOnly,
  type PrivacyActionPlan,
  type PrivacyRingStatus,
  type PrivacyViewingKeyExport,
  type SolanaWallet,
} from "../../wallets";
import { shortAddress } from "./wallet-helpers";

export function PrivacyRingSection({
  core,
  wallet,
  wallets,
  busy,
  t,
  onExportViewingKey,
}: {
  core: CoreRequestOnly;
  wallet: SolanaWallet;
  wallets: SolanaWallet[];
  busy: boolean;
  t: (key: string) => string;
  onExportViewingKey?: (
    walletId: string,
  ) => Promise<PrivacyViewingKeyExport | null>;
}) {
  const [status, setStatus] = useState<PrivacyRingStatus | null>(null);
  const [customRingId, setCustomRingId] = useState("");
  const [action, setAction] = useState<"shield" | "transfer" | "unshield">(
    "shield",
  );
  const [amount, setAmount] = useState("0.5");
  const [destination, setDestination] = useState("");
  const [plan, setPlan] = useState<PrivacyActionPlan | null>(null);
  const [revealedVK, setRevealedVK] = useState<PrivacyViewingKeyExport | null>(
    null,
  );
  const [localBusy, setLocalBusy] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    let cancelled = false;
    setPlan(null);
    setRevealedVK(null);
    setError("");
    void getWalletPrivacyStatus(core, wallet.id)
      .then((res) => {
        if (!cancelled) {
          setStatus(res);
          setCustomRingId(res.customRingId || "");
        }
      })
      .catch(() => {
        if (!cancelled) setStatus(null);
      });
    return () => {
      cancelled = true;
    };
  }, [core, wallet.id]);

  // Auto-wipe revealed viewing key after 30 seconds.
  useEffect(() => {
    if (!revealedVK) return;
    const ms = (revealedVK.autoWipeSeconds || 30) * 1000;
    const timer = window.setTimeout(() => setRevealedVK(null), ms);
    return () => window.clearTimeout(timer);
  }, [revealedVK]);

  const otherWallets = wallets.filter((w) => w.id !== wallet.id);

  async function handleSaveConfig(nextEnabled: boolean) {
    setLocalBusy(true);
    setError("");
    try {
      const res = await updateWalletPrivacyConfig(core, wallet.id, {
        enabled: nextEnabled,
        customRingId: customRingId.trim() || undefined,
      });
      setStatus(res);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : "Could not update privacy config",
      );
    } finally {
      setLocalBusy(false);
    }
  }

  async function handlePlan(e: FormEvent) {
    e.preventDefault();
    setLocalBusy(true);
    setError("");
    setPlan(null);
    try {
      const res = await planWalletPrivacyAction(core, wallet.id, {
        action,
        amountHuman: amount.trim(),
        destination: destination.trim() || undefined,
        customRingId: customRingId.trim() || undefined,
      });
      setPlan(res);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : "Could not plan privacy action",
      );
    } finally {
      setLocalBusy(false);
    }
  }

  async function handleRevealViewingKey() {
    if (!onExportViewingKey) return;
    setLocalBusy(true);
    setError("");
    try {
      const res = await onExportViewingKey(wallet.id);
      if (res) setRevealedVK(res);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : "Could not export viewing key",
      );
    } finally {
      setLocalBusy(false);
    }
  }

  if (!status) return null;
  const isBusy = busy || localBusy;

  return (
    <section
      className="wt-wcard"
      aria-label={t("Helius Privacy Rings (ZK Shielded Pool)")}
    >
      <div className="wt-wcard-head">
        <div className="wt-wcard-title">
          <Shield size={14} aria-hidden="true" />
          <h3>{t("Privacy Rings (ZK)")}</h3>
          <span className={`f-pill${status.enabled ? " is-ok" : ""}`}>
            {status.enabled ? t("Active") : t("Off")}
          </span>
        </div>
        <button
          type="button"
          className="wt-btn-soft"
          disabled={isBusy}
          onClick={() => void handleSaveConfig(!status.enabled)}
        >
          {status.enabled ? t("Disable") : t("Enable Privacy Ring")}
        </button>
      </div>

      {error && <div className="wt-notice-err">{error}</div>}

      <div className="wt-policy-grid">
        <div className="wt-review-kv">
          <span>{t("Public SOL")}</span>
          <strong className="f-mono">{`${status.publicSol} SOL`}</strong>
        </div>
        <div className="wt-review-kv">
          <span>{t("Shielded SOL (ZK)")}</span>
          <strong className="f-mono">{`${status.shieldedSol} SOL`}</strong>
        </div>
      </div>

      <div className="wt-venue-meta f-mono">
        <span>{`Ring: ${status.ringId}`}</span>
        <span>{`Program: ${shortAddress(status.programId, 6, 4)}`}</span>
        <span>{`Groth16 ${status.groth16ProofBytes}B`}</span>
        <span>{`Viewing ID: ${status.viewingKeyPub}`}</span>
      </div>

      {status.enabled && (
        <>
          <div className="wt-wform-row2">
            <label className="wt-field">
              <span>{t("Custom Enterprise Ring ID (optional)")}</span>
              <input
                value={customRingId}
                onChange={(e) => setCustomRingId(e.target.value)}
                placeholder="permissionless-mainnet-v1"
              />
            </label>
            <div className="wt-wform-actions" style={{ alignItems: "end" }}>
              <button
                type="button"
                className="wt-btn-soft"
                disabled={isBusy}
                onClick={() => void handleSaveConfig(true)}
              >
                {t("Save ring")}
              </button>
            </div>
          </div>

          <form className="wt-wform" onSubmit={(e) => void handlePlan(e)}>
            <div className="wt-wform-row2">
              <label className="wt-field">
                <span>{t("ZK operation")}</span>
                <select
                  value={action}
                  onChange={(e) => {
                    setAction(
                      e.target.value as "shield" | "transfer" | "unshield",
                    );
                    setPlan(null);
                  }}
                >
                  <option value="shield">
                    {t("Shield (Public → ZK Pool)")}
                  </option>
                  <option value="transfer">
                    {t("Private Transfer (ZK → ZK)")}
                  </option>
                  <option value="unshield">
                    {t("Unshield (ZK Pool → Public)")}
                  </option>
                </select>
              </label>
              <label className="wt-field">
                <span>{t("Amount (SOL)")}</span>
                <input
                  value={amount}
                  onChange={(e) => {
                    setAmount(e.target.value);
                    setPlan(null);
                  }}
                  inputMode="decimal"
                  required
                />
              </label>
            </div>

            {action !== "shield" && (
              <>
                <label className="wt-field">
                  <span>{t("Recipient / Vault")}</span>
                  <input
                    value={destination}
                    onChange={(e) => setDestination(e.target.value)}
                    placeholder={t("Choose Vault or paste Solana address")}
                    required={action === "transfer"}
                  />
                </label>
                {otherWallets.length > 0 && (
                  <div className="wt-preset-chips">
                    {otherWallets.map((w) => (
                      <button
                        key={`zk-${w.id}`}
                        type="button"
                        aria-pressed={destination === `@wallet:${w.id}`}
                        onClick={() => setDestination(`@wallet:${w.id}`)}
                      >
                        {w.name}
                      </button>
                    ))}
                  </div>
                )}
              </>
            )}

            <div className="wt-wsafety-actions">
              <button
                type="submit"
                className="wt-btn-rose-sm"
                disabled={isBusy}
              >
                <LockKeyhole size={13} aria-hidden="true" />
                <span>{t("Preview ZK proof plan")}</span>
              </button>
              {status.viewingKeyExportable && onExportViewingKey && (
                <button
                  type="button"
                  className="wt-btn-soft"
                  disabled={isBusy}
                  onClick={() => void handleRevealViewingKey()}
                >
                  <Eye size={13} aria-hidden="true" />
                  <span>{t("Export Read-Only Viewing Key")}</span>
                </button>
              )}
            </div>
          </form>

          {plan && (
            <div className="wt-review-box">
              <div className="wt-review-kv">
                <span>{t("Summary")}</span>
                <strong>{plan.privacySummary}</strong>
              </div>
              <div className="wt-review-kv">
                <span>{t("Network fee")}</span>
                <span className="f-mono">
                  {`${plan.estimatedFeeSol} SOL · Groth16 ${plan.proofSizeBytes}B`}
                </span>
              </div>
              <div className="wt-winline-badge wt-wmeta-note">
                <ShieldCheck size={12} aria-hidden="true" />
                <span>{`SPP: ${shortAddress(plan.programId, 8, 6)}`}</span>
              </div>
            </div>
          )}

          {revealedVK && (
            <div className="wt-review-box">
              <div className="wt-review-kv">
                <span>{t("Read-Only Viewing Key (auto-wipes in 30s)")}</span>
                <span className="f-pill is-ok">{t("Cannot spend")}</span>
              </div>
              <code className="f-mono" style={{ wordBreak: "break-all" }}>
                {revealedVK.viewingKeyHex}
              </code>
            </div>
          )}
        </>
      )}
    </section>
  );
}
