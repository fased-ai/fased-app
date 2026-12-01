import { resolveMcpDisplayOrigin } from "./desktop-runtime";

export type McpSnippetKind =
  "prompt" | "claude" | "codex" | "cursor_json" | "rest";

export type McpEndpoints = {
  origin: string;
  mcpUrl: string;
  apiMcpUrl: string;
  llmsTxtUrl: string;
  pointsUrl: string;
};

const PLACEHOLDER_TOKEN = "<YOUR_FASED_MCP_TOKEN>";

export function resolveLocalMcpEndpoints(href = ""): McpEndpoints {
  const origin = resolveMcpDisplayOrigin(href).replace(/\/+$/, "");
  return {
    origin,
    mcpUrl: `${origin}/mcp`,
    apiMcpUrl: `${origin}/api/v1/mcp`,
    llmsTxtUrl: `${origin}/llms.txt`,
    pointsUrl: `${origin}/api/v1/market/points`,
  };
}

function tokenOrPlaceholder(token?: string): string {
  const clean = (token ?? "").trim();
  return clean || PLACEHOLDER_TOKEN;
}

export function buildOneSentenceAgentPrompt(
  origin: string,
  token?: string,
): string {
  const ep = resolveLocalMcpEndpoints(origin);
  const tok = tokenOrPlaceholder(token);
  return `Connect to my local Fased MCP server at ${ep.mcpUrl} using header "Authorization: Bearer ${tok}" and read ${ep.llmsTxtUrl} so you can query my local market data, orderflow, Deribit options GEX, news, and tasks.`;
}

export function buildClaudeCodeCommand(origin: string, token?: string): string {
  const ep = resolveLocalMcpEndpoints(origin);
  const tok = tokenOrPlaceholder(token);
  return `claude mcp add --transport http fased ${ep.mcpUrl} --header "Authorization: Bearer ${tok}"`;
}

export function buildCodexCommand(origin: string, token?: string): string {
  const ep = resolveLocalMcpEndpoints(origin);
  const tok = tokenOrPlaceholder(token);
  return `export FASED_MCP_TOKEN="${tok}"\ncodex mcp add fased --url ${ep.mcpUrl} --bearer-token-env-var FASED_MCP_TOKEN`;
}

export function buildCursorJsonConfig(origin: string, token?: string): string {
  const ep = resolveLocalMcpEndpoints(origin);
  const tok = tokenOrPlaceholder(token);
  return JSON.stringify(
    {
      mcpServers: {
        fased: {
          url: ep.mcpUrl,
          headers: {
            Authorization: `Bearer ${tok}`,
          },
        },
      },
    },
    null,
    2,
  );
}

export function buildRestCurlSnippet(origin: string, token?: string): string {
  const ep = resolveLocalMcpEndpoints(origin);
  const tok = tokenOrPlaceholder(token);
  return [
    `# Discover local endpoints & schemas`,
    `curl -s "${ep.llmsTxtUrl}"`,
    ``,
    `# Query live BTC Deribit Options GEX / IV / Max Pain`,
    `curl -s -H "Authorization: Bearer ${tok}" "${ep.origin}/api/v1/market/options/gex?base=BTC"`,
    ``,
    `# Query unified market points (JSON / NDJSON / CSV)`,
    `curl -s -H "Authorization: Bearer ${tok}" "${ep.pointsUrl}?dataset=composite&base=BTC&limit=50"`,
  ].join("\n");
}

export function buildMcpSnippet(
  kind: McpSnippetKind,
  origin: string,
  token?: string,
): string {
  switch (kind) {
    case "prompt":
      return buildOneSentenceAgentPrompt(origin, token);
    case "claude":
      return buildClaudeCodeCommand(origin, token);
    case "codex":
      return buildCodexCommand(origin, token);
    case "cursor_json":
      return buildCursorJsonConfig(origin, token);
    case "rest":
      return buildRestCurlSnippet(origin, token);
  }
}
