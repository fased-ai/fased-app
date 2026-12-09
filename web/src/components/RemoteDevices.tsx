import { useEffect, useState } from "react";
import { useCore } from "../core";
import { useUI } from "../ui-preferences";

type TailscaleDevices = {
  devices: { nodeId: string; name: string; login: string }[];
  current: string;
};
type PairedDevices = {
  devices: {
    id: string;
    label: string;
    transport?: string;
    createdAt: string;
    current?: boolean;
  }[];
  current: string;
};
export function RemoteDevices() {
  const core = useCore();
  const { t } = useUI();
  const [tsDevices, setTsDevices] = useState<TailscaleDevices | null>(null);
  const [pairedDevices, setPairedDevices] = useState<PairedDevices | null>(
    null,
  );
  const [link, setLink] = useState("");
  const [copied, setCopied] = useState(false);
  const [error, setError] = useState("");
  const pairedMode = !core.remoteAccess && core.pairingAvailable;
  const load = () => {
    if (pairedMode)
      return core
        .request<PairedDevices>("auth/pair/devices")
        .then(setPairedDevices)
        .catch(() => setError(t("Device list unavailable")));
    return core
      .request<TailscaleDevices>("auth/devices")
      .then(setTsDevices)
      .catch(() => setError(t("Device list unavailable")));
  };
  useEffect(() => {
    if (core.mode === "ready" && (core.remoteAccess || core.pairingAvailable))
      void load();
  }, [core.mode, core.remoteAccess, core.pairingAvailable]);
  if (core.mode !== "ready" || (!core.remoteAccess && !core.pairingAvailable))
    return null;
  async function changeTailscale(action: "invite" | "revoke", nodeId?: string) {
    setError("");
    setCopied(false);
    try {
      const result = await core.request<{ url?: string }>(
        "auth/devices",
        "POST",
        { action, nodeId },
      );
      setLink(result.url ?? "");
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Connection unavailable"));
    }
  }
  async function changePaired(action: "issue" | "revoke", deviceId?: string) {
    setError("");
    setCopied(false);
    try {
      const result = await core.request<{ url?: string }>(
        "auth/pair/devices",
        "POST",
        { action, ...(deviceId ? { deviceId } : {}) },
      );
      if (action === "issue") setLink(result.url ?? "");
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Connection unavailable"));
    }
  }
  return (
    <section className="panel">
      <div className="panel-heading">
        <h2>{t("Devices")}</h2>
        <button
          className="secondary"
          onClick={() =>
            void (pairedMode
              ? changePaired("issue")
              : changeTailscale("invite"))
          }
        >
          {t("Add device")}
        </button>
      </div>
      <div className="settings-body">
        {pairedMode
          ? pairedDevices?.devices.map((device) => (
              <div className="settings-row" key={device.id}>
                <span>
                  {device.label}
                  {device.transport ? ` · ${device.transport}` : ""}
                </span>
                {device.current || device.id === pairedDevices.current ? (
                  <span>{t("This device")}</span>
                ) : (
                  <button
                    className="secondary danger"
                    onClick={() => void changePaired("revoke", device.id)}
                  >
                    {t("Remove")}
                  </button>
                )}
              </div>
            ))
          : tsDevices?.devices.map((device) => (
              <div className="settings-row" key={device.nodeId}>
                <span>{device.name || device.login}</span>
                {device.nodeId === tsDevices.current ? (
                  <span>{t("This device")}</span>
                ) : (
                  <button
                    className="secondary danger"
                    onClick={() =>
                      void changeTailscale("revoke", device.nodeId)
                    }
                  >
                    {t("Remove")}
                  </button>
                )}
              </div>
            ))}
        {link && (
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
                void navigator.clipboard?.writeText(link).then(() => {
                  setCopied(true);
                });
              }}
            >
              {copied ? t("Copied") : t("Copy")}
            </button>
          </div>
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

  async function revokeOne(id: string) {
    setBusy(true);
    setError("");
    try {
      await core.request(`auth/sessions/${encodeURIComponent(id)}`, "DELETE");
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Failed to revoke session"));
    } finally {
      setBusy(false);
    }
  }

  async function revokeAll(keepCurrent: boolean) {
    setBusy(true);
    setError("");
    try {
      await core.request("auth/sessions/revoke-all", "POST", { keepCurrent });
      if (!keepCurrent) {
        await core.refreshSession().catch(() => {});
        return;
      }
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Failed to revoke sessions"));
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
              onClick={() => void revokeAll(true)}
            >
              {t("Sign out other sessions")}
            </button>
          )}
          <button
            type="button"
            className="secondary danger"
            disabled={busy}
            onClick={() => void revokeAll(false)}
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
                  onClick={() => void revokeOne(s.id)}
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
