import { useEffect, useRef, useState } from "react";
import { safeHttpsHref } from "../agents-v2";
import { useCore } from "../core";
import { useUI } from "../ui-preferences";
import { useWorkspace } from "../workspace";
import { Clock3 } from "../icons";
import { Badge, Disclosure, ToggleSwitch } from "./shared";
import {
  formatByteSize,
  isDevBuildVersion,
  readDesktopReleaseCheck,
  readSelfUpdateStatus,
  type DesktopReleaseCheckView,
  type SelfUpdateStatusView,
} from "../desktop-release";
import {
  readUpdatePreferences,
  type UpdatePolicy,
  type UpdatePreferencesView,
} from "../update-preferences";
import "../updates.css";

export function ApplicationUpdatesPanel() {
  const { t } = useUI();
  const core = useCore();
  const { appUpdate, setAppUpdate } = useWorkspace();
  const request = core.request;
  const [prefs, setPrefs] = useState<UpdatePreferencesView | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [scheduleOpen, setScheduleOpen] = useState(false);
  const [desktopRelease, setDesktopRelease] =
    useState<DesktopReleaseCheckView | null>(null);
  const [desktopReleaseError, setDesktopReleaseError] = useState("");
  const [desktopReleaseBusy, setDesktopReleaseBusy] = useState(false);
  const [selfUpdate, setSelfUpdate] = useState<SelfUpdateStatusView | null>(
    null,
  );
  const [applyBusy, setApplyBusy] = useState(false);
  const [applyError, setApplyError] = useState("");
  const [windowDirty, setWindowDirty] = useState(false);
  const [windowSaved, setWindowSaved] = useState(false);
  const session = useRef(new AbortController());
  const progress = useRef(new AbortController());
  const releaseRead = useRef(0);
  const pollTimer = useRef<number | undefined>(undefined);

  async function loadPreferences() {
    const { signal } = session.current;
    try {
      const value = readUpdatePreferences(
        await request("updates/preferences", "GET", undefined, signal),
      );
      if (!signal.aborted) setPrefs(value);
    } catch {
      if (!signal.aborted)
        setError("Update status unavailable. Refresh and try again.");
    }
  }

  async function checkDesktopRelease(manual = false) {
    const current = ++releaseRead.current;
    const { signal } = session.current;
    setDesktopReleaseBusy(manual);
    setDesktopReleaseError("");
    try {
      const checked = readDesktopReleaseCheck(
        await request("updates/desktop-release", "GET", undefined, signal),
      );
      if (current === releaseRead.current) setDesktopRelease(checked);
    } catch {
      if (current === releaseRead.current)
        setDesktopReleaseError("Could not check desktop release feed.");
    } finally {
      if (current === releaseRead.current) setDesktopReleaseBusy(false);
    }
  }

  function monitor(apply = false) {
    progress.current.abort();
    clearTimeout(pollTimer.current);
    progress.current = new AbortController();
    const { signal } = progress.current;
    let active = apply,
      target = "",
      requestId = "";
    const deadline = Date.now() + 300000;
    setApplyError("");
    setApplyBusy(apply);
    function finish(message = "") {
      setApplyBusy(false);
      setApplyError(message);
    }
    async function poll(post = false) {
      if (signal.aborted) return;
      if (Date.now() >= deadline)
        return finish(t("Restart timed out. Refresh the page."));
      try {
        const readSignal = AbortSignal.any([
          signal,
          AbortSignal.timeout(10000),
        ]);
        if (target) {
          const health = await request<{
            status: string;
            version: string;
            instanceId: string;
          }>("health", "GET", undefined, readSignal);
          if (signal.aborted) return;
          if (
            health.status === "ok" &&
            health.instanceId === core.instanceId &&
            health.version === target &&
            target !== core.version
          ) {
            window.location.reload();
            return;
          }
        } else {
          const next = readSelfUpdateStatus(
            await request(
              "updates/apply",
              post ? "POST" : "GET",
              post ? {} : undefined,
              readSignal,
            ),
          );
          if (signal.aborted) return;
          if (requestId && next.requestId !== requestId)
            return finish(
              t("Update status unavailable. Refresh and try again."),
            );
          requestId = next.requestId;
          setSelfUpdate(next);
          if (next.phase === "error")
            return finish(next.lastError || t("Could not start update."));
          if (
            next.restarting ||
            next.phase === "restarting" ||
            (next.phase === "up_to_date" &&
              next.lastAppliedAt &&
              next.targetVersion !== core.version)
          ) {
            if (!next.targetVersion)
              return finish(t("Restart timed out. Refresh the page."));
            target = next.targetVersion;
          } else if (next.phase === "idle" || next.phase === "up_to_date") {
            if (active && next.phase === "idle")
              return finish(
                t("Update status unavailable. Refresh and try again."),
              );
            if (active) void checkDesktopRelease();
            return finish();
          }
          active = true;
          setApplyBusy(true);
        }
      } catch {
        if (signal.aborted) return;
        if (post || !active)
          return finish(t("Update status unavailable. Refresh and try again."));
      }
      pollTimer.current = window.setTimeout(poll, 1000);
    }
    void poll(apply);
  }

  function refresh() {
    session.current.abort();
    session.current = new AbortController();
    setError("");
    void loadPreferences();
    void checkDesktopRelease();
    monitor();
  }

  useEffect(() => {
    setPrefs(null);
    setDesktopRelease(null);
    setSelfUpdate(null);
    setBusy(false);
    setWindowDirty(false);
    setWindowSaved(false);
    if (core.mode === "ready") refresh();
    return () => {
      session.current.abort();
      progress.current.abort();
      releaseRead.current++;
      clearTimeout(pollTimer.current);
    };
  }, [core.mode, core.connection, core.instanceId, core.version, request]);

  useEffect(() => {
    if (!desktopRelease || !selfUpdate || core.mode !== "ready") return;
    const available =
      desktopRelease.updateAvailable &&
      !(
        selfUpdate?.canApply === false &&
        isDevBuildVersion(desktopRelease.installedVersion)
      );
    setAppUpdate({
      available,
      latestVersion: available ? desktopRelease.latestVersion : "",
    });
  }, [desktopRelease, selfUpdate?.canApply, core.mode, setAppUpdate]);

  async function savePolicy(next: UpdatePolicy) {
    if (!prefs) return;
    const { signal } = session.current;
    const body = { revision: prefs.revision, action: "policy", policy: next };
    setPrefs({ ...prefs, policy: next });
    setBusy(true);
    setError("");
    try {
      const updated = readUpdatePreferences(
        await request("updates/preferences", "PUT", body, signal),
      );
      if (signal.aborted) return;
      setPrefs(updated);
      return true;
    } catch (e) {
      if (signal.aborted) return;
      const message =
        e instanceof Error ? e.message : "Could not save update settings.";
      setPrefs(prefs);
      void loadPreferences();
      setError(message);
    } finally {
      if (!signal.aborted) setBusy(false);
    }
  }

  return (
    <section className="panel" aria-labelledby="application-updates-title">
      <div className="panel-heading">
        <h2 id="application-updates-title">{t("Updates")}</h2>
        <button
          className="ghost"
          disabled={busy || applyBusy || core.mode !== "ready"}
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
            {core.version && (
              <div className="row spread">
                <span>{t("Installed")}</span>
                <span>{core.version}</span>
              </div>
            )}
            <div className="desktop-release">
              <div className="desktop-release-head">
                <span>
                  {core.connection?.location === "remote"
                    ? t("Server release")
                    : t("Release")}
                </span>
                <div className="desktop-release-actions">
                  <button
                    type="button"
                    className="secondary"
                    disabled={desktopReleaseBusy || busy || applyBusy}
                    onClick={() => void checkDesktopRelease(true)}
                  >
                    {desktopReleaseBusy
                      ? t("Checking…")
                      : t("Check for updates")}
                  </button>
                  {(desktopRelease?.updateAvailable ||
                    appUpdate.available ||
                    applyBusy ||
                    selfUpdate?.phase === "applying" ||
                    selfUpdate?.phase === "restarting") && (
                    <button
                      type="button"
                      className="primary"
                      disabled={
                        !selfUpdate?.canApply ||
                        applyBusy ||
                        busy ||
                        selfUpdate.phase === "applying" ||
                        selfUpdate.phase === "restarting"
                      }
                      title={
                        !selfUpdate?.canApply ? selfUpdate?.reason : undefined
                      }
                      onClick={() => monitor(true)}
                    >
                      {selfUpdate?.phase === "restarting"
                        ? t("Restarting Fased…")
                        : applyBusy || selfUpdate?.phase === "applying"
                          ? t("Updating…")
                          : t("Update now")}
                    </button>
                  )}
                </div>
              </div>
              {applyError && (
                <p role="alert">
                  {applyError}
                  {selfUpdate?.rolledBack ? ` (${t("Rolled back")})` : ""}
                </p>
              )}
              {desktopReleaseError && (
                <p role="alert">{t(desktopReleaseError)}</p>
              )}
              {selfUpdate && !selfUpdate.canApply && selfUpdate.reason && (
                <p className="subtle">{selfUpdate.reason}</p>
              )}
              {(selfUpdate?.lastCheckedAt || selfUpdate?.lastAppliedAt) && (
                <div className="desktop-release-meta">
                  {selfUpdate.lastCheckedAt ? (
                    <span>
                      {t("Last checked")}:{" "}
                      {new Date(selfUpdate.lastCheckedAt).toLocaleString()}
                    </span>
                  ) : null}
                  {selfUpdate.lastAppliedAt ? (
                    <span>
                      {t("Last updated")}:{" "}
                      {new Date(selfUpdate.lastAppliedAt).toLocaleString()}
                    </span>
                  ) : null}
                </div>
              )}
              {desktopRelease && (
                <>
                  <div className="desktop-release-head">
                    <span>
                      {t("Latest release")}: v{desktopRelease.latestVersion}
                    </span>
                    <div className="desktop-release-badges">
                      <Badge
                        tone={desktopRelease.updateAvailable ? "lime" : "muted"}
                      >
                        {t(
                          desktopRelease.updateAvailable
                            ? "Update available"
                            : "Up to date",
                        )}
                      </Badge>
                      {desktopRelease.manifestVerified && (
                        <Badge tone="ok">{t("Manifest verified")}</Badge>
                      )}
                      {!desktopRelease.signed && (
                        <Badge>{t("Unsigned installer")}</Badge>
                      )}
                    </div>
                  </div>
                  {desktopRelease.assets.length > 0 && (
                    <ul
                      className="desktop-release-assets"
                      aria-label={t("Release downloads")}
                    >
                      {desktopRelease.assets.map((asset) => (
                        <li key={asset.name} className="desktop-release-asset">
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
            {prefs && (
              <>
                <label>
                  {t("Mode")}
                  <select
                    aria-label={t("Update mode")}
                    value={prefs.policy.mode ?? "automatic"}
                    disabled={busy}
                    onChange={(e) =>
                      void savePolicy({
                        ...prefs.policy,
                        mode: e.target.value as "manual" | "automatic",
                      })
                    }
                  >
                    <option value="manual">{t("Manual")}</option>
                    <option value="automatic">{t("Automatic")}</option>
                  </select>
                </label>
                {prefs.policy.mode === "automatic" &&
                  (selfUpdate?.autoUpdateActive ? (
                    <p className="subtle">{t("Automatic updates active")}</p>
                  ) : (
                    !prefs.installAllowed && (
                      <p className="subtle">
                        {t("Automatic installation is not active.")}
                      </p>
                    )
                  ))}
                <ToggleSwitch
                  checked={prefs.policy.notify}
                  disabled={busy}
                  label={t("Show in inbox")}
                  onChange={(checked) =>
                    void savePolicy({ ...prefs.policy, notify: checked })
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
                    checked={!!prefs.policy.window}
                    disabled={busy}
                    label={t("Maintenance window")}
                    onChange={(checked) =>
                      void savePolicy({
                        ...prefs.policy,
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
                  {prefs.policy.window && (
                    <div className="actions" aria-label={t("Days")}>
                      {["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"].map(
                        (day, index) => (
                          <button
                            key={day}
                            className="secondary"
                            aria-pressed={prefs.policy.window!.days.includes(
                              index,
                            )}
                            disabled={busy}
                            onClick={() => {
                              const window = prefs.policy.window!;
                              const days = window.days.includes(index)
                                ? window.days.filter((d) => d !== index)
                                : [...window.days, index].sort();
                              if (!days.length) {
                                setError("Choose at least one day.");
                                return;
                              }
                              setPrefs({
                                ...prefs,
                                policy: {
                                  ...prefs.policy,
                                  window: { ...window, days },
                                },
                              });
                              setWindowDirty(true);
                              setWindowSaved(false);
                            }}
                          >
                            {t(day)}
                          </button>
                        ),
                      )}
                    </div>
                  )}
                  {prefs.policy.window && (
                    <div className="row">
                      <label>
                        {t("Timezone")}
                        <input
                          value={prefs.policy.window.timeZone}
                          disabled={busy}
                          onChange={(e) => {
                            setPrefs({
                              ...prefs,
                              policy: {
                                ...prefs.policy,
                                window: {
                                  ...prefs.policy.window!,
                                  timeZone: e.target.value,
                                },
                              },
                            });
                            setWindowDirty(true);
                            setWindowSaved(false);
                          }}
                        />
                      </label>
                      <label>
                        {t("From")}
                        <input
                          type="time"
                          value={prefs.policy.window.start}
                          disabled={busy}
                          onChange={(e) => {
                            setPrefs({
                              ...prefs,
                              policy: {
                                ...prefs.policy,
                                window: {
                                  ...prefs.policy.window!,
                                  start: e.target.value,
                                },
                              },
                            });
                            setWindowDirty(true);
                            setWindowSaved(false);
                          }}
                        />
                      </label>
                      <label>
                        {t("To")}
                        <input
                          type="time"
                          value={prefs.policy.window.end}
                          disabled={busy}
                          onChange={(e) => {
                            setPrefs({
                              ...prefs,
                              policy: {
                                ...prefs.policy,
                                window: {
                                  ...prefs.policy.window!,
                                  end: e.target.value,
                                },
                              },
                            });
                            setWindowDirty(true);
                            setWindowSaved(false);
                          }}
                        />
                      </label>
                      <button
                        className={windowDirty ? "primary" : "secondary"}
                        disabled={busy}
                        onClick={async () => {
                          if (!(await savePolicy(prefs.policy))) return;
                          setWindowDirty(false);
                          setWindowSaved(true);
                        }}
                      >
                        {windowSaved && !windowDirty ? t("Saved") : t("Save")}
                      </button>
                    </div>
                  )}
                  {prefs.policy.pin && (
                    <div className="row">
                      <span>{t("Version pinned")}</span>
                      <button
                        className="ghost"
                        disabled={busy}
                        onClick={() =>
                          void savePolicy({ ...prefs.policy, pin: undefined })
                        }
                      >
                        {t("Unpin")}
                      </button>
                    </div>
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
