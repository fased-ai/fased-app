import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { expect, it, vi } from "vitest";
import { ModelChoices, ModelPicker } from "./AIConnectionPickers";
const sample = vi.hoisted(() => {
  const model = {
    connectionRef: "acct-sample",
    provider: "sample",
    id: "sample-v1",
    name: "Sample One",
    method: "api-key",
    available: true,
    selectable: true,
    recommended: false,
    availability: "available",
  };
  return {
    ref: model.connectionRef,
    name: "Sample AI",
    provider: model.provider,
    authMethod: "api-key",
    capabilities: { taskCandidate: true },
    catalog: {
      version: 1,
      models: [
        model,
        { ...model, id: "hidden", availability: "hidden" },
        { ...model, id: "foreign", connectionRef: "other" },
        {
          ...model,
          id: "old",
          availability: "renamed",
          selectable: false,
          replacement: "sample-v1",
        },
      ],
    },
  };
});
vi.mock("../ai-connection", () => ({
  useAIConnection: () => ({ view: { connections: [sample] } }),
}));
vi.mock("../ui-preferences", () => ({
  useUI: () => ({ t: (s: string) => s }),
}));
function picker(forTask: boolean) {
  const props = {
    scheduled: forTask,
    pin: { connectionRef: sample.ref, model: "gone" },
    onPick: () => {},
    empty: "Clear choice",
  };
  return (
    renderToStaticMarkup(createElement(ModelPicker, props)) +
    renderToStaticMarkup(
      createElement(ModelChoices, { ...props, close: () => {} }),
    )
  );
}
it("searches registered models, keeps unavailable pins and separates Task authorization", () => {
  for (const task of [false, true]) {
    const html = picker(task);
    expect(html).not.toContain("<select");
    expect(html).toContain("Search models");
    expect(html).toContain("Sample One");
    expect(html).toContain("sample-v1");
    expect(html).toContain("gone");
    expect(html).toContain("Cancel");
    expect(html).not.toMatch(/>hidden<|foreign/);
    expect(html).toContain("renamed → sample-v1");
  }
  sample.capabilities.taskCandidate = false;
  expect(picker(true)).toContain("Draft only · scheduling unavailable");
  expect(picker(false)).not.toContain("Draft only · scheduling unavailable");
});
it("keeps a role pair intact and never substitutes an unavailable explicit binding", async () => {
  const { pickRoute } = await import("../ai-routes");
  const roles = {
    chat: { connectionRef: "chat", model: "ch" },
    fast: { connectionRef: "fast", model: "fa" },
    deep: { ask: true as const },
  };
  const thread = { connectionRef: "t1", model: "first" };
  const agent = { connectionRef: "a", model: "agent" };
  expect(pickRoute(roles, "chat", undefined, thread, agent)).toEqual(thread);
  expect(pickRoute(roles, "chat", undefined, undefined, agent)).toEqual(agent);
  expect(pickRoute(roles, "chat")).toEqual(roles.chat);
  expect(pickRoute(roles, "deep")).toEqual({ ask: true });
  for (const n of [1, 2]) {
    const task = { connectionRef: "task" + n, model: "m" + n };
    const node = { connectionRef: "node" + n, model: "n" + n };
    expect(pickRoute(roles, "fast", undefined, task)).toEqual(task);
    expect(pickRoute(roles, "fast", node, task)).toEqual(node);
    expect(pickRoute(roles, "chat", node, thread, agent)).toEqual(node);
  }
  expect(
    pickRoute(roles, "fast", { connectionRef: "lost", model: "" }),
  ).toEqual({ connectionRef: "lost", model: "" });
});

it("excludes cloud relays from a local Task even in a mixed catalog", () => {
  const account = structuredClone(sample);
  try {
    sample.provider = sample.authMethod = "local";
    for (const m of sample.catalog.models) m.provider = m.method = "local";
    sample.catalog.models.push({
      ...sample.catalog.models[0],
      id: "relay:CLOUD",
      name: "Relay",
    });
    expect(picker(true)).toContain("Sample One");
    expect(picker(true)).not.toContain("Relay");
  } finally {
    Object.assign(sample, account);
  }
});

it("lets a research draft pin a subscription without claiming permission to run", () => {
  const account = structuredClone(sample);
  try {
    sample.provider = "openai";
    sample.authMethod = "cli";
    for (const m of sample.catalog.models) {
      m.provider = "openai";
      m.method = "cli";
    }
    sample.capabilities.taskCandidate = false;
    const html = renderToStaticMarkup(
      createElement(ModelChoices, {
        scheduled: true,
        research: true,
        pin: { connectionRef: "", model: "" },
        onPick: () => {},
        empty: "Choose",
        close: () => {},
      }),
    );
    expect(html).toContain("Sample One");
    expect(html).toContain("Draft only");
  } finally {
    Object.assign(sample, account);
  }
});

it("offers normal scheduled routes in Permissions without authorizing research", () => {
  const was = sample.capabilities.taskCandidate;
  try {
    sample.capabilities.taskCandidate = true;
    const render = (sharing: boolean) =>
      renderToStaticMarkup(
        createElement(ModelChoices, {
          pin: { connectionRef: "", model: "" },
          onPick: () => {},
          close: () => {},
          empty: "Choose",
          scheduled: true,
          research: true,
          sharing,
        }),
      );
    expect(render(true)).not.toContain("Draft only");
    expect(render(false)).toContain("Draft only");
  } finally {
    sample.capabilities.taskCandidate = was;
  }
});
