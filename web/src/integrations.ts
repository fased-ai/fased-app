import type { AgentV2CoreClient } from "./agents-v2";

export type ExternalMCPRemoteTool = {
  name: string;
  description?: string;
  inputSchema?: Record<string, unknown>;
  annotations?: Record<string, unknown>;
  schemaSha256?: string;
  pendingSchemaSha256?: string;
  schemaDrift?: boolean;
};

export type ExternalMCPRemoteResource = {
  uri: string;
  name: string;
  description?: string;
  mimeType?: string;
};

export type ExternalMCPServer = {
  id: string;
  name: string;
  endpoint: string;
  allowLocalhost: boolean;
  enabled: boolean;
  readOnly: boolean;
  hasAuthToken: boolean;
  allowedTools?: string[];
  lastSyncAt?: number;
  lastError?: string;
  toolCount: number;
  resourceCount: number;
  tools?: ExternalMCPRemoteTool[];
  resources?: ExternalMCPRemoteResource[];
};

export type ExternalMCPServerInput = {
  id: string;
  name: string;
  endpoint: string;
  allowLocalhost?: boolean;
  enabled?: boolean;
  readOnly?: boolean;
  authToken?: string;
  clearAuthToken?: boolean;
  allowedTools?: string[];
};

export type ExternalMCPCallResult = {
  serverId: string;
  tool: string;
  isError: boolean;
  untrusted: boolean;
  content: Record<string, unknown>[];
};

type CoreRequestOnly = Pick<AgentV2CoreClient, "request">;

export function parseAllowedToolsInput(raw: string): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const part of raw.split(",")) {
    const trimmed = part.trim();
    if (!trimmed || trimmed.length > 64 || seen.has(trimmed)) continue;
    seen.add(trimmed);
    out.push(trimmed);
    if (out.length >= 64) break;
  }
  return out;
}

export function listExternalMCPClients(core: CoreRequestOnly) {
  return core.request<{ clients: ExternalMCPServer[]; count: number }>(
    "mcp/clients",
  );
}

export function saveExternalMCPClient(
  core: CoreRequestOnly,
  input: ExternalMCPServerInput,
) {
  return core.request<ExternalMCPServer>("mcp/clients", "PUT", input);
}

export function deleteExternalMCPClient(core: CoreRequestOnly, id: string) {
  return core.request<{ deleted: boolean; id: string }>(
    `mcp/clients/${encodeURIComponent(id)}`,
    "DELETE",
  );
}

export function syncExternalMCPClient(core: CoreRequestOnly, id: string) {
  return core.request<ExternalMCPServer>(
    `mcp/clients/${encodeURIComponent(id)}/sync`,
    "POST",
  );
}

export function needsToolReview(tool: ExternalMCPRemoteTool) {
  return Boolean(tool.schemaDrift || tool.pendingSchemaSha256);
}

export function canApproveTool(tool: ExternalMCPRemoteTool) {
  const digest = /^[a-f0-9]{64}$/;
  const previous = tool.schemaSha256 ?? "";
  return (
    tool.schemaDrift === true &&
    !!tool.name &&
    (previous === "" || digest.test(previous)) &&
    digest.test(tool.pendingSchemaSha256 ?? "") &&
    previous !== tool.pendingSchemaSha256
  );
}

export async function approveExternalMCPTool(
  core: CoreRequestOnly,
  server: Pick<ExternalMCPServer, "id" | "endpoint">,
  tool: ExternalMCPRemoteTool,
) {
  const invalid = "Sync again to review the latest definition.";
  if (!canApproveTool(tool) || !server.endpoint) throw new Error(invalid);
  const updated = await core.request<ExternalMCPServer>(
    `mcp/clients/${encodeURIComponent(server.id)}/approve-schema`,
    "POST",
    {
      endpoint: server.endpoint,
      tool: tool.name,
      schemaSha256: tool.schemaSha256 ?? "",
      pendingSchemaSha256: tool.pendingSchemaSha256,
    },
  );
  const accepted = updated.tools?.find((item) => item.name === tool.name);
  if (
    updated.id !== server.id ||
    updated.endpoint !== server.endpoint ||
    !accepted ||
    needsToolReview(accepted) ||
    accepted.schemaSha256 !== tool.pendingSchemaSha256
  )
    throw new Error(invalid);
  return updated;
}

export async function callExternalMCPTool(
  core: CoreRequestOnly,
  id: string,
  tool: ExternalMCPRemoteTool,
  args: Record<string, unknown> = {},
) {
  if (needsToolReview(tool)) throw new Error("Calls blocked until approval");
  return core.request<ExternalMCPCallResult>(
    `mcp/clients/${encodeURIComponent(id)}/call`,
    "POST",
    { tool: tool.name, arguments: args },
  );
}
