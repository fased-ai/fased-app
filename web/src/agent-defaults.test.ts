import { describe, expect, it } from "vitest";
import { agentReplyDefaults, modelForProviderChange } from "./agent-defaults";

describe("Agent reply defaults", () => {
  it("inherits the agent provider/model and refuses missing or locked access", () => {
    const p = { provider: "openai", model: "gpt-4.1-mini-2025-04-14" };
    expect(
      agentReplyDefaults(p, { ref: "test-ref", locked: false, model: p.model }),
    ).toEqual({ connectionRef: "test-ref", model: p.model, ready: true });
    expect(agentReplyDefaults(p, null).ready).toBe(false);
    expect(
      agentReplyDefaults(p, { ref: "test-ref", locked: true, model: p.model })
        .ready,
    ).toBe(false);
    expect(
      agentReplyDefaults(p, {
        ref: "test-ref",
        locked: false,
        model: "different",
      }).ready,
    ).toBe(false);
  });
  it("keeps Demo explicit and does not substitute it for an unavailable provider", () => {
    expect(agentReplyDefaults({ provider: "none", model: "" }, null)).toEqual({
      connectionRef: "",
      model: "",
      ready: true,
    });
    expect(
      agentReplyDefaults({ provider: "xai", model: "grok" }, null).ready,
    ).toBe(false);
  });
});

function admitted(provider: string, id: string) {
  return {
    provider,
    ref: "ref",
    catalog: {
      models: [
        {
          provider,
          id,
          selectable: true,
          recommended: true,
          connectionRef: "ref",
        },
      ],
    },
  };
}

describe("Provider changes", () => {
  it("selects the connected model, clears Demo, and never carries a foreign model", () => {
    const model = "gpt-6.1-terra";
    expect(modelForProviderChange("openai", admitted("openai", model))).toBe(
      model,
    );
    expect(modelForProviderChange("none", admitted("openai", model))).toBe("");
    expect(modelForProviderChange("xai", admitted("openai", model))).toBe("");
    expect(modelForProviderChange("openai", undefined)).toBe("");
    expect(
      agentReplyDefaults(
        {
          provider: "none",
          model: modelForProviderChange("none", admitted("openai", model)),
        },
        null,
      ).ready,
    ).toBe(true);
  });
});

it("binds native provider defaults without carrying another provider or model", () => {
  for (const [provider, model] of [
    ["anthropic", "claude-sonnet-5-5"],
    ["xai", "grok-4.7"],
    ["moonshot", "kimi-k3.1-pro"],
    ["moonshot-intl", "moonshot-intl/kimi-k3.1-pro"],
    ["google", "gemini-3.8-flash"],
    ["openrouter", "google/gemini-3.8-flash"],
    ["qwen", "qwen3.8-flash"],
    ["opencode", "opencode/deepseek-v4.1-flash"],
  ]) {
    const access = {
      ref: provider + "-account",
      provider,
      model,
      locked: false,
    };
    expect(agentReplyDefaults({ provider, model }, access).ready).toBe(true);
    expect(
      agentReplyDefaults({ provider, model }, { ...access, provider: "openai" })
        .ready,
    ).toBe(false);
    expect(
      agentReplyDefaults({ provider, model }, { ...access, locked: true })
        .ready,
    ).toBe(false);
    expect(modelForProviderChange(provider, admitted(provider, model))).toBe(
      model,
    );
    expect(
      modelForProviderChange(provider, admitted("openai", "gpt-6.1-terra")),
    ).toBe("");
  }
});

it("uses a local account for inherited replies without becoming Demo or cloud access", () => {
  const p = { provider: "local", model: "gemma4:e2b" };
  const a = {
    ref: "local-ref",
    provider: "local",
    model: p.model,
    locked: false,
  };
  expect(agentReplyDefaults(p, a)).toEqual({
    connectionRef: "local-ref",
    model: p.model,
    ready: true,
  });
  expect(agentReplyDefaults(p, { ...a, provider: "openai" }).ready).toBe(false);
  expect(agentReplyDefaults(p, { ...a, locked: true }).ready).toBe(false);
  expect(modelForProviderChange("local", admitted("local", p.model))).toBe(
    p.model,
  );
});

for (const model of ["google/gemma-4-e2b", "google/gemma-4-E2B-it"]) {
  it(`retains the exact local model ID ${model}`, () => {
    expect(modelForProviderChange("local", admitted("local", model))).toBe(
      model,
    );
    expect(
      agentReplyDefaults(
        { provider: "local", model },
        { provider: "local", model, ref: "local-account", locked: false },
      ).ready,
    ).toBe(true);
    expect(modelForProviderChange("openai", admitted("local", model))).toBe("");
  });
}

it("accepts registered model IDs without guessing ownership from the name", () => {
  const account = {
    ref: "a",
    provider: "sample",
    catalog: {
      models: [
        {
          connectionRef: "a",
          provider: "sample",
          id: "new/family",
          selectable: true,
          recommended: true,
        },
      ],
    },
  };
  expect(modelForProviderChange("sample", account)).toBe("new/family");
  expect(modelForProviderChange("sample", { ...account, ref: "b" })).toBe("");
});
