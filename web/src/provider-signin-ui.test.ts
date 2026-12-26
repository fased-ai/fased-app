import { describe, expect, it } from "vitest";
import {
  chatProbeStatus,
  isCompleteSignInCallback,
  preferDeviceLogin,
} from "./provider-signin-ui";

describe("isCompleteSignInCallback", () => {
  it("accepts complete OpenAI and Google loopback callback URLs", () => {
    expect(
      isCompleteSignInCallback(
        "openai",
        "  http://127.0.0.1:48123/auth/callback?code=abc123&state=xyz789&client_id=oaiapp_1  ",
      ),
    ).toBe(true);
    expect(
      isCompleteSignInCallback(
        "google",
        "http://localhost:8080/auth/callback?code=4/0A&state=st-1",
      ),
    ).toBe(true);
  });

  it("rejects incomplete, malformed, or non-loopback callback URLs", () => {
    expect(isCompleteSignInCallback("openai", "")).toBe(false);
    expect(isCompleteSignInCallback("openai", "   ")).toBe(false);
    expect(
      isCompleteSignInCallback(
        "openai",
        "http://127.0.0.1:48123/auth/callback?code=abc",
      ),
    ).toBe(false);
    expect(
      isCompleteSignInCallback(
        "openai",
        "http://127.0.0.1:48123/auth/callback?state=xyz",
      ),
    ).toBe(false);
    expect(
      isCompleteSignInCallback(
        "openai",
        "http://127.0.0.1:48123/wrong?code=abc&state=xyz",
      ),
    ).toBe(false);
    expect(
      isCompleteSignInCallback(
        "openai",
        "https://example.com/auth/callback?code=abc&state=xyz",
      ),
    ).toBe(false);
    expect(
      isCompleteSignInCallback(
        "openai",
        "https://auth.openai.com/api/accounts/authorize?state=xyz",
      ),
    ).toBe(false);
  });

  it("accepts OpenRouter pasted codes and callback URLs", () => {
    expect(isCompleteSignInCallback("openrouter", "or_code_123456")).toBe(true);
    expect(
      isCompleteSignInCallback(
        "openrouter",
        "http://127.0.0.1:9000/auth/callback?code=or_1234",
      ),
    ).toBe(true);
    expect(isCompleteSignInCallback("openrouter", "short")).toBe(false);
    expect(isCompleteSignInCallback("openrouter", "has spaces inside")).toBe(
      false,
    );
  });
});

it("offers device login on an installed or installable remote Codex host", () => {
  const cli = { binary: "codex", installed: true, supportsDevice: true };
  expect(preferDeviceLogin(true, "openai", cli)).toBe(true);
  expect(preferDeviceLogin(false, "openai", cli)).toBe(true);
  expect(preferDeviceLogin(true, "openai", { ...cli, installed: false })).toBe(
    false,
  );
  expect(
    preferDeviceLogin(true, "openai", { ...cli, supportsDevice: false }),
  ).toBe(false);
  expect(
    preferDeviceLogin(true, "openai", {
      ...cli,
      installed: false,
      canAutoInstall: true,
    }),
  ).toBe(true);
  expect(preferDeviceLogin(true, "google", cli)).toBe(false);
});

it("counts only current, selectable models for the selected Codex account", async () => {
  const { codexModelCount } = await import("./provider-signin-ui");
  const model = {
    provider: "openai",
    method: "cli",
    connectionRef: "a",
    selectable: true,
    availability: "available",
  };
  const account = {
    ref: "a",
    authMethod: "cli",
    binary: "codex",
    provider: "openai",
    liveCallsEnabled: true,
    catalog: {
      state: "ready",
      source: "codex:model/list",
      fetchedAt: 10,
      expiresAt: 20,
      models: [
        model,
        { ...model, connectionRef: "b" },
        { ...model, selectable: false },
      ],
    },
  } as unknown as import("./ai-connection").Connection;
  expect(codexModelCount(account, 11)).toBe(1);
  for (const patch of [
    { locked: true },
    { disabled: true },
    { planPaused: true },
    { liveCallsEnabled: false },
    { catalog: { ...account.catalog!, source: undefined } },
  ])
    expect(codexModelCount({ ...account, ...patch }, 11)).toBe(0);
  expect(codexModelCount(account, 20)).toBe(0);
});

