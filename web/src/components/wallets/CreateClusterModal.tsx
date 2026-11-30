import { useState, type FormEvent } from "react";
import { Layers } from "../../icons";
import { Dialog } from "../shared";
import type { ApprovalMode, WalletRole } from "../../wallets";

export function CreateClusterModal({
  busy,
  t,
  onCreateCluster,
  onClose,
}: {
  busy: boolean;
  t: (key: string) => string;
  onCreateCluster: (req: {
    name: string;
    count: number;
    role: WalletRole;
    maxPerTxSol?: string;
    maxDailySol?: string;
    approvalMode?: ApprovalMode;
  }) => Promise<boolean>;
  onClose: () => void;
}) {
  const [name, setName] = useState("Trading Swarm");
  const [count, setCount] = useState("5");
  const [role, setRole] = useState<WalletRole>("trading");
  const [maxPerTxSol, setMaxPerTxSol] = useState("0.5");
  const [maxDailySol, setMaxDailySol] = useState("2.5");
  const [approvalMode, setApprovalMode] = useState<ApprovalMode>("semi_auto");
  const [error, setError] = useState("");

  async function handleSubmit(e: FormEvent) {
    e.preventDefault();
    setError("");
    const n = Number(count);
    if (!Number.isInteger(n) || n < 2 || n > 25) {
      setError(t("Cluster size must be between 2 and 25 wallets"));
      return;
    }
    try {
      const ok = await onCreateCluster({
        name: name.trim(),
        count: n,
        role,
        maxPerTxSol: maxPerTxSol.trim(),
        maxDailySol: maxDailySol.trim(),
        approvalMode,
      });
      if (ok) onClose();
    } catch (err) {
      setError(
        err instanceof Error ? err.message : "Could not create wallet cluster",
      );
    }
  }

  return (
    <Dialog title={t("Create Wallet Cluster")} onClose={onClose}>
      <div className="wt-wmodal-stack">
        {error && <div className="wt-notice-err">{error}</div>}
        <form className="wt-wform" onSubmit={(e) => void handleSubmit(e)}>
          <div className="wt-wform-row2">
            <label className="wt-field">
              <span>{t("Cluster name")}</span>
              <input
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="Sniper Swarm"
                required
              />
            </label>
            <label className="wt-field">
              <span>{t("Wallets (2-25)")}</span>
              <input
                type="number"
                min="2"
                max="25"
                value={count}
                onChange={(e) => setCount(e.target.value)}
                required
              />
            </label>
          </div>
          <div className="wt-wform-row2">
            <label className="wt-field">
              <span>{t("Role")}</span>
              <select
                value={role}
                onChange={(e) => setRole(e.target.value as WalletRole)}
              >
                <option value="trading">{t("Trading")}</option>
                <option value="agent">{t("Tasks & Agents")}</option>
                <option value="mining">{t("Mining")}</option>
              </select>
            </label>
            <label className="wt-field">
              <span>{t("Approval mode")}</span>
              <select
                value={approvalMode}
                onChange={(e) =>
                  setApprovalMode(e.target.value as ApprovalMode)
                }
              >
                <option value="manual_review">{t("Manual review")}</option>
                <option value="semi_auto">{t("Semi-auto")}</option>
                <option value="bounded_auto">{t("Bounded auto")}</option>
              </select>
            </label>
          </div>
          <div className="wt-wform-row2">
            <label className="wt-field">
              <span>{t("Max per tx (SOL)")}</span>
              <input
                value={maxPerTxSol}
                onChange={(e) => setMaxPerTxSol(e.target.value)}
                inputMode="decimal"
              />
            </label>
            <label className="wt-field">
              <span>{t("Daily cap (SOL)")}</span>
              <input
                value={maxDailySol}
                onChange={(e) => setMaxDailySol(e.target.value)}
                inputMode="decimal"
              />
            </label>
          </div>
          <button type="submit" className="wt-btn-rose" disabled={busy}>
            <Layers size={14} aria-hidden="true" />
            <span>{t("Create cluster")}</span>
          </button>
        </form>
      </div>
    </Dialog>
  );
}
