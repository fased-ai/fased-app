import { describe, expect, it, vi } from "vitest";
import {
  callExternalMCPTool,
  deleteExternalMCPClient,
  listExternalMCPClients,
  parseAllowedToolsInput,
  saveExternalMCPClient,
  syncExternalMCPClient,
} from "./integrations";

describe("integrations helpers and Core API wrappers", () => {
  it("parses and deduplicates comma-separated allowed tool names", () => {
    expect(
      parseAllowedToolsInput(" quote_lookup , metrics_read, quote_lookup,  "),
    ).toEqual(["quote_lookup", "metrics_read"]);
    expect(parseAllowedToolsInput("")).toEqual([]);
  });

  it("routes External MCP client calls to the expected Core routes", async () => {
    const request = vi.fn().mockResolvedValue({ ok: true });
    const core = { request };

    await listExternalMCPClients(core);
    await saveExternalMCPClient(core, {
      id: "lab py",
      name: "Lab Py",
      endpoint: "https://lab.example.com/mcp",
    });
    await syncExternalMCPClient(core, "lab py");
    await callExternalMCPTool(core, "lab py", "quote_lookup", {
      symbol: "SOL",
    });
    await deleteExternalMCPClient(core, "lab py");

    expect(request.mock.calls).toEqual([
      ["mcp/clients"],
      [
        "mcp/clients",
        "PUT",
        {
          id: "lab py",
          name: "Lab Py",
          endpoint: "https://lab.example.com/mcp",
        },
      ],
      ["mcp/clients/lab%20py/sync", "POST"],
      [
        "mcp/clients/lab%20py/call",
        "POST",
        { tool: "quote_lookup", arguments: { symbol: "SOL" } },
      ],
      ["mcp/clients/lab%20py", "DELETE"],
    ]);
  });
});
