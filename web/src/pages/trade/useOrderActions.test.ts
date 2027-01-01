import { expect, it, vi } from "vitest";
import { useOrderActions } from "./useOrderActions";

const order = {
  id: "a",
  strategy: "limit",
  simulated: true,
  executionMode: "paper",
  status: "active",
  cancelRevision: "r1",
};
function setup(failure = false, live = false) {
  const request = vi.fn(async (path: string) => {
    if (path === "trade/state") return { plans: failure ? [order] : [] };
    if (failure && path.includes("/a/")) throw new Error("changed");
    return { ...order, status: "cancelled" };
  });
  const session = {
    core: { mode: "ready", request },
    selectedAccountId: live ? "venue:1" : "paper",
    selectedVenueAccount: live ? {} : null,
    venueOrders: [],
    trade: {
      plans: [
        order,
        { ...order, id: "b", cancelRevision: "r2" },
        { ...order, id: "stop", triggerPrice: 1 },
        { ...order, id: "tp", reduceOnly: true },
        { ...order, id: "partial", filledQty: 0.5 },
        { ...order, id: "live", simulated: false },
      ],
    },
    tradeReqRef: { current: 1 },
    mountedRef: { current: true },
    broadcastBusRef: { current: null },
    setTradeBusy: vi.fn(),
    setTradeError: vi.fn(),
    setTradeNotice: vi.fn(),
    setTrade: vi.fn(),
    t: (s: string) => s,
  };
  const args = [
    {},
    session,
    { refreshTrade: vi.fn() },
    {},
    {},
  ] as unknown as Parameters<typeof useOrderActions>;
  return {
    session,
    request,
    cancel: useOrderActions(...args).handleCancelAllOrders,
  };
}

it("never falls through to Paper from an empty venue", async () => {
  const { request, cancel } = setup(false, true);
  await cancel();
  expect(request).not.toHaveBeenCalled();
});
it.each([true, false])(
  "cancels only reviewed Paper entries and re-reads after partial failure %s",
  async (failure) => {
    const { request, session, cancel } = setup(failure);
    await cancel();
    expect(request.mock.calls).toEqual([
      ["trade/orders/a/cancel", "POST", { cancelRevision: "r1" }],
      ["trade/orders/b/cancel", "POST", { cancelRevision: "r2" }],
      ["trade/state"],
    ]);
    expect(session.setTradeNotice).toHaveBeenCalledTimes(failure ? 0 : 1);
    expect(session.setTradeError).toHaveBeenLastCalledWith(
      failure ? "Cancel all failed" : "",
    );
    expect(session.setTrade).toHaveBeenCalledWith(
      expect.objectContaining({ plans: failure ? [order] : [] }),
    );
  },
);

it.each([
  "lost",
  "invalid",
  "uncertain",
  "validation",
  "rejected",
  "preflight",
])("distinguishes %s order responses without resubmission", async (mode) => {
  const { session, request } = setup(false, true);
  const account = {
    id: "venue:1",
    executionMode: "live",
    venue: "lighter",
    label: "Demo",
  };
  const pushNotification = vi.fn(),
    setActiveBottomDockTab = vi.fn(),
    refreshTrade = vi.fn();
  const error = Object.assign(
    new Error(
      mode === "uncertain"
        ? "execution needs reconciliation\nconnection reset"
        : "Risk rejected",
    ),
    { status: mode === "uncertain" || mode === "validation" ? 400 : 403 },
  );
  request.mockReset().mockResolvedValueOnce({
    accounts: mode === "preflight" ? [] : [account],
  } as never);
  if (mode === "invalid") request.mockResolvedValueOnce({} as never);
  else
    request.mockRejectedValueOnce(
      mode === "lost" ? new TypeError("Failed to fetch") : error,
    );
  const args = [
    {},
    {
      ...session,
      accounts: [account],
      pushNotification,
      setActiveBottomDockTab,
      setSubmittingOrder: vi.fn(),
      stepUp: {
        runWithStepUp: (_: string, __: string, fn: () => Promise<void>) => fn(),
      },
    },
    { refreshTrade },
    { refreshVenueAccountState: vi.fn() },
    {},
  ] as unknown as Parameters<typeof useOrderActions>;
  await useOrderActions(...args).handleSubmitTrade({
    accountId: account.id,
    executionMode: "live",
    venue: "lighter",
    symbol: "BTC",
    interval: "1h",
    strategy: "market",
    mode: "manual",
    side: "buy",
    quantity: 1,
  });
  if (mode === "lost" || mode === "invalid" || mode === "uncertain") {
    expect(pushNotification).toHaveBeenCalledWith(
      expect.objectContaining({
        tone: "warn",
        title: "Pending verification",
        actionLabel: "Orders & fills",
      }),
    );
    pushNotification.mock.calls[0][0].onAction();
    expect(setActiveBottomDockTab).toHaveBeenCalledWith("fills");
    expect(refreshTrade).toHaveBeenCalled();
  } else {
    expect(pushNotification).not.toHaveBeenCalled();
    expect(session.setTradeError).toHaveBeenLastCalledWith(
      mode === "preflight"
        ? "Account unavailable. Select an account again."
        : "Risk rejected",
    );
  }
  expect(
    request.mock.calls.filter(([path]) => path === "trade/orders"),
  ).toHaveLength(mode === "preflight" ? 0 : 1);
});
