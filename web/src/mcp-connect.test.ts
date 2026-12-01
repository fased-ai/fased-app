import { describe, expect, it } from "vitest";
import {
  buildClaudeCodeCommand,
  buildCodexCommand,
  buildCursorJsonConfig,
  buildMcpSnippet,
  buildOneSentenceAgentPrompt,
  buildRestCurlSnippet,
  resolveLocalMcpEndpoints,
} from "./mcp-connect";

describe("mcp-connect snippet builders", () => {
  it("normalizes wails desktop origins to local loopback", () => {
    const ep = resolveLocalMcpEndpoints("wails://wails/#chat");
    expect(ep.origin).toBe("http://127.0.0.1:7331");
    expect(ep.mcpUrl).toBe("http://127.0.0.1:7331/mcp");
    expect(ep.apiMcpUrl).toBe("http://127.0.0.1:7331/api/v1/mcp");
    expect(ep.llmsTxtUrl).toBe("http://127.0.0.1:7331/llms.txt");
  });

  it("preserves remote HTTPS origins", () => {
    const ep = resolveLocalMcpEndpoints("https://node.example.ts.net/#trade");
    expect(ep.mcpUrl).toBe("https://node.example.ts.net/mcp");
    expect(ep.llmsTxtUrl).toBe("https://node.example.ts.net/llms.txt");
  });

  it("builds one-sentence prompt with placeholder or minted token", () => {
    const anon = buildOneSentenceAgentPrompt("http://127.0.0.1:7332");
    expect(anon).toContain("http://127.0.0.1:7332/mcp");
    expect(anon).toContain("http://127.0.0.1:7332/llms.txt");
    expect(anon).toContain("<YOUR_FASED_MCP_TOKEN>");

    const minted = buildOneSentenceAgentPrompt(
      "http://127.0.0.1:7332",
      "fased_mcp_secret123",
    );
    expect(minted).toContain("Bearer fased_mcp_secret123");
  });

  it("builds valid CLI, JSON, and REST snippets", () => {
    const claude = buildClaudeCodeCommand(
      "http://127.0.0.1:7332",
      "fased_mcp_abc",
    );
    expect(claude).toContain("claude mcp add --transport http fased");
    expect(claude).toContain("Bearer fased_mcp_abc");

    const codex = buildCodexCommand("http://127.0.0.1:7332", "fased_mcp_abc");
    expect(codex).toContain("codex mcp add fased --url");

    const parsed = JSON.parse(
      buildCursorJsonConfig("http://127.0.0.1:7332", "fased_mcp_abc"),
    ) as {
      mcpServers: {
        fased: { url: string; headers: { Authorization: string } };
      };
    };
    expect(parsed.mcpServers.fased.url).toBe("http://127.0.0.1:7332/mcp");
    expect(parsed.mcpServers.fased.headers.Authorization).toBe(
      "Bearer fased_mcp_abc",
    );

    const rest = buildRestCurlSnippet("http://127.0.0.1:7332", "fased_mcp_abc");
    expect(rest).toContain("/api/v1/market/options/gex?base=BTC");
    expect(rest).toContain("/api/v1/market/points");
    expect(buildMcpSnippet("prompt", "http://127.0.0.1:7332")).toBe(
      buildOneSentenceAgentPrompt("http://127.0.0.1:7332"),
    );
  });
});
