import { useState } from "react";
import type { CoreRequester, HubPackage, HubSource } from "../../hub-library";
import {
  buildGitHubHubSubmissionUrl,
  deleteHubSource,
  formatSignedHubPackageJson,
  saveHubSource,
  syncHubCatalog,
} from "../../hub-library";
import { useUI } from "../../ui-preferences";
import {
  Check,
  ExternalLink,
  Globe2,
  Plus,
  RefreshCw,
  Trash2,
} from "../../icons";

export function HubRegistryBar({
  core,
  count,
  sources,
  busy,
  lastPublished,
  onSyncComplete,
  onSourcesChanged,
  onBusy,
  onError,
  onNotice,
}: {
  core: CoreRequester & { mode: string };
  count: number;
  sources: HubSource[];
  busy: boolean;
  lastPublished?: HubPackage | null;
  onSyncComplete: (
    packages: HubPackage[],
    syncedCount: number,
    warning?: string,
  ) => void;
  onSourcesChanged: () => Promise<void> | void;
  onBusy: (v: boolean) => void;
  onError: (msg: string) => void;
  onNotice: (msg: string) => void;
}) {
  const { t } = useUI();
  const [registriesOpen, setRegistriesOpen] = useState(false);
  const [sourceInput, setSourceInput] = useState("");
  const [copiedId, setCopiedId] = useState("");

  async function handleSync(customUrl?: string) {
    if (core.mode !== "ready") return;
    onBusy(true);
    onError("");
    try {
      const res = await syncHubCatalog(core, customUrl);
      onSyncComplete(res.packages ?? [], res.synced, res.warning);
      await onSourcesChanged();
      if (res.warning && res.mode === "github_offline") {
        onNotice(`${t("Hub cached")}: ${res.packages?.length ?? 0}`);
      } else {
        onNotice(
          `${t("Sync Hub")}: ${res.synced > 0 ? res.synced : res.total}`,
        );
      }
    } catch (err) {
      onError(err instanceof Error ? err.message : t("Hub sync failed"));
    } finally {
      onBusy(false);
    }
  }

  async function handleAddSource() {
    const clean = sourceInput.trim();
    if (!clean || core.mode !== "ready") return;
    onBusy(true);
    onError("");
    try {
      await saveHubSource(core, { indexUrl: clean, enabled: true });
      setSourceInput("");
      await onSourcesChanged();
      onNotice(`${t("Saved")}: ${clean}`);
    } catch (err) {
      onError(err instanceof Error ? err.message : t("Hub sync failed"));
    } finally {
      onBusy(false);
    }
  }

  async function handleDeleteSource(id: string) {
    if (core.mode !== "ready") return;
    onBusy(true);
    onError("");
    try {
      await deleteHubSource(core, id);
      await onSourcesChanged();
    } catch (err) {
      onError(err instanceof Error ? err.message : t("Error"));
    } finally {
      onBusy(false);
    }
  }

  async function copySignedJson(pkg: HubPackage) {
    try {
      await navigator.clipboard.writeText(formatSignedHubPackageJson(pkg));
      setCopiedId(pkg.id);
      setTimeout(() => setCopiedId(""), 1800);
    } catch {
      onNotice(t("Signed JSON ready"));
    }
  }

  return (
    <div className="trd-hub-controls">
      <div className="trd-hub-bar">
        <span className="subtle mono">{`${count} ${t("Verified")}`}</span>
        <div className="trd-inline-actions">
          <button
            type="button"
            className={`icon-button ${registriesOpen ? "is-selected" : ""}`}
            data-testid="hub-sources-toggle"
            aria-label={t("GitHub registries")}
            title={t("GitHub registries")}
            aria-expanded={registriesOpen}
            onClick={() => setRegistriesOpen((v) => !v)}
          >
            <Globe2 size={13} aria-hidden="true" />
          </button>
          <button
            type="button"
            className="trade-mini-btn"
            data-testid="hub-sync-btn"
            disabled={busy || core.mode !== "ready"}
            onClick={() => void handleSync()}
          >
            <RefreshCw size={12} aria-hidden="true" />
            <span>{t("Sync Hub")}</span>
          </button>
        </div>
      </div>

      {registriesOpen && (
        <div className="trd-hub-sources" data-testid="hub-sources-panel">
          <div className="trd-hub-add-row">
            <input
              type="text"
              data-testid="hub-source-input"
              aria-label={t("GitHub repo or index URL")}
              placeholder="owner/repo"
              value={sourceInput}
              onChange={(e) => setSourceInput(e.target.value)}
            />
            <button
              type="button"
              className="trade-mini-btn"
              data-testid="hub-add-source-btn"
              disabled={busy || !sourceInput.trim() || core.mode !== "ready"}
              onClick={() => void handleAddSource()}
            >
              <Plus size={12} aria-hidden="true" />
              <span>{t("Add")}</span>
            </button>
          </div>
          {sources.map((src) => (
            <div key={src.id} className="trd-hub-source-row">
              <div className="trd-hub-source-meta">
                <strong className="mono">{src.repo || src.name}</strong>
                {src.lastStatus && (
                  <span className="subtle mono">
                    {src.lastStatus === "ok"
                      ? `${src.lastCount ?? 0} synced`
                      : "cached"}
                  </span>
                )}
              </div>
              {!src.builtIn && (
                <button
                  type="button"
                  className="icon-button"
                  aria-label={`${t("Delete")} ${src.name}`}
                  disabled={busy}
                  onClick={() => void handleDeleteSource(src.id)}
                >
                  <Trash2 size={12} aria-hidden="true" />
                </button>
              )}
            </div>
          ))}
        </div>
      )}

      {lastPublished && (
        <div className="trd-list-row is-selected" data-testid="hub-share-card">
          <div className="trd-hub-source-meta">
            <strong>{lastPublished.name}</strong>
            <span className="subtle mono">
              {`Ed25519 ${lastPublished.authorPubKeyHex.slice(0, 8)}`}
            </span>
          </div>
          <div className="trd-inline-actions">
            <button
              type="button"
              className="trade-mini-btn"
              onClick={() => void copySignedJson(lastPublished)}
            >
              {copiedId === lastPublished.id ? (
                <Check size={12} aria-hidden="true" />
              ) : null}
              <span>
                {copiedId === lastPublished.id
                  ? t("Copied")
                  : t("Copy signed JSON")}
              </span>
            </button>
            <a
              className="trade-mini-btn"
              href={buildGitHubHubSubmissionUrl(lastPublished)}
              target="_blank"
              rel="noreferrer"
            >
              <ExternalLink size={12} aria-hidden="true" />
              <span>{t("GitHub PR")}</span>
            </a>
          </div>
        </div>
      )}
    </div>
  );
}
