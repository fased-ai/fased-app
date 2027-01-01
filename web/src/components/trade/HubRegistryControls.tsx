import { useEffect, useState } from "react";
import type {
  CoreRequester,
  HubInstallPin,
  HubPackage,
  HubPackageDiff,
  HubPackageVersion,
  HubSource,
  InstallBindings,
} from "../../hub-library";
import {
  buildGitHubHubSubmissionUrl,
  deleteHubSource,
  formatSignedHubPackageJson,
  getHubPackageDiff,
  hubTrustTierBadge,
  hubReplayLabel,
  isLocalCollisionError,
  listHubPackageVersions,
  parseTaskFlowMeta,
  saveHubSource,
  syncHubCatalog,
  hubSyncNotice,
} from "../../hub-library";
import { useUI } from "../../ui-preferences";
import {
  Check,
  Copy,
  ExternalLink,
  GitFork,
  Globe2,
  Plus,
  RefreshCw,
  Shield,
  ShieldCheck,
  Trash2,
} from "../../icons";
import { Dialog } from "../shared";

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
      onNotice(hubSyncNotice(res, t));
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

export function HubTrustPill({ pkg }: { pkg: HubPackage }) {
  const { t } = useUI();
  const badge = hubTrustTierBadge(pkg, t);
  return (
    <span className={`trade-source-pill trd-trust-pill is-${badge.tone}`}>
      {badge.tone === "verified" || badge.tone === "builtin" ? (
        <ShieldCheck size={11} aria-hidden="true" />
      ) : (
        <Shield size={11} aria-hidden="true" />
      )}
      <span>{badge.label}</span>
    </span>
  );
}

export function HubCapabilityBadges({
  pkg,
  compact = false,
}: {
  pkg: HubPackage;
  compact?: boolean;
}) {
  const { t } = useUI();
  const meta = parseTaskFlowMeta(pkg);
  const replay = hubReplayLabel(pkg, t);
  if (!meta)
    return replay ? <span className="trade-source-pill">{replay}</span> : null;
  const caps = meta.capabilities;
  const venues = caps?.venues ?? meta.requires?.venues ?? [];
  const paper = meta.proofReceipts?.paperJournal;
  return (
    <>
      {caps && (
        <span className="trade-source-pill">
          {caps.deterministicOnly ? t("Zero-AI") : t("AI Prompt")}
        </span>
      )}
      {caps?.requiresRuleAudit && (
        <span className="trade-source-pill">{t("Rule Audit")}</span>
      )}
      {(replay || paper?.anonymized) && (
        <span className="trade-source-pill">{replay || t("Paper Proof")}</span>
      )}
      {meta.forkedFrom?.packageId && (
        <span className="trade-source-pill">
          <GitFork size={10} aria-hidden="true" />
          <span>{t("Forked")}</span>
        </span>
      )}
      {!compact &&
        venues.slice(0, 3).map((v) => (
          <span key={v} className="trade-source-pill mono">
            {v}
          </span>
        ))}
    </>
  );
}

