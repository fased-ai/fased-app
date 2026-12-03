import { useCallback, useEffect, useRef, useState } from "react";
import { safeHttpsHref } from "../agents-v2";
import { useCore } from "../core";
import { useUI } from "../ui-preferences";
import { useWorkspace } from "../workspace";
import { Clock3 } from "../icons";
import { Badge, Disclosure, ToggleSwitch } from "./shared";
import {
  formatByteSize,
  readDesktopReleaseCheck,
  type DesktopReleaseCheckView,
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
  const { setAppUpdate } = useWorkspace();
  const request = core.request;
  const [prefs, setPrefs] = useState<UpdatePreferencesView | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [scheduleOpen, setScheduleOpen] = useState(false);
  const [desktopRelease, setDesktopRelease] =
    useState<DesktopReleaseCheckView | null>(null);
  const [desktopReleaseError, setDesktopReleaseError] = useState("");
  const [desktopReleaseBusy, setDesktopReleaseBusy] = useState(false);
  const epoch = useRef(0);

  const refresh = useCallback(async () => {
    const n = ++epoch.current;
    try {
      const next = readUpdatePreferences(await request("updates/preferences"));
      if (n === epoch.current) {
        setPrefs(next);
        setError("");
      }
    } catch {
      if (n === epoch.current) {
        setPrefs(null);
        setError("Update status unavailable. Refresh and try again.");
      }
    }
  }, [request]);

  useEffect(() => {
    if (core.mode === "ready") void refresh();
    else {
      setPrefs(null);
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
                      {!desktopRelease.signed && <Badge>{t("Unsigned")}</Badge>}
                    </div>
                  </div>
                  {desktopRelease.assets.length > 0 && (
                    <ul
                      className="desktop-release-assets"
                      aria-label={t("Verified downloads")}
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
                    value={prefs.policy.mode ?? "manual"}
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
                {prefs.policy.mode === "automatic" && !prefs.installAllowed && (
                  <p className="subtle">
                    {t("Automatic installation is not active.")}
                  </p>
                )}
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
                          onChange={(e) =>
                            setPrefs({
                              ...prefs,
                              policy: {
                                ...prefs.policy,
                                window: {
                                  ...prefs.policy.window!,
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
                          value={prefs.policy.window.start}
                          disabled={busy}
                          onChange={(e) =>
                            setPrefs({
                              ...prefs,
                              policy: {
                                ...prefs.policy,
                                window: {
                                  ...prefs.policy.window!,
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
                          value={prefs.policy.window.end}
                          disabled={busy}
                          onChange={(e) =>
                            setPrefs({
                              ...prefs,
                              policy: {
                                ...prefs.policy,
                                window: {
                                  ...prefs.policy.window!,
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
                        onClick={() => void savePolicy(prefs.policy)}
                      >
                        {t("Save")}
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
