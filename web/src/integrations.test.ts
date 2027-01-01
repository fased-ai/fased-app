import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { IntegrationsPanel } from "./components/IntegrationsPanel";
import { describe, expect, it, vi } from "vitest";
import {
  approveExternalMCPTool,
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
    await callExternalMCPTool(
      core,
      "lab py",
      { name: "quote_lookup" },
      {
        symbol: "SOL",
      },
    );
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

const previous = "a".repeat(64);
const pending = "b".repeat(64);
const tool = {
  name: "quote",
  schemaDrift: true,
  schemaSha256: previous,
  pendingSchemaSha256: pending,
  description: "Changed <b>quote</b>",
  annotations: { readOnlyHint: false },
  inputSchema: { type: "object", required: ["symbol"] },
};
const server = {
  id: "lab py",
  endpoint: "https://example.invalid/mcp",
  tools: [tool],
};

it.each([previous, undefined])(
  "binds approval to the displayed endpoint and schema pair (%s)",
  async (schemaSha256) => {
    const reviewed = { ...tool, schemaSha256 };
    const updated = {
      ...server,
      tools: [{ name: tool.name, schemaSha256: pending }],
    };
    const request = vi.fn().mockResolvedValue(updated);
    await expect(
      callExternalMCPTool({ request }, server.id, reviewed),
    ).rejects.toThrow();
    expect(request).not.toHaveBeenCalled();
    await expect(
      approveExternalMCPTool({ request }, server, reviewed),
    ).resolves.toEqual(updated);
    expect(request.mock.calls).toEqual([
      [
        "mcp/clients/lab%20py/approve-schema",
        "POST",
        {
          endpoint: server.endpoint,
          tool: "quote",
          schemaSha256: schemaSha256 ?? "",
          pendingSchemaSha256: pending,
        },
      ],
    ]);
  },
);
it("rejects incomplete approval and never retries a stale review", async () => {
  const request = vi.fn().mockRejectedValue(new Error("stale"));
  for (const patch of [
    { schemaDrift: false },
    { pendingSchemaSha256: "" },
    { schemaSha256: "invalid" },
    { pendingSchemaSha256: previous },
  ]) {
    await expect(
      approveExternalMCPTool({ request }, server, { ...tool, ...patch }),
    ).rejects.toThrow();
  }
  expect(request).not.toHaveBeenCalled();
  await expect(
    approveExternalMCPTool({ request }, server, tool),
  ).rejects.toThrow("stale");
  expect(request).toHaveBeenCalledTimes(1);
});

it("keeps the block when the response does not confirm the displayed definition", async () => {
  const accepted = { name: tool.name, schemaSha256: pending };
  for (const response of [
    server,
    { ...server, tools: [{ ...accepted, schemaSha256: previous }] },
    { ...server, endpoint: "https://other.invalid", tools: [accepted] },
  ]) {
    const request = vi.fn().mockResolvedValue(response);
    await expect(
      approveExternalMCPTool({ request }, server, tool),
    ).rejects.toThrow("Sync again");
  }
});

vi.mock("./workspace", () => ({
  useWorkspace: () => ({ core: { mode: "ready" } }),
}));
vi.mock("./ui-preferences", () => ({ useUI: () => ({ t: String }) }));
vi.mock("react", async (original) => {
  const react = await original<typeof import("react")>();
  return {
    ...react,
    useState: (value: unknown) =>
      react.useState(Array.isArray(value) ? [server] : value),
  };
});
it("renders the remote definition as text inside an explicit approval review", () => {
  const html = renderToStaticMarkup(createElement(IntegrationsPanel));
  const review = html.slice(
    html.indexOf("<details"),
    html.indexOf("</details>"),
  );
  expect(review).toContain("Calls blocked until approval");
  expect(review).not.toContain("<b>quote</b>");
  for (const part of [
    "Changed &lt;b&gt;quote&lt;/b&gt;",
    "inputSchema",
    "symbol",
    "annotations",
    "readOnlyHint",
    previous,
    pending,
  ]) {
    expect(review).toContain(part);
    expect(review.indexOf(part)).toBeLessThan(
      review.indexOf("Approve tool definition"),
    );
  }
});
