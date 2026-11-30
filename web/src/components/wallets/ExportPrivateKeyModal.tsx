import { useEffect, useState } from "react";
import { Check, Copy, Eye, KeyRound, Shield } from "../../icons";
import type { RawKeyExport, SolanaWallet } from "../../wallets";
import { Dialog } from "../shared";

type KeyFormat = "base58" | "json";

export function ExportPrivateKeyModal({
  wallet,
  revealed,
  busy,
  t,
  onRequestReveal,
  onClose,
}: {
  wallet: SolanaWallet;
  revealed: RawKeyExport | null;
  busy: boolean;
  t: (key: string) => string;
  onRequestReveal: () => Promise<void>;
  onClose: () => void;
}) {
  const [ackRisk, setAckRisk] = useState(false);
  const [format, setFormat] = useState<KeyFormat>("base58");
  const [unmasked, setUnmasked] = useState(false);
  const [copied, setCopied] = useState(false);
  const [secondsLeft, setSecondsLeft] = useState(30);
  const [localError, setLocalError] = useState("");

  useEffect(() => {
    if (!revealed) return;
    setUnmasked(false);
    setSecondsLeft(30);
    const interval = window.setInterval(() => {
      setSecondsLeft((prev) => {
        if (prev <= 1) {
          window.clearInterval(interval);
          setUnmasked(false);
          onClose();
          return 0;
        }
        return prev - 1;
      });
    }, 1000);
    return () => window.clearInterval(interval);
  }, [revealed, onClose]);

  function handleClose() {
    setUnmasked(false);
    setAckRisk(false);
    setLocalError("");
    onClose();
  }

  async function handleReveal() {
    if (!ackRisk) return;
    setLocalError("");
    try {
      await onRequestReveal();
    } catch (err) {
      setLocalError(
        err instanceof Error ? err.message : t("Could not reveal private key"),
      );
    }
  }

  const formattedSecret = revealed
    ? format === "base58"
      ? revealed.base58PrivateKey
      : JSON.stringify(revealed.solanaCliJson)
    : "";

  async function handleCopy() {
    if (!formattedSecret) return;
    try {
      await navigator.clipboard.writeText(formattedSecret);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1500);
    } catch {
      setLocalError(t("Copy failed"));
    }
  }

  return (
    <Dialog
      title={`${t("Export Private Key")} · ${wallet.name}`}
      onClose={handleClose}
    >
      <div className="wt-form-stack">
        <div className="wt-key-warn" role="note">
          <Shield size={15} aria-hidden="true" />
          <span>
            {t(
              "Anyone with this private key controls all funds in this wallet. Use Encrypted Backup for moving wallets between devices.",
            )}
          </span>
        </div>

        {localError && (
          <div className="wt-notice-err" role="alert">
            {localError}
          </div>
        )}

        {!revealed ? (
          <>
            <label className="wt-toggle-row">
              <span>
                {t(
                  "I understand revealing my private key reduces custody protection",
                )}
              </span>
              <input
                type="checkbox"
                checked={ackRisk}
                onChange={(e) => setAckRisk(e.target.checked)}
              />
            </label>
            <button
              type="button"
              className="wt-btn-rose"
              disabled={!ackRisk || busy}
              onClick={() => void handleReveal()}
            >
              <KeyRound size={15} aria-hidden="true" />
              <span>{t("Reveal Private Key")}</span>
            </button>
          </>
        ) : (
          <>
            <div className="wt-seg" role="tablist">
              <button
                type="button"
                role="tab"
                aria-selected={format === "base58"}
                aria-pressed={format === "base58"}
                onClick={() => setFormat("base58")}
              >
                {t("Phantom / Backpack (Base58)")}
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={format === "json"}
                aria-pressed={format === "json"}
                onClick={() => setFormat("json")}
              >
                {t("Solana CLI (JSON)")}
              </button>
            </div>

            <div className="wt-key-secret-box">
              <code
                className={`f-mono wt-key-secret-text${unmasked ? "" : " is-blurred"}`}
              >
                {formattedSecret}
              </code>
              <div className="wt-key-secret-actions">
                <button
                  type="button"
                  className="wt-btn-soft"
                  onClick={() => setUnmasked((v) => !v)}
                >
                  <Eye size={13} aria-hidden="true" />
                  <span>{unmasked ? t("Hide") : t("Unmask")}</span>
                </button>
                <button
                  type="button"
                  className="wt-btn-soft"
                  onClick={() => void handleCopy()}
                >
                  {copied ? (
                    <Check size={13} aria-hidden="true" />
                  ) : (
                    <Copy size={13} aria-hidden="true" />
                  )}
                  <span>{copied ? t("Copied") : t("Copy")}</span>
                </button>
              </div>
            </div>

            <div className="wt-wcard-foot">
              <span className="wt-wmeta-note f-mono">
                {`${t("Auto-clearing in")} ${secondsLeft}s`}
              </span>
              <button
                type="button"
                className="wt-btn-soft"
                onClick={handleClose}
              >
                {t("Clear & Close")}
              </button>
            </div>
          </>
        )}
      </div>
    </Dialog>
  );
}
