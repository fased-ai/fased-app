import { expect, it, vi } from "vitest";
import { TradeDrawdownPane } from "./components/trade/TradeDrawdownPane";
import { useTaskControls } from "./pages/tasks/useTaskControls";

const core = vi.hoisted(() => ({ mode: "ready", request: vi.fn() }));
vi.mock("./core", () => ({ useCore: () => core }));
vi.mock("./ui-preferences", () => ({ useUI: () => ({ t: String }) }));
vi.mock("react", async (original) => ({
  ...(await original<typeof import("react")>()),
  useEffect: (run: () => void) => run(),
  useState: (initial: unknown) => [initial, vi.fn()],
}));

it("Trade and Tasks clear stale equity when a required observation fails", async () => {
  core.request.mockRejectedValue(new Error("unavailable"));
  const trade = vi.fn();
  const tasks = vi.fn();
  vi.stubGlobal("window", { setInterval: vi.fn() });
  try {
    TradeDrawdownPane({
      close: vi.fn(),
      trade: null,
      drawdownStatus: null,
      setDrawdownStatus: trade,
    });
    useTaskControls(
      { reqCore: core, setDrawdownStatus: tasks } as unknown as Parameters<
        typeof useTaskControls
      >[0],
      {} as Parameters<typeof useTaskControls>[1],
    );
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(core.request.mock.calls).toEqual([
      ["trade/drawdown"],
      ["trade/drawdown"],
    ]);
    expect(trade).toHaveBeenCalledWith(null);
    expect(tasks).toHaveBeenCalledWith(null);
  } finally {
    vi.unstubAllGlobals();
  }
});
