import { useState, type FormEvent } from "react";
import { Dialog } from "../shared";
import type { SolanaWallet } from "../../wallets";

export function BackupModal({
  wallet,
  busy,
  result,
  t,
  onExport,
  onClose,
}: {
  wallet: SolanaWallet;
  busy: boolean;
  result: { fingerprint: string; filename: string } | null;
  t: (key: string) => string;
  onExport: (passphrase: string) => Promise<void>;
  onClose: () => void;
}) {
  const [passphrase, setPassphrase] = useState("");

  async function handleSubmit(e: FormEvent) {
    e.preventDefault();
    const pw = passphrase;
    setPassphrase("");
    await onExport(pw);
  }

  return (
    <Dialog
      title={`${t("Encrypted backup")} · ${wallet.name}`}
      onClose={() => {
        setPassphrase("");
        onClose();
      }}
    >
      <form className="wt-form-stack" onSubmit={(e) => void handleSubmit(e)}>
        <label className="wt-field">
          <span>{t("Backup passphrase")}</span>
          <input
            type="password"
            minLength={12}
            autoComplete="new-password"
            value={passphrase}
            onChange={(e) => setPassphrase(e.target.value)}
            placeholder={t("At least 12 characters")}
            required
          />
        </label>

        <button type="submit" className="wt-btn-rose" disabled={busy}>
          {t("Download encrypted backup")}
        </button>

        {result && (
          <div className="wt-review-box">
            <div className="wt-review-kv">
              <span>{t("File")}</span>
              <code className="f-mono">{result.filename}</code>
            </div>
            <div className="wt-review-kv">
              <span>{t("Fingerprint")}</span>
              <code className="f-mono">{`${result.fingerprint.slice(0, 16)}…`}</code>
            </div>
          </div>
        )}

        <details className="wt-wadv">
          <summary>{t("Command-line recovery")}</summary>
          <div className="wt-wadv-body">
            <code className="f-mono wt-wbreak">
              {`fased-app wallet recovery export-raw --wallet-id ${wallet.id} --output /abs/key.json --acknowledge-custody-reduction`}
            </code>
          </div>
        </details>
      </form>
    </Dialog>
  );
}
