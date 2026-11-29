import { useCallback, useEffect, useRef, useState } from "react";
import { safeHttpsHref } from "../agents-v2";
import { useCore } from "../core";
import { useUI } from "../ui-preferences";
import { useWorkspace } from "../workspace";
import { Clock3 } from "../icons";
import { Badge, Disclosure, ToggleSwitch } from "./shared";
import {
  applicationUpdateLabels,
  readApplicationUpdates,
  type ApplicationUpdateView,
} from "../application-updates";
import {
  formatByteSize,
  readDesktopReleaseCheck,
  type DesktopReleaseCheckView,
} from "../desktop-release";
import type { UpdatePolicy } from "../update-preferences";
import "../updates.css";
export function ApplicationUpdatesPanel() {
  const { t } = useUI();
  const core = useCore();
  const { setAppUpdate } = useWorkspace();
  const request = core.request;
  const [view, setView] = useState<ApplicationUpdateView | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [review, setReview] = useState<ApplicationUpdateView | null>(null);
  const [scheduleOpen, setScheduleOpen] = useState(false);
  const [desktopRelease, setDesktopRelease] =
    useState<DesktopReleaseCheckView | null>(null);
  const [desktopReleaseError, setDesktopReleaseError] = useState("");
  const [desktopReleaseBusy, setDesktopReleaseBusy] = useState(false);
  const epoch = useRef(0);
  const refresh = useCallback(async () => {
    const n = ++epoch.current;
    try {
      const v = readApplicationUpdates(
        await request("updates/application"),
        core.instanceId,
      );
      if (n === epoch.current) {
        setView(v);
        setError("");
        if (v.controllerAvailable) {
          const avail =
            v.operation.phase === "available" ||
            Boolean(v.notice && !v.notice.read);
          setAppUpdate({
            available: avail,
            latestVersion: avail ? (v.operation.release?.version ?? "") : "",
          });
        }
      }
    } catch {
      if (n === epoch.current) {
        setView(null);
        setError("Update status unavailable. Refresh and try again.");
      }
    }
  }, [request, core.instanceId]);
  useEffect(() => {
    if (core.mode === "ready") void refresh();
    else {
      setView(null);
      setDesktopRelease(null);
      setDesktopReleaseError("");
    }
    return () => {
      epoch.current++;
    };
  }, [core.mode, refresh]);
  async function checkDesktopRelease() {
    setDesktopReleaseBusy(true);
    setDesktopReleaseError("");
    try {
      const checked = readDesktopReleaseCheck(
        await request("updates/desktop-release"),
      );
      setDesktopRelease(checked);
      setAppUpdate({
        available: checked.updateAvailable,
        latestVersion: checked.updateAvailable ? checked.latestVersion : "",
      });
    } catch (e) {
      setDesktopRelease(null);
      setDesktopReleaseError(
        e instanceof Error
          ? e.message
          : "Could not check desktop release feed.",
      );
    } finally {
      setDesktopReleaseBusy(false);
    }
  }
  const phase = view?.operation.phase;
  const running = ["check-queued", "checking", "queued", "applying"].includes(
    phase ?? "",
  );
  useEffect(() => {
    if (!running) return;
    const timer = setInterval(() => void refresh(), 1000);
    return () => clearInterval(timer);
  }, [running, refresh]);
  async function action(name: string, reviewed = view) {
    if (!reviewed) return;
    setBusy(true);
    setError("");
    try {
      // A CLI or another tab may have checked since this panel was opened.
      // Refresh only this metadata action; never retry Apply or recovery.
      let current = reviewed;
      if (name === "check") {
        current = readApplicationUpdates(
          await request("updates/application"),
          core.instanceId,
        );
        if (
          !current.controllerAvailable ||
          [
            "check-queued",
            "checking",
            "queued",
            "applying",
            "recovery",
          ].includes(current.operation.phase)
        ) {
          setView(current);
          setReview(null);
          return;
        }
      }
      const value = await request("updates/application", "POST", {
        action: name,
        revision: current.revision,
        policyRevision: current.policyRevision,
        ...(name === "apply"
          ? { manifestSha256: reviewed.operation.release?.manifestSha256 }
          : {}),
      });
      setView(readApplicationUpdates(value, core.instanceId));
      setReview(null);
    } catch (e) {
      const message =
        e instanceof Error
          ? e.message
          : "Could not update. Refresh before retrying.";
      await refresh();
      setError(message);
    } finally {
      setBusy(false);
    }
  }
  async function policy(next: UpdatePolicy) {
    if (!view) return;
    const previous = view;
    setView({ ...view, policy: next });
    setBusy(true);
    setError("");
    try {
      await request("updates/preferences", "PUT", {
        revision: view.policyRevision,
        action: "policy",
        policy: next,
      });
      await refresh();
    } catch (e) {
      const message =
        e instanceof Error ? e.message : "Could not save update settings.";
      setView(previous);
      await refresh();
      setError(message);
    } finally {
      setBusy(false);
    }
  }
  const release = view?.operation.release;
  return (
    <section className="panel" aria-labelledby="application-updates-title">
      <div className="panel-heading">
        <h2 id="application-updates-title">{t("Updates")}</h2>
        <button
          className="ghost"
          disabled={busy || core.mode !== "ready"}
          onClick={() => void refresh()}
        >
          {t("Refresh")}
        </button>
      </div>
      <div className="settings-body">
        {core.mode !== "ready" ? (
          <p>{t("Connect and sign in to view updates.")}</p>
        ) : (
          <>
            {error && <p role="alert">{t(error)}</p>}
            {view && (
              <>
                <div className="row spread">
                  <span>{t("Installed")}</span>
                  <span>{view.installedVersion}</span>
                </div>
                <p role="status">
                  {t(
                    view.controllerAvailable
                      ? applicationUpdateLabels[view.operation.phase]
                      : "Release channel unavailable",
                  )}
                </p>
                {!view.controllerAvailable && (
                  <>
                    <p className="subtle">
                      {t(
                        "Updates stay off until the trusted release channel is ready.",
                      )}
                    </p>
                    <div className="desktop-release">
                      <div className="desktop-release-head">
                        <span>{t("Desktop release")}</span>
                        <button
                          type="button"
                          className="secondary"
                          disabled={desktopReleaseBusy || busy}
                          onClick={() => void checkDesktopRelease()}
                        >
                          {desktopReleaseBusy
                            ? t("Checking…")
                            : t("Check desktop release")}
                        </button>
                      </div>
                      {desktopReleaseError && (
                        <p role="alert">{t(desktopReleaseError)}</p>
                      )}
                      {desktopRelease && (
                        <>
                          <div className="desktop-release-head">
                            <span>
                              {t("Latest release")}: v
                              {desktopRelease.latestVersion}
                            </span>
                            <div className="desktop-release-badges">
                              <Badge
                                tone={
                                  desktopRelease.updateAvailable
                                    ? "lime"
                                    : "muted"
                                }
                              >
                                {t(
                                  desktopRelease.updateAvailable
                                    ? "Update available"
                                    : "Up to date",
                                )}
                              </Badge>
                              {!desktopRelease.signed && (
                                <Badge>{t("Unsigned")}</Badge>
                              )}
                            </div>
                          </div>
                          {desktopRelease.assets.length > 0 && (
                            <ul
                              className="desktop-release-assets"
                              aria-label={t("Verified downloads")}
                            >
                              {desktopRelease.assets.map((asset) => (
                                <li
                                  key={asset.name}
                                  className="desktop-release-asset"
                                >
                                  {safeHttpsHref(asset.url) ? (
                                    <a
                                      href={safeHttpsHref(asset.url)}
                                      target="_blank"
                                      rel="noopener noreferrer"
                                    >
                                      {asset.name}
                                    </a>
                                  ) : (
                                    <span>{asset.name}</span>
                                  )}
                                  <span className="desktop-release-meta">
                                    <span>{formatByteSize(asset.bytes)}</span>
                                    <code title={asset.sha256}>
                                      {asset.sha256.slice(0, 12)}…
                                    </code>
                                  </span>
                                </li>
                              ))}
                            </ul>
                          )}
                          {safeHttpsHref(desktopRelease.releaseUrl) && (
                            <div className="desktop-release-meta">
                              <a
                                href={safeHttpsHref(desktopRelease.releaseUrl)}
                                target="_blank"
                                rel="noopener noreferrer"
                              >
                                {t("Release notes")}
                              </a>
                            </div>
                          )}
                        </>
                      )}
                    </div>
                  </>
                )}
                {view.operation.failure && (
                  <p role="alert">{t(view.operation.failure)}</p>
                )}
                {release && (
                  <div className="row spread">
                    <span>{t("Available")}</span>
                    <span>{release.version}</span>
                  </div>
                )}
                <div className="actions">
                  <button
                    className="secondary"
                    disabled={
                      busy ||
                      running ||
                      !view.controllerAvailable ||
                      phase === "recovery"
                    }
                    onClick={() => void action("check")}
                  >
                    {t("Check")}
                  </button>
                  {phase === "available" && (
                    <button
                      className="primary"
                      disabled={busy}
                      onClick={() => setReview(view)}
                    >
                      {t("Update")}
                    </button>
                  )}
                  {phase === "recovery" && (
                    <button
                      className="secondary"
                      disabled={busy || !view.controllerAvailable}
                      onClick={() => void action("recover")}
                    >
                      {t("Check recovery")}
                    </button>
                  )}
                </div>
                {review && release && (
                  <section className="panel" aria-label={t("Review update")}>
                    <h3>{t("Review update")}</h3>
                    <p>
                      {t("Version")}: {review.operation.release?.version}
                    </p>
                    <p>
                      {t(
                        "Your data stays in this instance. Active work may delay the update.",
                      )}
                    </p>
                    <div className="actions">
                      <button
                        className="secondary"
                        disabled={busy}
                        onClick={() => setReview(null)}
                      >
                        {t("Cancel")}
                      </button>
                      <button
                        className="primary"
                        disabled={busy}
                        onClick={() => void action("apply", review)}
                      >
                        {t("Update now")}
                      </button>
                    </div>
                  </section>
                )}
                <label>
                  {t("Mode")}
                  <select
                    aria-label={t("Update mode")}
                    value={view.policy.mode ?? "manual"}
                    disabled={busy || running}
                    onChange={(e) =>
                      void policy({
                        ...view.policy,
                        mode: e.target.value as "manual" | "automatic",
                      })
                    }
                  >
                    <option value="manual">{t("Manual")}</option>
                    <option value="automatic">{t("Automatic")}</option>
                  </select>
                </label>
                {view.policy.mode === "automatic" &&
                  !view.activationEnabled && (
                    <p className="subtle">
                      {t("Automatic installation is not active.")}
                    </p>
                  )}
                <ToggleSwitch
                  checked={view.policy.notify}
                  disabled={busy || running}
                  label={t("Show in inbox")}
                  onChange={(checked) =>
                    void policy({ ...view.policy, notify: checked })
                  }
                />
                <Disclosure
                  label={t("Schedule and version")}
                  icon={<Clock3 size={14} />}
                  open={scheduleOpen}
                  onOpenChange={setScheduleOpen}
                  className="update-schedule-disclosure"
                >
                  <ToggleSwitch
                    checked={!!view.policy.window}
                    disabled={busy || running}
                    label={t("Maintenance window")}
                    onChange={(checked) =>
                      void policy({
                        ...view.policy,
                        window: checked
                          ? {
                              timeZone:
                                Intl.DateTimeFormat().resolvedOptions()
                                  .timeZone || "UTC",
                              days: [0, 1, 2, 3, 4, 5, 6],
                              start: "02:00",
                              end: "04:00",
                            }
                          : undefined,
                      })
                    }
                  />
                  {view.policy.window && (
                    <div className="actions" aria-label={t("Days")}>
                      {["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"].map(
                        (day, index) => (
                          <button
                            key={day}
                            className="secondary"
                            aria-pressed={view.policy.window!.days.includes(
                              index,
                            )}
                            disabled={busy}
                            onClick={() => {
                              const window = view.policy.window!;
                              const days = window.days.includes(index)
                                ? window.days.filter((d) => d !== index)
                                : [...window.days, index].sort();
                              if (!days.length) {
                                setError("Choose at least one day.");
                                return;
                              }
                              setView({
                                ...view,
                                policy: {
                                  ...view.policy,
                                  window: { ...window, days },
                                },
                              });
                            }}
                          >
                            {t(day)}
                          </button>
                        ),
                      )}
                    </div>
                  )}
                  {view.policy.window && (
                    <div className="row">
                      <label>
                        {t("Timezone")}
                        <input
                          value={view.policy.window.timeZone}
                          disabled={busy}
                          onChange={(e) =>
                            setView({
                              ...view,
                              policy: {
                                ...view.policy,
                                window: {
                                  ...view.policy.window!,
                                  timeZone: e.target.value,
                                },
                              },
                            })
                          }
                        />
                      </label>
                      <label>
                        {t("From")}
                        <input
                          type="time"
                          value={view.policy.window.start}
                          disabled={busy}
                          onChange={(e) =>
                            setView({
                              ...view,
                              policy: {
                                ...view.policy,
                                window: {
                                  ...view.policy.window!,
                                  start: e.target.value,
                                },
                              },
                            })
                          }
                        />
                      </label>
                      <label>
                        {t("To")}
                        <input
                          type="time"
                          value={view.policy.window.end}
                          disabled={busy}
                          onChange={(e) =>
                            setView({
                              ...view,
                              policy: {
                                ...view.policy,
                                window: {
                                  ...view.policy.window!,
                                  end: e.target.value,
                                },
                              },
                            })
                          }
                        />
                      </label>
                      <button
                        className="secondary"
                        disabled={busy}
                        onClick={() => void policy(view.policy)}
                      >
                        {t("Save")}
                      </button>
                    </div>
                  )}
                  {view.policy.pin ? (
                    <div className="row">
                      <span>{t("Version pinned")}</span>
                      <button
                        className="ghost"
                        disabled={busy}
                        onClick={() =>
                          void policy({ ...view.policy, pin: undefined })
                        }
                      >
                        {t("Unpin")}
                      </button>
                    </div>
                  ) : (
                    release && (
                      <button
                        className="ghost"
                        disabled={busy}
                        onClick={() =>
                          void policy({
                            ...view.policy,
                            pin: {
                              sequence: release.sequence,
                              manifestSha256: release.manifestSha256,
                            },
                          })
                        }
                      >
                        {t("Pin release")}
                      </button>
                    )
                  )}
                </Disclosure>
              </>
            )}
          </>
        )}
      </div>
    </section>
  );
}
