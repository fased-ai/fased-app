import { useBrowserOrigin } from "../desktop-runtime";
import { useCallback, useEffect, useMemo, useState } from "react";
import {
  getMCPDiscovery,
  type AgentV2CoreClient,
  type MCPDiscovery,
} from "../agents-v2";
import { createLocalMcpKey, revokeLocalMcpKey } from "../mcp-access";
import { Check, Copy, KeyRound, Plug, RefreshCw, ShieldCheck } from "../icons";
import {
  buildMcpSnippet,
  resolveLocalMcpEndpoints,
  type McpSnippetKind,
} from "../mcp-connect";
import { useUI } from "../ui-preferences";
import { Dialog } from "./shared";

const SNIPPET_TABS: { id: McpSnippetKind; label: string }[] = [
  { id: "prompt", label: "One-Sentence" },
  { id: "claude", label: "Claude Code" },
  { id: "codex", label: "Codex" },
  { id: "cursor_json", label: "Cursor / JSON" },
  { id: "rest", label: "REST / llms.txt" },
];

export function ConnectAgentModal({
  open,
  core,
  onClose,
  onTokenCreated,
}: {
  open: boolean;
  core: AgentV2CoreClient;
  onClose: () => void;
  onTokenCreated?: () => void;
}) {
  const { t } = useUI();
  const [kind, setKind] = useState<McpSnippetKind>("prompt");
  const [scope, setScope] = useState<"read" | "read_draft">("read");
  const [mintedToken, setMintedToken] = useState("");
  const [mintedKeyId, setMintedKeyId] = useState("");
  const [minting, setMinting] = useState(false);
  const [copied, setCopied] = useState<"snippet" | "url" | "llms" | null>(null);
  const [discovery, setDiscovery] = useState<MCPDiscovery | null>(null);
  const [testing, setTesting] = useState(false);
  const [error, setError] = useState("");

  const origin = useBrowserOrigin(open);
  const endpoints = resolveLocalMcpEndpoints(origin);

  const testHandshake = useCallback(async () => {
    setTesting(true);
    setError("");
    try {
      const res = await getMCPDiscovery(core);
      setDiscovery(res);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("MCP handshake check failed."),
      );
    } finally {
      setTesting(false);
    }
  }, [core, t]);

  useEffect(() => {
    if (!open) {
      setMintedToken("");
      setMintedKeyId("");
      setError("");
      setCopied(null);
      return;
    }
    void testHandshake();
  }, [open, testHandshake]);

  async function handleMintToken() {
    setMinting(true);
    setError("");
    try {
      const prevKeyId = mintedKeyId;
      const label =
        scope === "read_draft"
          ? "External Agent (Read+Draft)"
          : "External Agent (Read)";
      const res = await createLocalMcpKey(core, {
        label,
        scopes: scope === "read_draft" ? ["read", "draft"] : ["read"],
        monthlyLimit: 0,
      });
      if (prevKeyId) {
        await revokeLocalMcpKey(core, prevKeyId).catch(() => {});
      }
      setMintedToken(res.token);
      setMintedKeyId(res.meta?.id ?? "");
      onTokenCreated?.();
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to generate MCP token."),
      );
    } finally {
      setMinting(false);
    }
  }

  function copyValue(value: string, target: "snippet" | "url" | "llms") {
    void navigator.clipboard?.writeText(value);
    setCopied(target);
    window.setTimeout(() => {
      setCopied((cur) => (cur === target ? null : cur));
    }, 1400);
  }

  const snippet = useMemo(
    () =>
      endpoints.origin
        ? buildMcpSnippet(kind, endpoints.origin, mintedToken)
        : "",
    [kind, endpoints.origin, mintedToken],
  );

  if (!open) return null;
  if (!endpoints.origin)
    return (
      <Dialog onClose={onClose} title={t("Connect External Agent")}>
        <p role="status">{t("Browser address unavailable")}</p>
      </Dialog>
    );

  return (
    <Dialog onClose={onClose} title={t("Connect External Agent")} wide>
      <div className="mcp-connect-body" data-testid="connect-agent-modal">
        <div className="settings-modal-card">
          <div className="settings-modal-row">
            <strong>
              <Plug size={13} aria-hidden="true" /> {t("Local MCP & /llms.txt")}
            </strong>
            <div className="mcp-connect-badges">
              {discovery && (
                <span className="pill mono" data-testid="mcp-connect-handshake">
                  {discovery.toolCount} {t("Tools")} · {discovery.resourceCount}{" "}
                  {t("Resources")}
                </span>
              )}
              <button
                type="button"
                className="secondary"
                disabled={testing}
                onClick={() => void testHandshake()}
              >
                <RefreshCw size={12} aria-hidden="true" />
                <span>{testing ? t("Testing") : t("Test MCP")}</span>
              </button>
            </div>
          </div>

          <div className="mcp-connect-endpoints">
            <div className="settings-endpoint-row">
              <code className="mono">{endpoints.mcpUrl}</code>
              <button
                type="button"
                className="secondary"
                onClick={() => copyValue(endpoints.mcpUrl, "url")}
              >
                {copied === "url" ? <Check size={12} /> : <Copy size={12} />}
                <span>{copied === "url" ? t("Copied") : t("Copy")}</span>
              </button>
            </div>
            <div className="settings-endpoint-row">
              <code className="mono">{endpoints.llmsTxtUrl}</code>
              <button
                type="button"
                className="secondary"
                onClick={() => copyValue(endpoints.llmsTxtUrl, "llms")}
              >
                {copied === "llms" ? <Check size={12} /> : <Copy size={12} />}
                <span>{copied === "llms" ? t("Copied") : t("Copy")}</span>
              </button>
            </div>
          </div>
        </div>

        <div className="settings-modal-card">
          <div className="settings-modal-row">
            <strong>
              <KeyRound size={13} aria-hidden="true" /> {t("Scoped MCP Token")}
            </strong>
            <span className="pill">
              <ShieldCheck size={12} aria-hidden="true" />{" "}
              {t("Zero custody signing")}
            </span>
          </div>
          <div className="mcp-connect-token-bar">
            <div
              className="mcp-connect-scope-group"
              role="group"
              aria-label={t("Key scope")}
            >
              <button
                type="button"
                className={scope === "read" ? "is-selected" : ""}
                aria-pressed={scope === "read"}
                onClick={() => setScope("read")}
              >
                {t("Read-only")}
              </button>
              <button
                type="button"
                className={scope === "read_draft" ? "is-selected" : ""}
                aria-pressed={scope === "read_draft"}
                onClick={() => setScope("read_draft")}
              >
                {t("Read & draft")}
              </button>
            </div>
            <button
              type="button"
              className="primary"
              disabled={minting}
              data-testid="mcp-connect-mint-btn"
              onClick={() => void handleMintToken()}
            >
              <KeyRound size={13} aria-hidden="true" />
              <span>
                {mintedToken
                  ? t("Rotate scoped token")
                  : t("Generate scoped token")}
              </span>
            </button>
          </div>
          {mintedToken && (
            <div className="mcp-connect-minted-note" role="status">
              <Check size={13} aria-hidden="true" />
              <span>
                {t(
                  "Token injected below for one-time copy. Revoke anytime in Settings → Agents.",
                )}
              </span>
            </div>
          )}
        </div>

        <div className="settings-modal-card">
          <div className="settings-modal-row">
            <div
              className="mcp-connect-tabs"
              role="tablist"
              aria-label={t("Client preset")}
            >
              {SNIPPET_TABS.map((tab) => (
                <button
                  key={tab.id}
                  type="button"
                  role="tab"
                  aria-selected={kind === tab.id}
                  className={kind === tab.id ? "is-selected" : ""}
                  onClick={() => setKind(tab.id)}
                >
                  {t(tab.label)}
                </button>
              ))}
            </div>
            <button
              type="button"
              className="primary"
              data-testid="mcp-connect-copy-btn"
              onClick={() => copyValue(snippet, "snippet")}
            >
              {copied === "snippet" ? (
                <Check size={13} aria-hidden="true" />
              ) : (
                <Copy size={13} aria-hidden="true" />
              )}
              <span>
                {copied === "snippet" ? t("Copied") : t("Copy snippet")}
              </span>
            </button>
          </div>
          <pre
            className="mcp-connect-code mono"
            data-testid="mcp-connect-snippet"
          >
            {snippet}
          </pre>
        </div>

        {error && (
          <div className="wt-notice-err" role="alert">
            {error}
          </div>
        )}
      </div>
    </Dialog>
  );
}
