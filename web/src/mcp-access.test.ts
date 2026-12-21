import { expect, it, vi } from "vitest";
import {
  createLocalMcpKey,
  getLocalMcpStatus,
  revokeLocalMcpKey,
} from "./mcp-access";
import { createTaskWorkflow } from "./tasks";

it("keeps credential management and local workflows independent of hosted and peer services", async () => {
  const request = vi.fn().mockResolvedValue({});
  const core = {
    mode: "ready",
    instanceId: "fixture",
    request,
    stream: vi.fn(),
  };
  const req = { label: "Local", scopes: ["read"] };
  await getLocalMcpStatus(core);
  await createLocalMcpKey(core, req);
  await revokeLocalMcpKey(core, "a/b");
  const workflow = {
    name: "Research",
    goalDomain: "research" as const,
    goalObjective: "Review",
    children: [],
  };
  await createTaskWorkflow(core, workflow);
  expect(request.mock.calls).toEqual([
    ["mcp/tokens", "GET"],
    ["mcp/tokens", "POST", req],
    ["mcp/tokens/a%2Fb", "DELETE"],
    ["tasks/workflow", "POST", workflow],
  ]);
});