it("opens the selected or default saved account before offering a new connection", async () => {
  const { primaryAccount } = await import("./provider-signin-ui");
  const accounts = [{ ref: "one" }, { ref: "two" }];
  expect(primaryAccount(accounts, "one", "two")).toBe(accounts[0]);
  expect(primaryAccount(accounts, "other", "two")).toBe(accounts[1]);
  expect(primaryAccount(accounts)).toBe(accounts[0]);
  expect(primaryAccount([])).toBeUndefined();
});

it("hides generated runtime labels but preserves distinct account names", async () => {
  const { accountLabel, connectionMethod } =
    await import("./provider-signin-ui");
  const a = {
    binary: "codex",
    provider: "openai",
    authMethod: "cli",
  } as import("./ai-connection").Connection;
  expect(accountLabel({ ...a, name: "Codex Desktop 0.7.7" })).toBe("ChatGPT");
  expect(accountLabel({ ...a, name: "Research team" })).toBe("Research team");
  expect(
    connectionMethod({ ...a, binary: "antigravity", provider: "google" }),
  ).toBe("Google account");
});

it("offers Google account setup without retired or unsupported subscription routes", async () => {
  const { setupRuntimes } = await import("./provider-signin-ui");
  const all = [
    { provider: "google", binary: "gemini" },
    { provider: "google", binary: "antigravity" },
    { provider: "anthropic", binary: "claude" },
  ] as import("./ai-connection").HostCLIStatus[];
  expect(setupRuntimes("google", all)).toEqual([all[1]]);
  expect(setupRuntimes("anthropic", all)).toEqual([]);
});

it("tracks the first model expiration across accounts without polling locked or failed connections", async () => {
  const { catalogCheckAt } = await import("./provider-signin-ui");
  const make = (state: string, expiresAt = 0) =>
    ({
      ref: "g",
      provider: "google",
      binary: "antigravity",
      authMethod: "cli",
      catalog: { state, expiresAt },
    }) as import("./ai-connection").Connection;
  const ready = make("ready", 110);
  expect(catalogCheckAt([make("ready", 120), ready], 100)).toBe(110);
  expect(catalogCheckAt([ready], 111)).toBe(0);
  expect(catalogCheckAt([make("loading")], 100)).toBe(0);
  expect(catalogCheckAt([make("unverified")], 100)).toBe(0);
  expect(
    catalogCheckAt(
      [
        { ...ready, locked: true },
        { ...ready, disabled: true },
        make("failed"),
      ],
      100,
    ),
  ).toBe(Infinity);
});

it("distinguishes a privacy block from an unavailable Chat provider", () => {
  const blocked = {
    ok: false,
    error:
      "local only or approval expired. Review Privacy mode for this model and purpose before sending",
  };
  expect(chatProbeStatus(blocked)).toBe("Permissions → Data");
  expect(chatProbeStatus({ ok: false, error: "private details" })).toBe(
    "Chat test failed",
  );
  expect(chatProbeStatus({ ok: true, detail: "ready (fixture)" })).toBe(
    "Chat test failed",
  );
  expect(
    chatProbeStatus({ ok: true, detail: "openai · model ready (cloud)" }),
  ).toBe("Chat verified");
});

it("distinguishes unnamed local servers without exposing their URLs", async () => {
  const { accountLabel } = await import("./provider-signin-ui");
  const a = {
    provider: "local",
    endpoint: "http://127.0.0.1:11434/v1",
  } as import("./ai-connection").Connection;
  expect(accountLabel(a)).toBe("Local AI · 11434");
  expect(
    accountLabel({ ...a, endpoint: "http://localhost:11435/private" }),
  ).toBe("Local AI · 11435");
  expect(accountLabel({ ...a, name: "Research" })).toBe("Research");
  expect(accountLabel({ ...a, endpoint: "" })).toBe("");
});
