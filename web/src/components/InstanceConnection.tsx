import { useBrowserOrigin } from "../desktop-runtime";
import { useUI } from "../ui-preferences";
import "./instance-connection.css";
import { useState, useId, type FormEvent } from "react";
import { remoteInstanceOrigin } from "../connection";
import { useCore } from "../core";
import { ArrowRight, Link2, Monitor, Server } from "../icons";
import { Disclosure } from "./shared";

export function isNativeDesktopHost(hostname = location.hostname): boolean {
  return hostname === "wails" || hostname === "wails.localhost";
}

function transportLabel(transport?: string): string {
  switch (transport) {
    case "tailscale":
      return "Tailscale";
    case "cloudflare":
      return "Cloudflare";
    case "domain":
      return "Domain";
    case "ssh":
      return "SSH";
    case "proxy":
      return "HTTPS";
    default:
      return "";
  }
}

export function InstanceSummary({ compact = false }: { compact?: boolean }) {
  const { t: uiText } = useUI();
  const core = useCore();
  const [detailsOpen, setDetailsOpen] = useState(false);
  const info = core.connection;
  const browserOrigin = useBrowserOrigin(!compact && !!info);
  if (!info) return null;
  const transportTag =
    info.location === "remote" ? transportLabel(info.remoteTransport) : "";
  const originText =
    location.hostname === "wails" || location.hostname === "wails.localhost"
      ? uiText("Desktop connection")
      : location.origin;
  if (compact) {
    return (
      <div className="instance-pill-line">
        {info.location === "local" ? (
          <Monitor size={14} />
        ) : (
          <Server size={14} />
        )}
        <span>
          {info.location === "local" ? uiText("Local") : uiText("Remote")}
        </span>
        {transportTag && (
          <span className="transport-tag">· {transportTag}</span>
        )}
        <span className="dot" />
        <span className="instance-origin">{originText}</span>
      </div>
    );
  }
  return (
    <>
      <dl className="instance-facts">
        <div>
          <dt>{uiText("Connection")}</dt>
          <dd>
            {info.location === "local" ? (
              <Monitor size={14} />
            ) : (
              <Server size={14} />
            )}{" "}
            <span>
              {info.location === "local" ? uiText("Local") : uiText("Remote")}
            </span>
            {transportTag && (
              <span className="transport-tag"> · {transportTag}</span>
            )}{" "}
            <span className="dot" />
          </dd>
        </div>
        <div>
          <dt>{uiText("Address")}</dt>
          <dd>{browserOrigin || uiText("Browser address unavailable")}</dd>
        </div>
        <div>
          <dt>{uiText("Data location")}</dt>
          <dd>
            {info.location === "remote"
              ? uiText("Remote server")
              : uiText("This computer")}
          </dd>
        </div>
      </dl>
      <p>
        {uiText(
          info.location === "remote"
            ? info.remoteTransport === "ssh"
              ? "Keep the SSH tunnel open. Reconnect it before reopening this address."
              : info.remoteTransport === "tailscale"
                ? "Reconnect to the private network before reopening the server address."
                : "Reopen your server address."
            : isNativeDesktopHost()
              ? "Reopen Fased from your applications."
              : "Reopen this address on this computer.",
        )}
      </p>
      <p>
        {uiText(
          "Check signer status in Settings → System. A locked signer cannot sign.",
        )}
      </p>
      {info.remoteTransport === "tailscale" && (
        <p>
          {uiText(
            "Trust only personal devices. A new browser on an enrolled Tailscale device can reconnect. Manage access in Settings → Security → Devices.",
          )}
        </p>
      )}
      <Disclosure
        label={uiText("Instance details")}
        icon={<Server size={14} />}
        open={detailsOpen}
        onOpenChange={setDetailsOpen}
        className="instance-details"
      >
        <dl className="instance-facts">
          <div>
            <dt>{uiText("Instance")}</dt>
            <dd className="instance-identity">{info.instanceId}</dd>
          </div>
        </dl>
      </Disclosure>
    </>
  );
}
export function RemoteConnection({ expanded = false }: { expanded?: boolean }) {
  const { t: uiText } = useUI();
  const core = useCore();
  const inputId = useId();
  const [open, setOpen] = useState(expanded);
  const [address, setAddress] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [opened, setOpened] = useState(false);
  const [destination, setDestination] = useState("");
  const native = isNativeDesktopHost();
  if (!native || core.connection?.location === "remote") return null;
  async function submit(e: FormEvent) {
    e.preventDefault();
    setError("");
    setOpened(false);
    let url: string;
    try {
      url = remoteInstanceOrigin(address);
    } catch (e) {
      setError((e as Error).message);
      return;
    }
    setDestination(url);
    if (url === location.origin) {
      setError("You are already using this address.");
      return;
    }
    if (native) {
      setBusy(true);
      try {
        const response = await fetch("/api/v1/installation/connect", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ url }),
        });
        const result = await response.json();
        if (!response.ok)
          throw new Error(result.error || "Connection unavailable");
        setOpened(true);
      } catch (e) {
        setError((e as Error).message);
      } finally {
        setBusy(false);
      }
    } else {
      const tab = window.open(url, "_blank", "noopener,noreferrer");
      if (tab) tab.opener = null;
      setOpened(true);
    }
  }
  return (
    <Disclosure
      label={uiText("Connect to Remote")}
      icon={<Link2 size={14} />}
      open={open}
      onOpenChange={setOpen}
      className="remote-connect"
    >
      <form onSubmit={submit}>
        <label htmlFor={inputId}>{uiText("Instance URL")}</label>
        <input
          id={inputId}
          type="url"
          placeholder={uiText("https://fased.example.com")}
          autoComplete="url"
          value={address}
          onChange={(e) => {
            setAddress(e.target.value);
            setError("");
          }}
          required
          maxLength={2048}
        />
        <button className="primary" disabled={busy}>
          {busy ? uiText("Checking…") : uiText("Connect")}
          <ArrowRight size={14} />
        </button>
        {error && <p role="alert">{error}</p>}
        {opened && (
          <p role="status">
            <a href={destination} target="_blank" rel="noopener noreferrer">
              {uiText("Continue to this instance")}
            </a>
          </p>
        )}
      </form>
    </Disclosure>
  );
}
