import { useCallback, useEffect, useState, type FormEvent } from "react";
import type { AgentV2CoreClient } from "../agents-v2";
import {
  createCloudApiKey,
  getCloudStatus,
  revokeCloudApiKey,
  type CloudStatusView,
} from "../cloud";
import { Check, Copy, KeyRound, Plug, Trash2 } from "../icons";
import { useUI } from "../ui-preferences";
import { ConnectAgentModal } from "./ConnectAgentModal";

export function LocalMcpAccessSection({ core }: { core: AgentV2CoreClient }) {
  const { t } = useUI();
  const [status, setStatus] = useState<CloudStatusView | null>(null);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [connectAgentOpen, setConnectAgentOpen] = useState(false);

  const [keyLabel, setKeyLabel] = useState("");
  const [keyScope, setKeyScope] = useState<"read" | "read_draft">("read");
  const [keyLimit, setKeyLimit] = useState("5000");
  const [mintedToken, setMintedToken] = useState("");
  const [tokenCopied, setTokenCopied] = useState(false);

  const load = useCallback(async () => {
    setLoading(true);
    setError("");
    try {
      const res = await getCloudStatus(core);
      setStatus(res);
      if (res.entitlement.apiCallsPerMonth > 0) {
        setKeyLimit(String(res.entitlement.apiCallsPerMonth));
      }
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to load MCP keys"),
      );
    } finally {
      setLoading(false);
    }
  }, [core, t]);

  useEffect(() => {
    void load();
  }, [load]);

  async function handleCreateKey(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    setMintedToken("");
    try {
      const scopes = keyScope === "read_draft" ? ["read", "draft"] : ["read"];
      const res = await createCloudApiKey(core, {
        label: keyLabel.trim() || t("Developer API Key"),
        scopes,
        monthlyLimit: Number(keyLimit) || 5000,
      });
      setMintedToken(res.token);
      setKeyLabel("");
      await load();
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to create API key"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleRevokeKey(id: string) {
    setBusy(true);
    setError("");
    try {
      await revokeCloudApiKey(core, id);
      await load();
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to revoke API key"),
      );
    } finally {
      setBusy(false);
    }
  }

  if (loading && !status) {
    return null;
  }

  return (
    <div className="settings-modal-card" data-testid="local-mcp-access-panel">
      {error && (
        <div className="tsk-error" role="alert">
          {error}
        </div>
      )}

      <div className="settings-modal-row">
        <strong>{t("Local MCP Access")}</strong>
        <div className="mcp-connect-badges">
          <span className="pill mono">{status?.apiKeys.length ?? 0}</span>
          <button
            type="button"
            className="secondary"
            data-testid="mcp-connect-agent-btn"
            onClick={() => setConnectAgentOpen(true)}
          >
            <Plug size={12} aria-hidden="true" />
            <span>{t("Connect Agent")}</span>
          </button>
        </div>
      </div>

      <form
        className="cloud-key-form"
        onSubmit={(e) => void handleCreateKey(e)}
      >
        <input
          type="text"
          aria-label={t("API key label")}
          placeholder={t("API key label")}
          value={keyLabel}
          onChange={(e) => setKeyLabel(e.target.value)}
        />
        <select
          aria-label={t("Key scope")}
          value={keyScope}
          onChange={(e) => setKeyScope(e.target.value as "read" | "read_draft")}
        >
          <option value="read">{t("Read-only")}</option>
          <option value="read_draft">{t("Read & draft")}</option>
        </select>
        <input
          type="number"
          min="1"
          step="1"
          aria-label={t("Monthly call limit")}
          value={keyLimit}
          onChange={(e) => setKeyLimit(e.target.value)}
        />
        <button type="submit" className="primary" disabled={busy}>
          <KeyRound size={13} aria-hidden="true" />
          <span>{t("Create API key")}</span>
        </button>
      </form>

      {mintedToken && (
        <div className="settings-endpoint-row" role="status">
          <code className="mono">{mintedToken}</code>
          <button
            type="button"
            className="secondary"
            onClick={() => {
              void navigator.clipboard?.writeText(mintedToken);
              setTokenCopied(true);
              setTimeout(() => setTokenCopied(false), 1200);
            }}
          >
            {tokenCopied ? <Check size={13} /> : <Copy size={13} />}
            <span>{tokenCopied ? t("Copied") : t("Copy")}</span>
          </button>
        </div>
      )}

      {(status?.apiKeys ?? []).length === 0 ? (
        <p className="tsk-muted-empty">
          {t("No developer API keys issued yet.")}
        </p>
      ) : (
        <div className="f-table">
          {(status?.apiKeys ?? []).map((k) => (
            <div key={k.id} className="f-row cloud-key-row">
              <div className="cloud-key-main">
                <strong>{k.label}</strong>
                <span className="pill">{k.scopes.join(", ")}</span>
                <span className="mono cloud-key-usage">
                  {k.callsMonth ?? 0} /{" "}
                  {k.monthlyLimit ? k.monthlyLimit.toLocaleString() : "∞"}
                </span>
              </div>
              <button
                type="button"
                className="f-icon-btn"
                aria-label={`${t("Revoke")}: ${k.label}`}
                disabled={busy}
                onClick={() => void handleRevokeKey(k.id)}
              >
                <Trash2 size={13} aria-hidden="true" />
              </button>
            </div>
          ))}
        </div>
      )}

      <ConnectAgentModal
        open={connectAgentOpen}
        core={core}
        onClose={() => setConnectAgentOpen(false)}
        onTokenCreated={() => void load()}
      />
    </div>
  );
}