export function HubInspectModal({
  pkg,
  core,
  busy,
  onInstall,
  onFork,
  onNotice,
  onClose,
}: {
  pkg: HubPackage | null;
  core: CoreRequester & { mode: string };
  busy: boolean;
  onInstall: (
    pkgId: string,
    bindings?: InstallBindings,
    pin?: HubInstallPin,
  ) => Promise<void> | void;
  onFork?: (pkgId: string, bindings?: InstallBindings) => Promise<void> | void;
  onNotice: (msg: string) => void;
  onClose: () => void;
}) {
  const { t } = useUI();
  const [versions, setVersions] = useState<HubPackageVersion[]>([]);
  const [selectedVer, setSelectedVer] = useState("");
  const [against, setAgainst] = useState<"local" | "previous">("local");
  const [viewMode, setViewMode] = useState<"diff" | "raw">("diff");
  const [diff, setDiff] = useState<HubPackageDiff | null>(null);
  const [loading, setLoading] = useState(false);
  const [errMsg, setErrMsg] = useState("");
  const [collisionPrompt, setCollisionPrompt] = useState("");
  const [copied, setCopied] = useState(false);
  const [bindVenue, setBindVenue] = useState("");
  const [bindSymbol, setBindSymbol] = useState("");
  const [bindMaxSpend, setBindMaxSpend] = useState("");
  const [bindDailyLoss, setBindDailyLoss] = useState("");

  useEffect(() => {
    if (!pkg) return;
    setSelectedVer(pkg.version);
    setAgainst("local");
    setViewMode("diff");
    setDiff(null);
    setErrMsg("");
    setCollisionPrompt("");
    const meta = parseTaskFlowMeta(pkg);
    setBindVenue(meta?.venue || meta?.requires?.venues?.[0] || "");
    setBindSymbol(meta?.symbol || "");
    setBindMaxSpend(
      meta?.maxSpendUsd && meta.maxSpendUsd > 0 ? String(meta.maxSpendUsd) : "",
    );
    setBindDailyLoss(
      meta?.dailyLossCapUsd && meta.dailyLossCapUsd > 0
        ? String(meta.dailyLossCapUsd)
        : "",
    );
  }, [pkg?.id, pkg?.version]);

  useEffect(() => {
    if (!pkg || core.mode !== "ready") return;
    let cancelled = false;
    void listHubPackageVersions(core, pkg.id)
      .then((res) => {
        if (!cancelled) setVersions(res.versions ?? []);
      })
      .catch(() => {
        if (!cancelled) setVersions([]);
      });
    return () => {
      cancelled = true;
    };
  }, [pkg?.id, pkg?.version, core]);

  useEffect(() => {
    if (!pkg || core.mode !== "ready") return;
    let cancelled = false;
    setLoading(true);
    setErrMsg("");
    void getHubPackageDiff(core, pkg.id, {
      version: selectedVer || pkg.version,
      against,
    })
      .then((res) => {
        if (!cancelled) setDiff(res);
      })
      .catch((err) => {
        if (!cancelled) {
          setErrMsg(err instanceof Error ? err.message : t("Error"));
        }
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [pkg?.id, selectedVer, against, core]);

  if (!pkg) return null;

  const flowMeta = parseTaskFlowMeta(pkg);
  const activeVersionRow =
    versions.find((v) => v.version === (selectedVer || pkg.version)) ?? null;
  const pinnedVersion = activeVersionRow?.version || selectedVer || pkg.version;
  const pinnedSha256 = activeVersionRow?.payloadSha256 || pkg.payloadSha256;
  const currentVersion =
    pinnedVersion === pkg.version && pinnedSha256 === pkg.payloadSha256;

  async function runPinnedInstall(extra?: Partial<HubInstallPin>) {
    if (!pkg) return;
    setErrMsg("");
    setCollisionPrompt("");
    try {
      await onInstall(pkg.id, collectBindings(), {
        version: pinnedVersion,
        payloadSha256: pinnedSha256,
        ...extra,
      });
    } catch (err) {
      const msg = err instanceof Error ? err.message : t("Error");
      if (isLocalCollisionError(err)) {
        setCollisionPrompt(msg);
      } else {
        setErrMsg(msg);
      }
    }
  }

  function collectBindings(): InstallBindings | undefined {
    if (pkg?.kind !== "task_flow") return undefined;
    const maxSpendNum = Number(bindMaxSpend);
    const dailyLossNum = Number(bindDailyLoss);
    const out: InstallBindings = {};
    if (bindVenue.trim()) out.venue = bindVenue.trim();
    if (bindSymbol.trim()) out.symbol = bindSymbol.trim().toUpperCase();
    if (Number.isFinite(maxSpendNum) && maxSpendNum > 0) {
      out.maxSpendUsd = maxSpendNum;
    }
    if (Number.isFinite(dailyLossNum) && dailyLossNum > 0) {
      out.dailyLossCapUsd = dailyLossNum;
    }
    return Object.keys(out).length > 0 ? out : undefined;
  }

  async function handleCopyJson() {
    if (!pkg) return;
    try {
      await navigator.clipboard.writeText(formatSignedHubPackageJson(pkg));
      setCopied(true);
      setTimeout(() => setCopied(false), 1800);
    } catch {
      onNotice(t("Signed JSON ready"));
    }
  }

  return (
    <Dialog
      title={`${t("Package Inspector")} · ${pkg.name}`}
      onClose={onClose}
      wide
    >
      <div className="trd-hub-inspect" data-testid="hub-inspect-modal">
        <div className="trd-hub-inspect-meta">
          <div className="trd-inline-actions">
            <HubTrustPill pkg={pkg} />
            <span className="trade-source-pill">{pkg.kind}</span>
            {pkg.verified4Gate && (
              <span className="trade-source-pill">{t("4-Gate Verified")}</span>
            )}
            {currentVersion && <HubCapabilityBadges pkg={pkg} />}
          </div>
          <div className="trd-inline-actions">
            <label className="subtle mono">
              {t("Version history")}
              <select
                data-testid="hub-version-select"
                className="trd-hub-ver-select"
                value={selectedVer || pkg.version}
                onChange={(e) => setSelectedVer(e.target.value)}
              >
                {versions.length > 0 ? (
                  versions.map((v) => (
                    <option key={v.version} value={v.version}>
                      {`v${v.version}`}
                    </option>
                  ))
                ) : (
                  <option value={pkg.version}>{`v${pkg.version}`}</option>
                )}
              </select>
            </label>
          </div>
        </div>

        {pkg.description && <p className="subtle">{pkg.description}</p>}

        <div className="trd-hub-inspect-keys mono subtle">
          <span>{`${t("Author key")}: ${pkg.authorName || pkg.id} (${pkg.authorPubKeyHex.slice(0, 12)})`}</span>
          {pinnedSha256 && (
            <span>{`SHA-256: ${pinnedSha256.slice(0, 12)}`}</span>
          )}
          {pkg.maintainerPubKeyHex && (
            <span>{`${t("Maintainer key")}: ${pkg.maintainerPubKeyHex.slice(0, 12)}`}</span>
          )}
          {flowMeta?.forkedFrom?.packageId && (
            <span>
              {`${t("Forked from")}: ${flowMeta.forkedFrom.packageId} v${flowMeta.forkedFrom.version}`}
            </span>
          )}
        </div>

        {currentVersion && flowMeta?.proofReceipts?.paperJournal && (
          <div
            className="trd-hub-proof-bar mono"
            data-testid="hub-paper-proof-bar"
          >
            <span>{`${flowMeta.proofReceipts.paperJournal.windowDays}d ${t("Paper Proof")}`}</span>
            <span>{`${flowMeta.proofReceipts.paperJournal.tradeCount} ${t("Trades")}`}</span>
            <span>{`${flowMeta.proofReceipts.paperJournal.winRatePct.toFixed(1)}% WR`}</span>
            <span>
              {`${flowMeta.proofReceipts.paperJournal.netPnlUsd >= 0 ? "+" : ""}$${flowMeta.proofReceipts.paperJournal.netPnlUsd.toFixed(2)}`}
            </span>
          </div>
        )}

        {pkg.kind === "task_flow" && (
          <div className="trd-hub-bind-box" data-testid="hub-bind-review">
            <div className="trd-hub-bind-head">
              <strong>{t("Bind & Review")}</strong>
              <span className="trade-source-pill mono">
                {t("Paper · Draft · Manual")}
              </span>
            </div>
            <div className="trd-hub-bind-grid">
              <label>
                <span>{t("Venue")}</span>
                <input
                  type="text"
                  data-testid="hub-bind-venue"
                  placeholder="hyperliquid"
                  value={bindVenue}
                  onChange={(e) => setBindVenue(e.target.value)}
                />
              </label>
              <label>
                <span>{t("Symbol")}</span>
                <input
                  type="text"
                  data-testid="hub-bind-symbol"
                  placeholder="BTC"
                  value={bindSymbol}
                  onChange={(e) => setBindSymbol(e.target.value)}
                />
              </label>
              <label>
                <span>{t("Max Spend $")}</span>
                <input
                  type="number"
                  min={0}
                  step="any"
                  data-testid="hub-bind-max-spend"
                  placeholder="250"
                  value={bindMaxSpend}
                  onChange={(e) => setBindMaxSpend(e.target.value)}
                />
              </label>
              <label>
                <span>{t("Daily Loss Cap $")}</span>
                <input
                  type="number"
                  min={0}
                  step="any"
                  data-testid="hub-bind-daily-loss"
                  placeholder="100"
                  value={bindDailyLoss}
                  onChange={(e) => setBindDailyLoss(e.target.value)}
                />
              </label>
            </div>
          </div>
        )}

        <div className="trd-hub-inspect-toolbar">
          <div className="trd-inline-actions">
            <button
              type="button"
              className={`trade-mini-btn ${viewMode === "diff" && against === "local" ? "is-active" : ""}`}
              data-testid="hub-diff-local-btn"
              onClick={() => {
                setViewMode("diff");
                setAgainst("local");
              }}
            >
              {t("Diff vs local")}
            </button>
            <button
              type="button"
              className={`trade-mini-btn ${viewMode === "diff" && against === "previous" ? "is-active" : ""}`}
              data-testid="hub-diff-prev-btn"
              onClick={() => {
                setViewMode("diff");
                setAgainst("previous");
              }}
            >
              {t("Diff vs previous")}
            </button>
            <button
              type="button"
              className={`trade-mini-btn ${viewMode === "raw" ? "is-active" : ""}`}
              data-testid="hub-raw-payload-btn"
              onClick={() => setViewMode("raw")}
            >
              {t("Raw payload")}
            </button>
          </div>
          {diff && viewMode === "diff" && (
            <span className="subtle mono">
              {`${diff.baseLabel} -> ${diff.targetLabel} · +${diff.additions} / -${diff.deletions}`}
            </span>
          )}
        </div>

        {errMsg && <div className="trade-error">{errMsg}</div>}

        {collisionPrompt && (
          <div
            className="trd-hub-bind-box"
            data-testid="hub-collision-prompt"
            role="alert"
          >
            <div className="trade-error">{collisionPrompt}</div>
            <div className="trd-inline-actions">
              <button
                type="button"
                className="wt-btn-rose-sm"
                data-testid="hub-install-copy-btn"
                disabled={busy || core.mode !== "ready"}
                onClick={() => void runPinnedInstall({ installAsCopy: true })}
              >
                {t("Copy")}
              </button>
              <button
                type="button"
                className="trade-mini-btn"
                data-testid="hub-install-overwrite-btn"
                disabled={busy || core.mode !== "ready"}
                onClick={() =>
                  void runPinnedInstall({ overwriteConfirm: true })
                }
              >
                {t("Replace")}
              </button>
            </div>
          </div>
        )}

        {viewMode === "raw" ? (
          <pre className="trd-hub-diff-view mono">
            {diff?.targetPayload || pkg.payload}
          </pre>
        ) : loading && !diff ? (
          <div className="trd-empty-hint subtle">{t("Loading...")}</div>
        ) : diff && diff.lines.length > 0 ? (
          <div className="trd-hub-diff-view mono" data-testid="hub-diff-lines">
            {diff.lines.map((line, idx) => (
              <div key={idx} className={`trd-diff-line is-${line.kind}`}>
                <span className="trd-diff-num">
                  {line.kind === "del"
                    ? line.oldLine || ""
                    : line.newLine || line.oldLine || ""}
                </span>
                <span className="trd-diff-sign">
                  {line.kind === "add" ? "+" : line.kind === "del" ? "-" : " "}
                </span>
                <span className="trd-diff-text">{line.text}</span>
              </div>
            ))}
          </div>
        ) : (
          <div className="trd-empty-hint subtle">
            {t("No changes detected")}
          </div>
        )}

        <div className="trd-hub-inspect-foot">
          <button
            type="button"
            className="trade-mini-btn"
            onClick={() => void handleCopyJson()}
          >
            {copied ? (
              <Check size={12} aria-hidden="true" />
            ) : (
              <Copy size={12} aria-hidden="true" />
            )}
            <span>{copied ? t("Copied") : t("Copy signed JSON")}</span>
          </button>
          <div className="trd-inline-actions">
            {pkg.kind === "task_flow" && onFork && (
              <button
                type="button"
                className="trade-mini-btn"
                data-testid="hub-inspect-fork-btn"
                disabled={busy || core.mode !== "ready"}
                onClick={() => void onFork(pkg.id, collectBindings())}
              >
                <GitFork size={12} aria-hidden="true" />
                <span>{t("Fork")}</span>
              </button>
            )}
            <button
              type="button"
              className="wt-btn-rose-sm"
              data-testid="hub-inspect-install-btn"
              disabled={busy || core.mode !== "ready"}
              onClick={() => void runPinnedInstall()}
            >
              <span>{pkg.installed ? t("Reinstall") : t("Install")}</span>
            </button>
          </div>
        </div>
      </div>
    </Dialog>
  );
}
