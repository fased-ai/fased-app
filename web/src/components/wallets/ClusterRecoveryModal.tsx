import { useState, type ChangeEvent, type FormEvent } from "react";
import { ArrowUp, Check, Copy, Download } from "../../icons";
import { Dialog } from "../shared";
import type {
  WalletCluster,
  ClusterRecoveryPreview,
  PreviewClusterRecovery,
} from "../../wallets";

export function ClusterRecoveryModal({
  mode,
  cluster,
  exportResult = null,
  busy,
  t,
  onExportRecovery,
  onPreviewRecovery,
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
  onPreviewRecovery?: PreviewClusterRecovery;
  onImportRecovery?: (
    req: {
      archive: unknown;
      passphrase: string;
      name?: string;
    },
    resetReview: () => void,
  ) => Promise<boolean>;
  onClose: () => void;
}) {
  const [passphrase, setPassphrase] = useState("");
  const [confirmPassphrase, setConfirmPassphrase] = useState("");
  const [archiveText, setArchiveText] = useState("");
  const [name, setName] = useState("Restored Cluster");
  const [exported, setExported] = useState<{
    archive: unknown;
    fingerprint: string;
  } | null>(null);
  const [preview, setPreview] = useState<{
    rows: ClusterRecoveryPreview;
    archive: unknown;
    name: string;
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
    if (!onPreviewRecovery || busy) return;
    let parsed: unknown;
    try {
      parsed = JSON.parse(archiveText);
    } catch {
      setError(t("Invalid recovery JSON archive"));
      return;
    }
    try {
      await onPreviewRecovery({ archive: parsed, passphrase }, (rows) => {
        if (rows.length)
          setPreview({ rows, archive: parsed, name: name.trim() });
      });
    } catch (err) {
      setError(err instanceof Error ? err.message : "Import failed");
    }
  }

  async function confirmImport() {
    if (!preview || busy || !onImportRecovery) return;
    setError("");
    try {
      if (
        await onImportRecovery(
          {
            archive: preview.archive,
            passphrase,
            name: preview.name,
          },
          () => setPreview((current) => (current === preview ? null : current)),
        )
      )
        onClose();
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Invalid recovery JSON archive"),
      );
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
        mode === "export" ? t("Cluster Recovery Backup") : t("Import Cluster")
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
              <div className="wt-backup-fp">
                <Download size={14} aria-hidden="true" />
                <span>
                  {t("Downloaded")} · {t("Restore unverified")}
                </span>
              </div>
              <div className="wt-backup-fp">
                <span>{t("Fingerprint")}</span>
                <code className="f-mono">{effectiveExported.fingerprint}</code>
              </div>
              <textarea
                readOnly
                className="wt-wjson-area f-mono"
                aria-label={t("Encrypted cluster recovery archive")}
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
                  disabled={busy}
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
        ) : preview ? (
          <>
            <strong>
              {preview.name} · {t("Wallets")} ({preview.rows.length})
            </strong>
            <span>
              {t(
                "Check each address before restoring. All wallets start frozen.",
              )}
            </span>
            <textarea
              readOnly
              aria-label={t("Review wallet addresses")}
              className="wt-wjson-area f-mono"
              rows={8}
              value={preview.rows
                .map(({ address, role }, i) => [i, address, role].join("  "))
                .join("\n")}
            />
            <div className="wt-wform-row2">
              <button
                type="button"
                disabled={busy}
                onClick={() => {
                  setPreview(null);
                  setError("");
                }}
              >
                {t("Back")}
              </button>
              <button
                type="button"
                className="wt-btn-rose"
                disabled={busy || !onImportRecovery}
                onClick={() => void confirmImport()}
              >
                {t("Restore Cluster")}
              </button>
            </div>
          </>
        ) : (
          <form className="wt-wform" onSubmit={(e) => void handleImport(e)}>
            <label className="wt-field">
              <span>{t("Recovery JSON file or paste")}</span>
              <input
                type="file"
                accept=".json,application/json"
                disabled={busy}
                onChange={handleFileUpload}
              />
            </label>
            <textarea
              className="wt-wjson-area f-mono"
              aria-label={t("HD recovery JSON")}
              rows={5}
              disabled={busy}
              value={archiveText}
              onChange={(e) => setArchiveText(e.target.value)}
              required
            />
            <div className="wt-wform-row2">
              <label className="wt-field">
                <span>{t("Cluster name")}</span>
                <input
                  disabled={busy}
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  required
                />
              </label>
              <label className="wt-field">
                <span>{t("Recovery passphrase")}</span>
                <input
                  type="password"
                  disabled={busy}
                  value={passphrase}
                  onChange={(e) => setPassphrase(e.target.value)}
                  minLength={12}
                  required
                />
              </label>
            </div>
            <button type="submit" className="wt-btn-rose" disabled={busy}>
              <ArrowUp size={14} aria-hidden="true" />
              <span>{t("Review wallet addresses")}</span>
            </button>
          </form>
        )}
      </div>
    </Dialog>
  );
}
