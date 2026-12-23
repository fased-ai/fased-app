import { useCallback, useEffect, useRef, useState } from "react";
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
  const epoch = useRef(0);
  const pollTimer = useRef<number | null>(null);

  const stopPolling = useCallback(() => {
    if (pollTimer.current !== null) {
      window.clearTimeout(pollTimer.current);
      pollTimer.current = null;
    }
  }, []);

  const refresh = useCallback(async () => {
    const n = ++epoch.current;
    // Preferences are local. A stalled release feed must not hide the policy.
    const status = Promise.allSettled([
      request("updates/apply"),
      request("updates/desktop-release"),
    ]);
    try {
      const value = await request("updates/preferences");
      if (n !== epoch.current) return;
      setPrefs(readUpdatePreferences(value));
      setError("");
    } catch {
      if (n !== epoch.current) return;
      setPrefs(null);
      setError("Update status unavailable. Refresh and try again.");
    }
    const [selfRes, releaseRes] = await status;
    if (n !== epoch.current) return;
    let nextSelf: SelfUpdateStatusView | null = null;
    if (selfRes.status === "fulfilled") {
      try {
        nextSelf = readSelfUpdateStatus(selfRes.value);
        setSelfUpdate(nextSelf);
      } catch {
        setSelfUpdate(null);
      }
    }
    if (releaseRes.status === "fulfilled") {
      try {
        const checked = readDesktopReleaseCheck(releaseRes.value);
        setDesktopRelease(checked);
        setDesktopReleaseError("");
        const unsignedDevBuild =
          nextSelf?.canApply === false &&
          isDevBuildVersion(checked.installedVersion);
        setAppUpdate({
          available: checked.updateAvailable && !unsignedDevBuild,
          latestVersion:
            checked.updateAvailable && !unsignedDevBuild
              ? checked.latestVersion
              : "",
        });
      } catch {
        // Ignore unparseable background release payload; user can click Check for updates.
      }
    }
  }, [request, setAppUpdate]);

  useEffect(() => {
    if (core.mode === "ready") void refresh();
    else {
      stopPolling();
      setPrefs(null);
      setDesktopRelease(null);
      setDesktopReleaseError("");
      setSelfUpdate(null);
      setApplyBusy(false);
      setApplyError("");
    }
    return () => {
      epoch.current++;
      stopPolling();
    };
  }, [core.mode, refresh, stopPolling]);

  async function checkDesktopRelease() {
    setDesktopReleaseBusy(true);
    setDesktopReleaseError("");
    try {
      const checked = readDesktopReleaseCheck(
        await request("updates/desktop-release"),
      );
      setDesktopRelease(checked);
      const unsignedDevBuild =
        selfUpdate?.canApply === false &&
        isDevBuildVersion(checked.installedVersion);
      setAppUpdate({
        available: checked.updateAvailable && !unsignedDevBuild,
        latestVersion:
          checked.updateAvailable && !unsignedDevBuild
            ? checked.latestVersion
            : "",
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

  function scheduleHealthPoll(pollEpoch: number, attempt: number) {
    stopPolling();
    pollTimer.current = window.setTimeout(
      () => {
        void (async () => {
          if (pollEpoch !== epoch.current) return;
          try {
            const res = await fetch("/api/v1/health", { cache: "no-store" });
            if (res.ok) {
              let nextVer = "";
              try {
                const json = (await res.json()) as { version?: string };
                if (typeof json.version === "string") nextVer = json.version;
              } catch {
                // Ignore parse issues and check attempt threshold.
              }
              if (attempt >= 1 || (nextVer && nextVer !== core.version)) {
                window.location.reload();
                return;
              }
            }
          } catch {
            // Expected briefly while syscall.Exec restarts Fased Core.
          }
          if (pollEpoch !== epoch.current) return;
          if (attempt >= 45) {
            setApplyBusy(false);
            setApplyError(t("Restart timed out. Refresh the page."));
            return;
          }
          scheduleHealthPoll(pollEpoch, attempt + 1);
        })();
      },
      attempt === 0 ? 500 : 1000,
    );
  }

  function scheduleSelfUpdatePoll(pollEpoch: number, delayMs: number) {
    stopPolling();
    pollTimer.current = window.setTimeout(() => {
      void (async () => {
        if (pollEpoch !== epoch.current) return;
        try {
          const next = readSelfUpdateStatus(await request("updates/apply"));
          if (pollEpoch !== epoch.current) return;
          setSelfUpdate(next);
          if (next.phase === "restarting" || next.restarting) {
            scheduleHealthPoll(pollEpoch, 0);
            return;
          }
          if (next.phase === "up_to_date") {
            setApplyBusy(false);
            void refresh();
            void checkDesktopRelease();
            return;
          }
          if (next.phase === "error") {
            setApplyBusy(false);
            setApplyError(next.lastError || t("Could not start update."));
            return;
          }
          scheduleSelfUpdatePoll(pollEpoch, 1000);
        } catch {
          if (pollEpoch !== epoch.current) return;
          scheduleHealthPoll(pollEpoch, 0);
        }
      })();
    }, delayMs);
  }

  async function applySelfUpdate() {
    if (applyBusy || busy || !selfUpdate?.canApply) return;
    stopPolling();
    const pollEpoch = epoch.current;
    setApplyBusy(true);
    setApplyError("");
    try {
      const next = readSelfUpdateStatus(
        await request("updates/apply", "POST", {}),
      );
      if (pollEpoch !== epoch.current) return;
      setSelfUpdate(next);
      if (next.phase === "restarting" || next.restarting) {
        scheduleHealthPoll(pollEpoch, 0);
        return;
      }
      scheduleSelfUpdatePoll(pollEpoch, 1000);
    } catch (e) {
      setApplyBusy(false);
      setApplyError(
        e instanceof Error ? e.message : t("Could not start update."),
      );
    }
  }

  async function savePolicy(next: UpdatePolicy) {
    if (!prefs) return;
    const previous = prefs;
    setPrefs({ ...prefs, policy: next });
    setBusy(true);
    setError("");
    try {
      const updated = readUpdatePreferences(
        await request("updates/preferences", "PUT", {
          revision: prefs.revision,
          action: "policy",
          policy: next,
        }),
      );
      setPrefs(updated);
    } catch (e) {
      const message =
        e instanceof Error ? e.message : "Could not save update settings.";
      setPrefs(previous);
      await refresh();
      setError(message);
    } finally {
      setBusy(false);
    }
  }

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
                    onClick={() => void checkDesktopRelease()}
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
                      onClick={() => void applySelfUpdate()}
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
                          await savePolicy(prefs.policy);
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
