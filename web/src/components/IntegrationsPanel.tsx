import { useEffect, useState } from "react";
import {
  approveExternalMCPTool,
  canApproveTool,
  needsToolReview,
  type ExternalMCPRemoteTool,
  deleteExternalMCPClient,
  listExternalMCPClients,
  parseAllowedToolsInput,
  saveExternalMCPClient,
  syncExternalMCPClient,
  type ExternalMCPServer,
} from "../integrations";
import { useUI } from "../ui-preferences";
import { useWorkspace } from "../workspace";

export function IntegrationsPanel() {
  const { t } = useUI();
  const { core } = useWorkspace();

  const [clients, setClients] = useState<ExternalMCPServer[]>([]);
  const [mcpId, setMcpId] = useState("");
  const [mcpName, setMcpName] = useState("");
  const [mcpEndpoint, setMcpEndpoint] = useState("");
  const [mcpToken, setMcpToken] = useState("");
  const [mcpAllowed, setMcpAllowed] = useState("");
  const [mcpAllowLocal, setMcpAllowLocal] = useState(false);
  const [mcpReadOnly, setMcpReadOnly] = useState(true);
  const [mcpBusyId, setMcpBusyId] = useState("");
  const [mcpError, setMcpError] = useState("");

  useEffect(() => {
    let cancelled = false;
    if (core.mode !== "ready") return;
    void listExternalMCPClients(core).then(
      (mcp) => {
        if (cancelled) return;
        setClients(mcp.clients ?? []);
      },
      (err) => {
        if (cancelled) return;
        setMcpError(err instanceof Error ? err.message : t("Status unknown"));
      },
    );
    return () => {
      cancelled = true;
    };
  }, [core, t]);

  if (core.mode !== "ready") return null;

  async function saveMCPClient() {
    if (mcpBusyId) return;
    setMcpBusyId("save");
    setMcpError("");
    try {
      const saved = await saveExternalMCPClient(core, {
        id: mcpId.trim(),
        name: mcpName.trim(),
        endpoint: mcpEndpoint.trim(),
        allowLocalhost: mcpAllowLocal,
        readOnly: mcpReadOnly,
        authToken: mcpToken.trim() || undefined,
        allowedTools: parseAllowedToolsInput(mcpAllowed),
      });
      setClients((prev) => {
        const next = prev.filter((item) => item.id !== saved.id);
        return [...next, saved].sort((a, b) => a.id.localeCompare(b.id));
      });
      setMcpId("");
      setMcpName("");
      setMcpEndpoint("");
      setMcpToken("");
      setMcpAllowed("");
    } catch (err) {
      setMcpError(
        err instanceof Error ? err.message : "Could not save MCP client",
      );
    } finally {
      setMcpBusyId("");
    }
  }

  async function handleSync(id: string) {
    if (mcpBusyId) return;
    setMcpBusyId(id);
    setMcpError("");
    try {
      const updated = await syncExternalMCPClient(core, id);
      setClients((prev) =>
        prev.map((item) => (item.id === updated.id ? updated : item)),
      );
    } catch (err) {
      setMcpError(err instanceof Error ? err.message : "Sync failed");
    } finally {
      setMcpBusyId("");
    }
  }

  async function handleApprove(
    server: ExternalMCPServer,
    tool: ExternalMCPRemoteTool,
  ) {
    if (mcpBusyId) return;
    setMcpBusyId(server.id);
    setMcpError("");
    try {
      const updated = await approveExternalMCPTool(core, server, tool);
      setClients((prev) =>
        prev.map((item) => (item === server ? updated : item)),
      );
    } catch {
      setMcpError(t("Sync again to review the latest definition."));
    } finally {
      setMcpBusyId("");
    }
  }

  async function handleDelete(id: string) {
    if (mcpBusyId) return;
    setMcpBusyId(id);
    setMcpError("");
    try {
      await deleteExternalMCPClient(core, id);
      setClients((prev) => prev.filter((item) => item.id !== id));
    } catch (err) {
      setMcpError(err instanceof Error ? err.message : "Remove failed");
    } finally {
      setMcpBusyId("");
    }
  }

  return (
    <>
      <div
        className="settings-modal-card external-mcp-card"
        data-testid="external-mcp-card"
      >
        <div className="settings-modal-row">
          <strong>{t("External MCP")}</strong>
          <span className="pill">{clients.length}</span>
        </div>
        <form
          className="settings-mcp-form"
          aria-label={t("External MCP")}
          onSubmit={(e) => {
            e.preventDefault();
            void saveMCPClient();
          }}
        >
          <div className="settings-inline-form">
            <input
              type="text"
              aria-label={t("Server ID")}
              placeholder={t("Server ID")}
              value={mcpId}
              disabled={Boolean(mcpBusyId)}
              onChange={(e) => setMcpId(e.target.value)}
            />
            <input
              type="text"
              aria-label={t("Name")}
              placeholder={t("Name")}
              value={mcpName}
              disabled={Boolean(mcpBusyId)}
              onChange={(e) => setMcpName(e.target.value)}
            />
            <input
              type="url"
              aria-label={t("Endpoint")}
              placeholder="https://..."
              value={mcpEndpoint}
              disabled={Boolean(mcpBusyId)}
              onChange={(e) => setMcpEndpoint(e.target.value)}
            />
            <input
              type="password"
              autoComplete="off"
              aria-label={t("Bearer token")}
              placeholder={t("Bearer token")}
              value={mcpToken}
              disabled={Boolean(mcpBusyId)}
              onChange={(e) => setMcpToken(e.target.value)}
            />
            <input
              type="text"
              aria-label={t("Allowed tools")}
              placeholder={t("Allowed tools")}
              value={mcpAllowed}
              disabled={Boolean(mcpBusyId)}
              onChange={(e) => setMcpAllowed(e.target.value)}
            />
          </div>
          <div className="settings-mcp-form-actions">
            <label className="settings-checkbox-label">
              <input
                type="checkbox"
                checked={mcpAllowLocal}
                disabled={Boolean(mcpBusyId)}
                onChange={(e) => setMcpAllowLocal(e.target.checked)}
              />
              <span>{t("Allow localhost")}</span>
            </label>
            <label className="settings-checkbox-label">
              <input
                type="checkbox"
                checked={mcpReadOnly}
                disabled={Boolean(mcpBusyId)}
                onChange={(e) => setMcpReadOnly(e.target.checked)}
              />
              <span>{t("Read-only")}</span>
            </label>
            <button
              type="submit"
              className="primary"
              disabled={
                Boolean(mcpBusyId) ||
                !mcpId.trim() ||
                !mcpName.trim() ||
                !mcpEndpoint.trim()
              }
            >
              {t("Save client")}
            </button>
          </div>
        </form>
        {clients.length > 0 && (
          <div className="settings-mcp-server-list">
            {clients.map((srv) => (
              <article
                className="settings-mcp-server-row"
                key={srv.id}
                data-testid={`mcp-client-${srv.id}`}
              >
                <div className="settings-modal-row">
                  <div className="settings-mcp-server-meta">
                    <strong>{srv.name}</strong>
                    <code className="mono">{srv.id}</code>
                  </div>
                  <div className="settings-mcp-server-badges">
                    <span className="pill">
                      {srv.readOnly ? t("Read-only") : t("Enabled")}
                    </span>
                    <span className="pill">{`${t("Tools")}: ${srv.toolCount}`}</span>
                    {srv.hasAuthToken && (
                      <span className="pill">{t("Token")}</span>
                    )}
                    <button
                      type="button"
                      className="secondary"
                      disabled={Boolean(mcpBusyId)}
                      onClick={() => void handleSync(srv.id)}
                    >
                      {t("Sync")}
                    </button>
                    <button
                      type="button"
                      className="secondary"
                      disabled={Boolean(mcpBusyId)}
                      onClick={() => void handleDelete(srv.id)}
                    >
                      {t("Remove")}
                    </button>
                  </div>
                </div>
                <div className="mono settings-mcp-endpoint">{srv.endpoint}</div>
                {srv.tools && srv.tools.length > 0 && (
                  <div className="settings-mcp-tools mono">
                    {srv.tools.map((item) => item.name).join(", ")}
                  </div>
                )}
                {srv.tools?.filter(needsToolReview).map((tool) => (
                  <details
                    key={JSON.stringify([
                      srv.endpoint,
                      tool.name,
                      tool.schemaSha256,
                      tool.pendingSchemaSha256,
                    ])}
                    style={{ minWidth: 0, overflowWrap: "anywhere" }}
                  >
                    <summary>
                      {t("Review tool changes")} · <bdi>{tool.name}</bdi> ·{" "}
                      {t("Calls blocked until approval")}
                    </summary>
                    <dl>
                      <dt>{t("Previous SHA-256")}</dt>
                      <dd className="mono">
                        {tool.schemaSha256 || t("No previous definition")}
                      </dd>
                      <dt>{t("Pending SHA-256")}</dt>
                      <dd className="mono">
                        {tool.pendingSchemaSha256 || t("Unavailable")}
                      </dd>
                    </dl>
                    <pre
                      dir="ltr"
                      style={{
                        whiteSpace: "pre-wrap",
                        overflowWrap: "anywhere",
                        maxHeight: "20rem",
                        overflow: "auto",
                      }}
                    >
                      {JSON.stringify(
                        {
                          name: tool.name,
                          description: tool.description ?? "",
                          inputSchema: tool.inputSchema ?? null,
                          annotations: tool.annotations ?? null,
                        },
                        null,
                        2,
                      )}
                    </pre>
                    {canApproveTool(tool) ? (
                      <button
                        type="button"
                        className="secondary"
                        disabled={Boolean(mcpBusyId)}
                        onClick={() => void handleApprove(srv, tool)}
                      >
                        {t("Approve tool definition")}
                      </button>
                    ) : (
                      <p>{t("Sync again to review the latest definition.")}</p>
                    )}
                  </details>
                ))}
                {srv.lastError && <p role="alert">{srv.lastError}</p>}
              </article>
            ))}
          </div>
        )}
        {mcpError && <p role="alert">{mcpError}</p>}
      </div>
    </>
  );
}
