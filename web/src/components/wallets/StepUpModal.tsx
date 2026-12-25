import type { FormEvent } from "react";
import { Dialog } from "../shared";
import {
  isWebAuthnAvailable,
  type SolanaWallet,
  type WalletSecurityPosture,
} from "../../wallets";

export type StepUpMode = "" | "password_setup" | "step_up" | "passkey_register";
export type SummaryRow = { label: string; value: string; mono?: boolean };

export function StepUpModal({
  inline = false,
  mode,
  summary,
  technicalDetails,
  technicalDetailsLabel,
  titleOverride,
  passwordLabelOverride,
  submitLabelOverride,
  error,
  password,
  confirmPassword,
  securityPosture,
  passkeyEnabled,
  busy,
  t,
  onPasswordChange,
  onConfirmPasswordChange,
  onSubmit,
  onSubmitPasskey,
  onClose,
}: {
  inline?: boolean;
  mode: StepUpMode;
  summary: SummaryRow[];
  technicalDetails?: SummaryRow[];
  technicalDetailsLabel?: string;
  titleOverride?: string;
  passwordLabelOverride?: string;
  submitLabelOverride?: string;
  error?: string;
  password: string;
  confirmPassword: string;
  securityPosture: WalletSecurityPosture | null;
  passkeyEnabled?: boolean;
  busy: boolean;
  t: (key: string) => string;
  onPasswordChange: (val: string) => void;
  onConfirmPasswordChange: (val: string) => void;
  onSubmit: (e: FormEvent) => void;
  onSubmitPasskey: () => void;
  onClose: () => void;
}) {
  if (!mode) return null;

  const title =
    titleOverride ||
    (mode === "password_setup"
      ? t("Set Owner Password")
      : mode === "passkey_register"
        ? t("Add Passkey")
        : t("Owner Confirmation"));
  const canPasskey = passkeyEnabled ?? securityPosture?.passkeyEnabled ?? false;

  const form = (
    <form className="wt-form-stack" onSubmit={onSubmit}>
      {summary.length > 0 && (
        <div className="wt-review-box">
          {summary.map((row) => (
            <div key={row.label} className="wt-review-kv">
              <span>{row.label}</span>
              {row.mono ? (
                <code className="f-mono wt-wbreak">{row.value}</code>
              ) : (
                <strong>{row.value}</strong>
              )}
            </div>
          ))}
        </div>
      )}

      {technicalDetails && technicalDetails.length > 0 && (
        <details className="trd-tech-details">
          <summary>{technicalDetailsLabel ?? t("Technical details")}</summary>
          <div className="wt-review-box">
            {technicalDetails.map((row) => (
              <div key={row.label} className="wt-review-kv">
                <span>{row.label}</span>
                <code className="f-mono wt-wbreak">{row.value}</code>
              </div>
            ))}
          </div>
        </details>
      )}

      {error && (
        <div className="wt-notice-err" role="alert">
          {error}
        </div>
      )}

      <label className="wt-field">
        <span>
          {passwordLabelOverride ||
            (mode === "password_setup"
              ? t("Set Owner Password")
              : t("Owner password"))}
        </span>
        <input
          type="password"
          minLength={6}
          autoFocus
          autoComplete={
            mode === "password_setup" ? "new-password" : "current-password"
          }
          value={password}
          onChange={(e) => onPasswordChange(e.target.value)}
          required
        />
      </label>

      {mode === "password_setup" && (
        <label className="wt-field">
          <span>{t("Confirm Owner Password")}</span>
          <input
            type="password"
            minLength={6}
            autoComplete="new-password"
            value={confirmPassword}
            onChange={(e) => onConfirmPasswordChange(e.target.value)}
            required
          />
        </label>
      )}

      <button type="submit" className="wt-btn-rose" disabled={busy}>
        {submitLabelOverride ||
          t(
            mode === "password_setup"
              ? "Save"
              : mode === "passkey_register"
                ? "Continue"
                : "Confirm",
          )}
      </button>

      {mode === "step_up" && canPasskey && isWebAuthnAvailable() && (
        <button
          type="button"
          className="wt-btn-soft"
          disabled={busy}
          onClick={onSubmitPasskey}
        >
          {t("Confirm with Passkey")}
        </button>
      )}
    </form>
  );
  if (!inline)
    return (
      <Dialog title={title} onClose={onClose}>
        {form}
      </Dialog>
    );
  return (
    <section className="tsk-permissions" aria-label={title}>
      <h2>{title}</h2>
      {form}
      <button
        className="wt-btn-soft"
        type="button"
        disabled={busy}
        onClick={onClose}
      >
        {t("Cancel")}
      </button>
    </section>
  );
}

export function ConfirmLimitIncreaseModal({
  wallet,
  summaryRows,
  busy,
  t,
  onConfirm,
  onClose,
}: {
  wallet: SolanaWallet;
  summaryRows: { label: string; value: string }[];
  busy: boolean;
  t: (key: string) => string;
  onConfirm: () => void;
  onClose: () => void;
}) {
  return (
    <Dialog title={t("Confirm limit increase")} onClose={onClose}>
      <div className="wt-form-stack">
        <div className="wt-review-box">
          <div className="wt-review-kv">
            <span>{t("Wallet")}</span>
            <strong>{wallet.name}</strong>
          </div>
          {summaryRows.map((row) => (
            <div key={row.label} className="wt-review-kv">
              <span>{row.label}</span>
              <strong>{row.value}</strong>
            </div>
          ))}
        </div>
        <button
          type="button"
          className="wt-btn-rose"
          disabled={busy}
          onClick={onConfirm}
        >
          {t("Confirm limit increase")}
        </button>
      </div>
    </Dialog>
  );
}
