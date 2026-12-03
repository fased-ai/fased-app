import { useState, type ChangeEvent, type FormEvent } from "react";
import { ArrowUp, Check, Copy, Download, ShieldCheck } from "../../icons";
import { Dialog } from "../shared";
import type { WalletCluster, WalletRole } from "../../wallets";

export function ClusterRecoveryModal({
  mode,
  cluster,
  exportResult = null,
  busy,
  t,
  onExportRecovery,
  onImportRecovery,
  onClose,
}: {
  mode: "export" | "import";
  cluster?: WalletCluster | null;
  exportResult?: { archive: unknown; fingerprint: string } | null;
  busy: boolean;
  t: (key: string) => string;
  onExportRecovery?: (
    cluster: WalletCluster,
    passphrase: string,
  ) => Promise<{ archive: unknown; fingerprint: string } | null>;
  onImportRecovery?: (req: {
    archive: unknown;
    passphrase: string;
    name?: string;
    count?: number;
    role?: WalletRole;
  }) => Promise<boolean>;
  onClose: () => void;
}) {
  const [passphrase, setPassphrase] = useState("");
  const [confirmPassphrase, setConfirmPassphrase] = useState("");
  const [archiveText, setArchiveText] = useState("");
  const [name, setName] = useState("Restored Cluster");
  const [count, setCount] = useState("2");
  const [role, setRole] = useState<WalletRole>("trading");
  const [exported, setExported] = useState<{
    archive: unknown;
    fingerprint: string;
  } | null>(null);
  const [copied, setCopied] = useState(false);
  const [error, setError] = useState("");

  async function handleExport(e: FormEvent) {
    e.preventDefault();
    setError("");
    if (!cluster || !onExportRecovery) return;
    if (passphrase.trim().length < 12) {
      setError(t("Passphrase must be at least 12 characters"));
      return;
    }
    if (passphrase !== confirmPassphrase) {
      setError(t("Passwords do not match"));
      return;
    }
    try {
      const res = await onExportRecovery(cluster, passphrase);
      if (res) {
        setExported(res);
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : "Export failed");
    }
  }

  async function handleImport(e: FormEvent) {
    e.preventDefault();
    setError("");
    if (!onImportRecovery) return;
    let parsed: unknown;
    try {
      parsed = JSON.parse(archiveText);
    } catch {
      setError(t("Invalid recovery JSON archive"));
      return;
    }
    const n = Number(count);
    if (!Number.isInteger(n) || n < 1 || n > 25) {
      setError(t("Cluster size must be between 1 and 25 wallets"));
      return;
    }
    try {
      const ok = await onImportRecovery({
        archive: parsed,
        passphrase,
        name: name.trim() || undefined,
        count: n,
        role,
      });
      if (ok) onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Import failed");
    }
  }

  function handleFileUpload(e: ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    if (!file) return;
    void file.text().then((txt) => setArchiveText(txt));
  }

  async function handleCopyArchive() {
    const active = exportResult ?? exported;
    if (!active) return;
    try {
      await navigator.clipboard.writeText(
        JSON.stringify(active.archive, null, 2),
      );
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1400);
    } catch {
      setError(t("Copy failed"));
    }
  }

  const effectiveExported = exportResult ?? exported;

  return (
    <Dialog
      title={
        mode === "export"
          ? t("Cluster HD Recovery Backup")
          : t("Import HD Cluster")
      }
      onClose={onClose}
    >
      <div className="wt-wmodal-stack">
        {error && (
          <div className="wt-notice-err" role="alert">
            {error}
          </div>
        )}

        {mode === "export" ? (
          effectiveExported ? (
            <>
              <div className="wt-notice-ok">
                <ShieldCheck size={14} aria-hidden="true" />
                <span>{t("HD root backup downloaded")}</span>
              </div>
              <div className="wt-backup-fp">
                <span>{t("Fingerprint")}</span>
                <code className="f-mono">{effectiveExported.fingerprint}</code>
              </div>
              <textarea
                readOnly
                className="wt-wjson-area f-mono"
                aria-label={t("Encrypted HD recovery archive")}
                rows={6}
                value={JSON.stringify(effectiveExported.archive, null, 2)}
              />
              <button
                type="button"
                className="wt-btn-soft"
                onClick={() => void handleCopyArchive()}
              >
                {copied ? (
                  <Check size={14} aria-hidden="true" />
                ) : (
                  <Copy size={14} aria-hidden="true" />
                )}
                <span>{copied ? t("Copied") : t("Copy recovery JSON")}</span>
              </button>
            </>
          ) : (
            <form className="wt-wform" onSubmit={(e) => void handleExport(e)}>
              {cluster && (
                <div className="wt-backup-fp">
                  <span>{cluster.name}</span>
                  <code className="f-mono">
                    {cluster.hdRootId || cluster.id}
                  </code>
                </div>
              )}
              <label className="wt-field">
                <span>{t("Backup passphrase (min 12 chars)")}</span>
                <input
                  type="password"
                  value={passphrase}
                  onChange={(e) => setPassphrase(e.target.value)}
                  minLength={12}
                  required
                />
              </label>
              <label className="wt-field">
                <span>{t("Confirm passphrase")}</span>
                <input
                  type="password"
                  value={confirmPassphrase}
                  onChange={(e) => setConfirmPassphrase(e.target.value)}
                  minLength={12}
                  required
                />
              </label>
              <button type="submit" className="wt-btn-rose" disabled={busy}>
                <Download size={14} aria-hidden="true" />
                <span>{t("Export encrypted HD backup")}</span>
              </button>
            </form>
          )
        ) : (
          <form className="wt-wform" onSubmit={(e) => void handleImport(e)}>
            <label className="wt-field">
              <span>{t("Recovery JSON file or paste")}</span>
              <input
                type="file"
                accept=".json,application/json"
                onChange={handleFileUpload}
              />
            </label>
            <textarea
              className="wt-wjson-area f-mono"
              aria-label={t("HD recovery JSON")}
              rows={5}
              value={archiveText}
              onChange={(e) => setArchiveText(e.target.value)}
              placeholder='{"format":"fased-hd-root/1",...}'
              required
            />
            <div className="wt-wform-row2">
              <label className="wt-field">
                <span>{t("Cluster name")}</span>
                <input
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  required
                />
              </label>
              <label className="wt-field">
                <span>{t("Wallets (1-25)")}</span>
                <input
                  type="number"
                  min="1"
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
                <span>{t("Recovery passphrase")}</span>
                <input
                  type="password"
                  value={passphrase}
                  onChange={(e) => setPassphrase(e.target.value)}
                  minLength={12}
                  required
                />
              </label>
            </div>
            <button type="submit" className="wt-btn-rose" disabled={busy}>
              <ArrowUp size={14} aria-hidden="true" />
              <span>{t("Restore HD Cluster")}</span>
            </button>
          </form>
        )}
      </div>
    </Dialog>
  );
}
