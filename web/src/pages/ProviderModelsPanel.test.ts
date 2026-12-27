import { createElement } from "react";
import { expect, it, vi } from "vitest";
import { renderToStaticMarkup } from "react-dom/server";
import { ProviderModelsPanel } from "./ProviderModelsPanel";
import type { Connection } from "../ai-connection";
vi.mock("../core", () => ({ useCore: () => ({}) }));
vi.mock("../ui-preferences", () => ({
  useUI: () => ({ t: (s: string) => s }),
}));
vi.mock("../news", () => ({ testIntelConnector: vi.fn() }));
function panel(locked: boolean) {
  const view = {
    ref: "a",
    provider: "openai",
    authMethod: "cli",
    binary: "codex",
    locked,
    osProtected: true,
    cliVersion: "0.171.0",
  } as Connection;
  return renderToStaticMarkup(
    createElement(ProviderModelsPanel, {
      view,
      busy: false,
      provider: "openai",
      onRefresh: () => {},
      onUnlock: () => {},
    }),
  );
}
it("gives locked accounts a recovery step instead of unusable diagnostics", () => {
  const html = panel(true);
  expect(html).toContain("Unlock");
  expect(html).not.toMatch(/Test Chat|Refresh to|Quota used/);
});
it("keeps empty accounts actionable without a blank model test", () => {
  const html = panel(false);
  expect(html).toContain("Refresh");
  expect(html).not.toMatch(
    /Test Chat|Chat untested|Subscription expiry unavailable/,
  );
});

it("keeps the selected model and usage visible with technical details collapsed", () => {
  const now = Date.now() / 1000;
  const view = {
    ref: "a",
    provider: "openai",
    binary: "codex",
    authMethod: "cli",
    cliVersion: "0.180.0",
    model: "chosen",
    liveCallsEnabled: true,
    catalog: {
      source: "codex:model/list",
      state: "ready",
      fetchedAt: now - 1,
      expiresAt: now + 100,
      rateWindows: [
        { windowDurationMins: 10080, usedPercent: 24, resetsAt: now + 90 },
      ],
      models: [
        {
          connectionRef: "a",
          provider: "openai",
          id: "chosen",
          name: "Selected model",
          selectable: true,
          availability: "available",
          method: "cli",
        },
      ],
    },
  } as unknown as Connection;
  const html = renderToStaticMarkup(
    createElement(ProviderModelsPanel, {
      view,
      busy: false,
      provider: "openai",
      onRefresh: () => {},
      onUnlock: () => {},
    }),
  );
  const visible = html.replace(/<details>[\s\S]*?<\/details>/g, "");
  expect(visible).toContain("24%");
  expect(html).toContain("Enable Selected model");
  expect(html).not.toContain("Tasks blocked and untested");
  expect(visible).toContain("chosen");
  expect(visible).not.toMatch(/0\.180|MCP|Subscription expiry|untested/);
});

vi.mock("../ai-connection", () => ({
  useAIConnection: () => ({
    view: {
      connections: ["Codex CLI", "Codex CLI 2", "Research"].map((name, i) => ({
        name,
        ref: "acct-" + i,
        binary: "codex",
        provider: "openai",
        authMethod: "cli",
        locked: i === 1,
        capabilities: {
          taskCandidate: false,
          taskReason: "Long technical diagnostic",
        },
      })),
    },
  }),
}));
import { ModelChoices } from "./AIConnectionPickers";
it("shows friendly Chat accounts without changing references or Task eligibility", () => {
  const render = (scheduled = false) =>
    renderToStaticMarkup(
      createElement(ModelChoices, {
        pin: { connectionRef: "acct-0", model: "" },
        scheduled,
        onPick: () => {},
        empty: "No AI",
        close: () => {},
      }),
    );
  const html = render();
  expect(html).not.toContain("CLI");
  expect(html).toContain("ChatGPT 2");
  expect(html).toContain("Locked");
  expect(html).toContain("Research");
  expect(html).not.toMatch(/Subscription|This computer|Google account/);
  expect(render(true)).not.toContain("Long technical diagnostic");
});
it("shows enabled versus discovered models and never offers an expired Google switch", () => {
  const render = (expiresAt: number) =>
    renderToStaticMarkup(
      createElement(ProviderModelsPanel, {
        provider: "google",
        busy: false,
        onRefresh() {},
        onUnlock() {},
        view: {
          ref: "one",
          provider: "google",
          binary: "antigravity",
          authMethod: "cli",
          catalog: {
            state: "ready",
            expiresAt,
            models: ["first", "second"].map((name, i) => ({
              id: name,
              name,
              connectionRef: "one",
              provider: "google",
              method: "cli",
              selectable: !i,
              disabled: !!i,
              availability: "available",
            })),
          },
        } as Connection,
      }),
    );
  const fresh = render(Date.now() / 1000 + 60);
  expect(fresh).toContain("1 of 2 enabled");
  expect(fresh.match(/type="checkbox"/g)).toHaveLength(2);
  expect(render(1)).not.toContain('type="checkbox"');
});

it("keeps disabled research models manageable without adding them to Chat", () => {
  const ref = "google-1";
  const item = {
    connectionRef: ref,
    provider: "google",
    method: "cli",
    availability: "available",
    disabled: true,
    selectable: false,
    id: "research-only",
    name: "Research model",
  };
  const view = {
    ref,
    provider: "google",
    authMethod: "cli",
    researchModels: [item],
  } as Connection;
  const html = renderToStaticMarkup(
    createElement(ProviderModelsPanel, {
      view,
      busy: false,
      provider: "google",
      onRefresh: () => {},
      onUnlock: () => {},
    }),
  );
  expect(html).toContain("Enable Research model");
  expect(html).not.toContain("Tasks · 1");
});
