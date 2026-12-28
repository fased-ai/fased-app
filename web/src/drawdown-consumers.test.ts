import { fetchPortfolioDrawdown, resetPortfolioDrawdown } from "./trade-engine";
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
    expect(core.request.mock.calls).toEqual([["trade/drawdown"]]);
    expect(trade).toHaveBeenCalledWith(null);
    expect(tasks).toHaveBeenCalledWith(null);
  } finally {
    vi.unstubAllGlobals();
  }
});

it("only shares pending reads within the same session and retries after failure", async () => {
  let epoch = 1;
  const read = Object.assign(vi.fn().mockResolvedValue({ enabled: true }), {
    sessionEpoch: () => epoch,
  });
  const c = { request: read };
  const a = fetchPortfolioDrawdown(c);
  const b = fetchPortfolioDrawdown(c);
  expect(read).toHaveBeenCalledTimes(1);
  epoch++;
  const next = fetchPortfolioDrawdown(c);
  expect(read).toHaveBeenCalledTimes(2);
  expect((await Promise.allSettled([a, b, next])).map((r) => r.status)).toEqual(
    ["rejected", "rejected", "fulfilled"],
  );
  read.mockRejectedValueOnce(new Error("gap"));
  await expect(fetchPortfolioDrawdown(c)).rejects.toThrow("gap");
  await expect(fetchPortfolioDrawdown(c)).resolves.toEqual({ enabled: true });
  expect(read).toHaveBeenCalledTimes(4);
});

it("never serves a pre-reset result to a new reader", async () => {
  let finish!: (value: unknown) => void;
  const c = {
    request: vi
      .fn()
      .mockReturnValueOnce(
        new Promise((resolve) => {
          finish = resolve;
        }),
      )
      .mockResolvedValue({ tripped: false }),
  };
  const before = fetchPortfolioDrawdown(c);
  await resetPortfolioDrawdown(c);
  const refreshed = fetchPortfolioDrawdown(c);
  finish({ tripped: true });
  await expect(refreshed).resolves.toEqual({ tripped: false });
  await expect(before).rejects.toThrow("superseded");
  expect(c.request).toHaveBeenCalledTimes(3);
});
