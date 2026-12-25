import { useEffect, useState } from "react";
import { useCore } from "../core";
import { useUI } from "../ui-preferences";

type RemoteDevice =
  | { nodeId: string; name: string; login: string }
  | { id: string; label: string; transport?: string; current?: boolean };

export function RemoteDevices() {
  const core = useCore();
  if (core.mode !== "ready" || (!core.remoteAccess && !core.pairingAvailable))
    return null;
  const route = core.remoteAccess ? "auth/devices" : "auth/pair/devices";
  return <DeviceList key={route} route={route} />;
}

function DeviceList({
  route,
}: {
  route: "auth/devices" | "auth/pair/devices";
}) {
  const core = useCore();
  const { t } = useUI();
  const [list, setList] = useState<{
    devices: RemoteDevice[];
    current: string;
  }>();
  const [link, setLink] = useState("");
  const [copied, setCopied] = useState(false);
  const [error, setError] = useState("");
  const paired = route === "auth/pair/devices";
  const load = () =>
    core
      .request<{ devices: RemoteDevice[]; current: string }>(route)
      .then(setList)
      .catch(() => setError(t("Device list unavailable")));
  useEffect(() => {
    void load();
  }, [route]);

  useEffect(() => {
    if (!link) return;
    const timer = window.setTimeout(() => setLink(""), 60000);
    return () => window.clearTimeout(timer);
  }, [link]);

  async function change(id?: string) {
    setLink("");
    setError("");
    setCopied(false);
    try {
      const body =
        id !== undefined
          ? { action: "revoke", [paired ? "deviceId" : "nodeId"]: id }
          : { action: paired ? "issue" : "invite" };
      const result = await core.request<{ url?: string }>(route, "POST", body);
      if (id === undefined) setLink(result.url ?? "");
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Connection unavailable"));
    }
  }
  return (
    <section className="panel">
      <div className="panel-heading">
        <h2>{t("Devices")}</h2>
        <button className="secondary" onClick={() => void change()}>
          {t("Add device")}
        </button>
      </div>
      <div className="settings-body">
        {list?.devices.map((device) => {
          const id = "id" in device ? device.id : device.nodeId;
          const current =
            id === list.current || ("current" in device && device.current);
          const name =
            "label" in device
              ? [device.label, device.transport].filter(Boolean).join(" · ")
              : device.name || device.login;
          return (
            <div className="settings-row" key={id}>
              <span>{name}</span>
              {current ? (
                <span>{t("This device")}</span>
              ) : (
                <button
                  className="secondary danger"
                  onClick={() => void change(id)}
                >
                  {t("Remove")}
                </button>
              )}
            </div>
          );
        })}
        {link && (
          <>
            <p role="status">
              {t(
                "Private one-time link. Only open it on your own device. It hides after one minute. Hiding does not revoke it.",
              )}{" "}
              {paired ? t("Valid for 10 minutes.") : t("Valid for 15 minutes.")}
            </p>
            <div className="settings-row">
              <label>
                {t("Open on your other device")}
                <input
                  readOnly
                  value={link}
                  onFocus={(e) => e.currentTarget.select()}
                  autoComplete="off"
                />
              </label>
              <button
                type="button"
                className="secondary"
                onClick={() => {
                  if (!navigator.clipboard) {
                    setError(t("Select and copy the link manually."));
                    return;
                  }
                  void navigator.clipboard
                    .writeText(link)
                    .then(() => {
                      setCopied(true);
                    })
                    .catch(() =>
                      setError(t("Select and copy the link manually.")),
                    );
                }}
              >
                {copied ? t("Copied") : t("Copy")}
              </button>
              <button
                type="button"
                className="secondary"
                onClick={() => setLink("")}
              >
                {t("Hide link")}
              </button>
            </div>
          </>
        )}
        {error && <p role="alert">{error}</p>}
      </div>
    </section>
  );
}

type ActiveSessionItem = {
  id: string;
  expiresAt: number;
  lastSeenAt: number;
  kind: "browser" | "remote";
  current: boolean;
};

export function ActiveSessionsCard() {
  const core = useCore();
  const { t } = useUI();
  const [sessions, setSessions] = useState<ActiveSessionItem[]>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const load = () =>
    core
      .request<{ sessions: ActiveSessionItem[]; count: number }>(
        "auth/sessions",
      )
      .then((res) => {
        setSessions(res.sessions ?? []);
        setError("");
      })
      .catch(() => setError(t("Session list unavailable")));

  useEffect(() => {
    if (core.mode === "ready") void load();
  }, [core.mode]);

  if (core.mode !== "ready") return null;

  const otherCount = sessions.filter((s) => !s.current).length;

  async function revoke(target: string | boolean) {
    setBusy(true);
    setError("");
    try {
      if (typeof target === "string") {
        await core.request(
          `auth/sessions/${encodeURIComponent(target)}`,
          "DELETE",
        );
      } else {
        await core.request("auth/sessions/revoke-all", "POST", {
          keepCurrent: target,
        });
      }
      if (target === false) await core.refreshSession().catch(() => {});
      else await load();
    } catch (e) {
      setError(
        e instanceof Error
          ? e.message
          : t(
              typeof target === "string"
                ? "Failed to revoke session"
                : "Failed to revoke sessions",
            ),
      );
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="settings-modal-card" data-testid="active-sessions-card">
      <div className="settings-modal-row">
        <strong>
          {t("Active sessions")} <span className="pill">{sessions.length}</span>
        </strong>
        <div className="settings-actions">
          {otherCount > 0 && (
            <button
              type="button"
              className="secondary"
              disabled={busy}
              onClick={() => void revoke(true)}
            >
              {t("Sign out other sessions")}
            </button>
          )}
          <button
            type="button"
            className="secondary danger"
            disabled={busy}
            onClick={() => void revoke(false)}
          >
            {t("Sign out all")}
          </button>
        </div>
      </div>
      {sessions.length > 0 && (
        <div className="settings-body">
          {sessions.map((s) => (
            <div className="settings-row" key={s.id}>
              <span>
                <code className="mono">{s.id.slice(0, 8)}</code>
                {s.lastSeenAt > 0
                  ? ` · ${new Date(s.lastSeenAt * 1000).toLocaleString()}`
                  : ""}
              </span>
              {s.current ? (
                <span className="pill">{t("Current")}</span>
              ) : (
                <button
                  type="button"
                  className="secondary danger"
                  disabled={busy}
                  onClick={() => void revoke(s.id)}
                >
                  {t("Revoke")}
                </button>
              )}
            </div>
          ))}
        </div>
      )}
      {error && (
        <p className="field-error" role="alert">
          {error}
        </p>
      )}
    </div>
  );
}
