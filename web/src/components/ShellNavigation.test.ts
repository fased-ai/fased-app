import { describe, expect, it } from "vitest";
import { shellPages, visibleShellPaths } from "./ShellNavigation";

describe("ShellNavigation consolidated top bar", () => {
  it("exposes strictly the five canonical primary workspaces with zero legacy terminals or dev harnesses", () => {
    const visible = visibleShellPaths(
      "ready",
      { walletSigner: true, financialExecution: true },
      false,
    );
    const paths = visible.map((p) => p.path);
    expect(paths).toEqual(["mine", "trade", "tasks", "intel", "agents/chat"]);
    expect(shellPages.map((p) => p.name)).toEqual([
      "Mine",
      "Trade",
      "Tasks",
      "News",
      "Chat",
    ]);
    expect(paths).not.toContain("terminals/satcoin");
    expect(paths).not.toContain("terminals/jupiter");
    expect(paths).not.toContain("terminals/hyperliquid");
    expect(paths).not.toContain("network");
    expect(paths).not.toContain("agents/memory");
    expect(paths).not.toContain("agents/news");
  });
});
