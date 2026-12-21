import type { AgentV2CoreClient } from "./agents-v2";

export type LocalMcpKey = {
  id: string;
  label: string;
  scopes: string[];
  tier?: string;
  monthlyLimit?: number;
  callsMonth?: number;
  monthUtc?: string;
  createdAt: number;
  expiresAt: number;
};

export type LocalMcpStatus = { tokens: LocalMcpKey[] };
export function getLocalMcpStatus(
  core: AgentV2CoreClient,
): Promise<LocalMcpStatus> {
  return core.request<LocalMcpStatus>("mcp/tokens", "GET");
}
export async function createLocalMcpKey(
  core: AgentV2CoreClient,
  req: {
    label: string;
    scopes: string[];
    monthlyLimit?: number;
  },
): Promise<{ token: string; meta: LocalMcpKey }> {
  return core.request<{ token: string; meta: LocalMcpKey }>(
    "mcp/tokens",
    "POST",
    req,
  );
}

export async function revokeLocalMcpKey(
  core: AgentV2CoreClient,
  id: string,
): Promise<{ revoked: boolean; id: string }> {
  return core.request<{ revoked: boolean; id: string }>(
    `mcp/tokens/${encodeURIComponent(id)}`,
    "DELETE",
  );
}
