import {
  Children,
  createElement,
  isValidElement,
  type ReactNode,
  type ButtonHTMLAttributes,
} from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { expect, it, vi } from "vitest";
import { TradeHeaderBar } from "../../components/trade/TradeHeaderBar";
import { DashboardToolbar } from "./DashboardToolbar";
import { useDashboardData } from "./useDashboardData";
import { useDashboardPanes } from "./useDashboardPanes";
import type { DashboardSession } from "./useDashboardSession";
import type { OverviewLayout } from "./useOverviewLayout";

vi.mock("../../live-price-store", () => ({ useLivePrice: () => null }));
vi.mock("../../components/trade/useLiveMargin", () => ({
  useLiveMargin: () => null,
}));

function buttons(node: ReactNode) {
  const found: ButtonHTMLAttributes<HTMLButtonElement>[] = [];
  function visit(child: ReactNode) {
    if (!isValidElement<ButtonHTMLAttributes<HTMLButtonElement>>(child)) return;
    if (child.type === "button") found.push(child.props);
    else Children.forEach(child.props.children, visit);
  }
  visit(node);
  return found;
}
function dashboard(
  trade: boolean | null,
  automation: "active" | "paused" | "stopped" | null,
  busy = false,
) {
  const request = vi.fn(
    async (_path: string, _method: string, _payload: unknown) => ({}),
  );
  const navigate = vi.fn();
  const session = {
    t: (key: string) => key,
    isReady: true,
    core: { request, mode: "ready" },
    navigate,
    wallets: [],
    balances: {},
    tasks: [],
    tradeBots: [],
    loadError: "",
    controlBusy: busy,
    tradeSnap: trade === null ? null : { killSwitchActive: trade },
    autoState:
      automation === null
        ? null
        : {
            killSwitchActive: automation === "stopped",
            paused: automation !== "active",
          },
    setTradeSnap: vi.fn(),
    setAutoState: vi.fn(),
    setControlBusy: vi.fn(),
    setLoadError: vi.fn(),
  } as unknown as DashboardSession;
  const layout = {
    activeTemplate: { name: "test" },
    hlInstruments: [],
  } as unknown as OverviewLayout;
  let header: ReactNode = null,
    pane: ReactNode = null;
  function Probe() {
    const data = useDashboardData(session, layout);
    header = DashboardToolbar({
      session,
      dashboardData: data,
      overviewLayout: layout,
    });
    pane = useDashboardPanes(data, session, layout).renderPaneBody(
      {} as never,
      { kind: "tasks" } as never,
    );
    return createElement("main", null, header, pane);
  }
  const markup = renderToStaticMarkup(createElement(Probe));
  const alerts = buttons(header).filter(
    (b) => b.className === "dash-alert-pill",
  );
  const action = buttons(pane).find((b) => b.className === "secondary")!;
  return { request, navigate, alerts, action, markup };
}
it("Pause cannot clear a trading stop", () => {
  const d = dashboard(true, "active");
  d.action.onClick!({} as never);
  expect(d.request.mock.calls).toEqual([
    ["automation/state", "POST", { action: "pause", reason: undefined }],
  ]);
});
for (const trade of [true, false, null]) {
  for (const automation of ["stopped", "paused", "active", null] as const) {
    it(`binds trade stop=${trade}, automation=${automation} independently`, () => {
      const d = dashboard(trade, automation);
      expect(d.markup.includes("Trading status unknown")).toBe(trade === null);
      expect(d.markup.includes("Automation status unknown")).toBe(
        automation === null,
      );
      expect(d.alerts).toHaveLength(
        Number(trade === true) + Number(automation === "stopped"),
      );
      if (trade) {
        expect(d.markup).toContain("Open Trade");
        d.alerts[0].onClick!({} as never);
        expect(d.navigate.mock.calls).toEqual([["trade"]]);
        expect(d.request).not.toHaveBeenCalled();
      }
      expect(d.action.disabled).toBe(automation === null);
      if (automation === "stopped") {
        const header = dashboard(trade, automation);
        header.alerts.at(-1)!.onClick!({} as never);
        expect(header.request.mock.calls).toEqual([
          ["automation/state", "POST", { action: "unkill", reason: undefined }],
        ]);
      }
      d.action.onClick!({} as never);
      if (!automation) {
        expect(d.request).not.toHaveBeenCalled();
        return;
      }
      const action =
        automation === "stopped"
          ? "unkill"
          : automation === "paused"
            ? "resume"
            : "pause";
      expect(d.action.children).toBe(
        action === "pause" ? "Pause automation" : "Resume automation",
      );
      expect(d.request.mock.calls).toEqual([
        ["automation/state", "POST", { action, reason: undefined }],
      ]);
    });
  }
}
it("blocks busy controls and overlapping header and pane clicks", () => {
  const busy = dashboard(true, "stopped", true);
  expect(busy.action.disabled).toBe(true);
  expect(busy.alerts[1].disabled).toBe(true);
  busy.alerts[1].onClick!({} as never);
  expect(busy.request).not.toHaveBeenCalled();
  const d = dashboard(true, "stopped");
  d.alerts[1].onClick!({} as never);
  d.action.onClick!({} as never);
  expect(d.request).toHaveBeenCalledTimes(1);
});
for (const active of [true, false, undefined]) {
  it(`Trade header only offers resume for a verified stop (${active})`, () => {
    const onToggleKill = vi.fn();
    let header: ReactNode = null;
    function Probe() {
      header = TradeHeaderBar({
        t: (key: string) => key,
        killSwitchActive: active,
        coreReady: true,
        feedsActive: false,
        feedsBusy: false,
        onToggleFeeds: vi.fn(),
        tradeBusy: false,
        onToggleKill,
      });
      return header;
    }
    const markup = renderToStaticMarkup(createElement(Probe));
    expect(markup.includes("Trading status unknown")).toBe(
      active === undefined,
    );
    const button = buttons(header).find((b) =>
      b.className?.includes("trd-kill-icon-btn"),
    )!;
    expect(button["aria-label"]).toContain(
      active ? "Resume trading" : "Emergency stop",
    );
    button.onClick!({} as never);
    expect(onToggleKill.mock.calls).toEqual([[active !== true]]);
  });
}
