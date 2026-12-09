import { openOwnerSetup } from "../../scripts/fixture-owner-setup.mjs";
import { expect, test } from "@playwright/test";
import { spawn } from "node:child_process";
import { mkdir, readFile } from "node:fs/promises";
import { join, resolve } from "node:path";
import { once } from "node:events";
import {
  installCoreFixture,
  openProviders,
  revealControl,
  exec,
  binary,
  fixturePassword,
  ownedFixtureOrigins,
  dir,
  url,
  output,
  start,
  stop,
  privateCLI,
} from "./helpers/core-fixture.ts";

installCoreFixture();

test("ordinary mobile Providers scrolls all brands and its saved lower account without overlays", async ({
  page,
  isMobile,
}) => {
  test.skip(!isMobile, "narrow provider pane regression");
  await stop();
  await start(true);
  const link = (
    await exec(binary, ["setup-link", "--data-dir", dir])
  ).stdout.trim();
  await page.goto(link);
  await expect(
    page.getByRole("button", { name: "Sign out", exact: true }),
  ).toBeVisible();
  const saved = await privateCLI(["ai-connection", "--request-stdin"], {
    action: "add",
    provider: "opencode",
    name: "Saved lower account",
    key: "fased-test-opencode-scroll-disposable",
    passphrase: "disposable-provider-scroll-vault",
  });
  expect(saved.liveCallsEnabled).toBe(false);
  const listen = new URL(url).host;
  await stop();
  await start(false, listen);
  await page.goto(url + "/#providers");
  await expect(
    page.getByRole("button", { name: "Sign out", exact: true }),
  ).toBeVisible();
  expect(
    (await (await page.request.get(url + "/api/v1/health")).json()).capabilities
      .aiFixture,
  ).toBeFalsy();
  const before = await privateCLI(["ai-connection"]);
  expect(before.connections.find((a: any) => a.ref === saved.ref).locked).toBe(
    true,
  );
  const writes: string[] = [],
    external: string[] = [];
  page.on("request", (request) => {
    if (!ownedFixtureOrigins.has(new URL(request.url()).origin))
      external.push(request.url());
    if (request.method() !== "GET" && request.url().includes("/api/v1/"))
      writes.push(request.url());
  });
  const providers = page.getByRole("region", {
    name: "Providers",
    exact: true,
  });
  const list = providers.locator(".providers-list");
  await expect(list).toHaveCSS("overflow-y", "auto");
  expect(await list.evaluate((el) => el.scrollHeight > el.clientHeight)).toBe(
    true,
  );
  const brands = await providers
    .locator(".provider-brand")
    .evaluateAll((elements) =>
      elements.map((el) => el.getAttribute("data-provider")!),
    );
  expect(brands).toContain("local");
  expect(brands).toContain("opencode");
  for (const id of brands) {
    const button = providers.locator(
      `[data-provider="${id}"] > .provider-brand-button`,
    );
    await button.click();
    await expect(button).toHaveAttribute("aria-pressed", "true");
    await expect(providers.locator(".provider-editor")).toBeVisible();
  }
  const lower = providers.locator(
    `.provider-account[data-account="${saved.ref}"]`,
  );
  await lower.click();
  await expect(lower).toHaveAttribute("aria-pressed", "true");
  await expect(providers.locator(".connection-status")).toContainText("Locked");
  expect(await list.evaluate((el) => el.scrollTop)).toBeGreaterThan(0);
  const bounds = await providers.evaluate((el) => {
    const list = el.querySelector(".providers-list")!.getBoundingClientRect();
    const editor = el
      .querySelector(".provider-editor")!
      .getBoundingClientRect();
    return {
      listBottom: list.bottom,
      editorTop: editor.top,
      editorRight: editor.right,
      width: innerWidth,
      scroll: document.documentElement.scrollWidth,
    };
  });
  expect(bounds.editorTop).toBeGreaterThanOrEqual(bounds.listBottom);
  expect(bounds.editorRight).toBeLessThanOrEqual(bounds.width);
  expect(bounds.scroll).toBeLessThanOrEqual(bounds.width);
  expect((await privateCLI(["ai-connection"])).connections).toEqual(
    before.connections,
  );
  expect(writes).toEqual([]);
  expect(external).toEqual([]);
});

test("passwordless OS-protected providers work without a vault passphrase", async ({
  page,
}) => {
  await page.goto(url + "/#overview");
  const claim = JSON.parse(
    await readFile(join(dir, "claim-code.json"), "utf8"),
  );
  await openOwnerSetup(page, claim.code);
  await page.getByLabel("Create owner password").fill(fixturePassword);
  await page
    .getByRole("button", { name: "Claim workspace", exact: true })
    .click();
  await expect(
    page.getByRole("heading", { name: "Dashboard", exact: true }),
  ).toBeVisible();
  const token = await page.evaluate(() =>
    sessionStorage.getItem("fased.core.session.v1"),
  );
  const baseConnection = await (
    await page.request.get(url + "/api/v1/ai/connection", {
      headers: { Authorization: `Bearer ${token}` },
    })
  ).json();

  let savedAccount: Record<string, any> | undefined;
  let signIn: Record<string, any> | undefined;
  const postedActions: Record<string, unknown>[] = [];
  const makeAccount = (catalogState: string) => ({
    ...baseConnection,
    ref: "acct-os-1",
    name: "OS Protected OpenAI",
    provider: "openai",
    authMethod: savedAccount?.authMethod ?? "api-key",
    credentialMode: "openai",
    credentialModes: ["openai", "openrouter", "local"],
    osVaultAvailable: true,
    osProtected: true,
    locked: false,
    testOnly: false,
    liveCallsEnabled: true,
    persistentTaskAccessAvailable: true,
    model: "gpt-6.2-sol",
    catalog: {
      ...baseConnection.catalog,
      state: catalogState,
      models: [
        {
          id: "gpt-6.2-sol",
          name: "GPT-6.2 Sol",
          provider: "openai",
          method: savedAccount?.authMethod ?? "api-key",
          connectionRef: "acct-os-1",
          recommended: true,
          selectable: true,
          availability: "ready",
        },
      ],
    },
  });
  const rootPayload = () => ({
    ...baseConnection,
    ...(savedAccount ?? {}),
    credentialModes: ["openai", "openrouter", "local"],
    osVaultAvailable: true,
    signInAvailable: true,
    liveCallsEnabled: true,
    persistentTaskAccessAvailable: true,
    connections: savedAccount ? [savedAccount] : [],
    ...(signIn ? { signIn } : {}),
  });

  await page.route("**/api/v1/ai/connection", async (route) => {
    if (route.request().method() === "GET") {
      await route.fulfill({ json: rootPayload() });
      return;
    }
    const body = route.request().postDataJSON() as Record<string, any>;
    postedActions.push(body);
    expect(body).not.toHaveProperty("passphrase");
    const now = Math.floor(Date.now() / 1000);
    if (body.action === "sign-in-start") {
      signIn = {
        id: "si-os-1",
        provider: "openai",
        state: "waiting",
        url: "https://auth.openai.com/oauth/authorize?state=mock-os-1",
        expiresAt: now + 300,
        remote: false,
      };
    } else if (body.action === "sign-in-complete") {
      signIn = undefined;
      savedAccount = makeAccount("ready");
      savedAccount.authMethod = "sign-in";
    } else if (body.action === "add") {
      savedAccount = makeAccount("missing");
    } else if (body.action === "models-refresh") {
      savedAccount = makeAccount("ready");
    } else if (body.action === "remove") {
      savedAccount = undefined;
    }
    await route.fulfill({ json: rootPayload() });
  });

  await openProviders(page);
  const editor = page.getByRole("region", { name: "Providers", exact: true });
  await expect(editor).toBeVisible();
  await expect(editor.getByLabel("Vault passphrase")).toHaveCount(0);

  // Local passwordless sign-in auto-completes once callback-ready without extra Finish clicks.
  await editor.getByRole("button", { name: "Sign in", exact: true }).click();
  await editor
    .getByRole("button", { name: "Continue with ChatGPT", exact: true })
    .click();
  const openSignIn = editor.getByRole("link", {
    name: "Open sign-in",
    exact: true,
  });
  await expect(openSignIn).toHaveClass(/\bprimary\b/);
  await expect(
    editor.getByRole("button", { name: "Finish", exact: true }),
  ).toHaveCount(0);
  signIn = { ...signIn, state: "callback-ready" };
  await page.evaluate(() =>
    window.dispatchEvent(new Event("ai-connection-changed")),
  );
  await expect
    .poll(() => postedActions.some((a) => a.action === "sign-in-complete"))
    .toBe(true);

  // Switch to adding a passwordless API key account with catalog refresh in Models header and 1-click Remove.
  const addAccountBtn = editor.getByRole("button", {
    name: "Add account",
    exact: true,
  });
  await expect(addAccountBtn).toBeVisible();
  await addAccountBtn.click();
  savedAccount = undefined;
  await editor.getByRole("button", { name: "API key", exact: true }).click();
  await expect(editor.getByLabel("Vault passphrase")).toHaveCount(0);
  await editor
    .getByLabel("API key", { exact: true })
    .fill("disposable-os-vault-input-not-issued");
  await editor.getByRole("button", { name: "Save", exact: true }).click();
  await expect(editor.locator(".provider-models")).toBeVisible();
  const refreshModels = editor
    .locator(".provider-models header")
    .getByRole("button", { name: "Refresh", exact: true });
  await expect(refreshModels).toBeVisible();
  await refreshModels.click();
  await expect
    .poll(() => postedActions.some((a) => a.action === "models-refresh"))
    .toBe(true);
  await expect(refreshModels).toBeVisible();
  await expect(editor.locator(".provider-models")).toContainText(
    /Recommended|Ready/,
  );

  // 1-click Remove requires no passphrase and Lock/Unlock are hidden for OS-protected vaults.
  await editor.getByText("Edit", { exact: true }).click();
  await expect(editor.getByLabel("Vault passphrase")).toHaveCount(0);
  await expect(
    editor.getByRole("button", { name: "Lock", exact: true }),
  ).toHaveCount(0);
  await expect(
    editor.getByRole("button", { name: "Unlock", exact: true }),
  ).toHaveCount(0);
  await editor.getByRole("button", { name: "Remove", exact: true }).click();
  await expect
    .poll(() => postedActions.some((a) => a.action === "remove"))
    .toBe(true);
});

test("remote passwordless sign-in auto-completes from guided modal without details clutter", async ({
  page,
}) => {
  await page.goto(url + "/#overview");
  const claim = JSON.parse(
    await readFile(join(dir, "claim-code.json"), "utf8"),
  );
  await openOwnerSetup(page, claim.code);
  await page.getByLabel("Create owner password").fill(fixturePassword);
  await page
    .getByRole("button", { name: "Claim workspace", exact: true })
    .click();
  await expect(
    page.getByRole("heading", { name: "Dashboard", exact: true }),
  ).toBeVisible();
  const token = await page.evaluate(() =>
    sessionStorage.getItem("fased.core.session.v1"),
  );
  const baseConnection = await (
    await page.request.get(url + "/api/v1/ai/connection", {
      headers: { Authorization: `Bearer ${token}` },
    })
  ).json();

  let savedAccount: Record<string, any> | undefined;
  let signIn: Record<string, any> | undefined;
  const postedActions: Record<string, any>[] = [];
  const rootPayload = () => ({
    ...baseConnection,
    ...(savedAccount ?? {}),
    credentialModes: ["openai", "openrouter", "local"],
    osVaultAvailable: true,
    signInAvailable: true,
    liveCallsEnabled: true,
    persistentTaskAccessAvailable: true,
    connections: savedAccount ? [savedAccount] : [],
    ...(signIn ? { signIn } : {}),
  });

  await page.route("**/api/v1/ai/connection", async (route) => {
    if (route.request().method() === "GET") {
      await route.fulfill({ json: rootPayload() });
      return;
    }
    const body = route.request().postDataJSON() as Record<string, any>;
    postedActions.push(body);
    const now = Math.floor(Date.now() / 1000);
    if (body.action === "sign-in-start") {
      signIn = {
        id: "si-remote-os-1",
        provider: "openai",
        state: "waiting",
        url: "https://auth.openai.com/api/accounts/authorize?state=mock-remote-1",
        expiresAt: now + 300,
        remote: true,
      };
    } else if (body.action === "sign-in-complete") {
      signIn = undefined;
      savedAccount = {
        ...baseConnection,
        ref: "acct-remote-os-1",
        name: "Remote OpenAI",
        provider: "openai",
        authMethod: "sign-in",
        credentialMode: "openai",
        credentialModes: ["openai", "openrouter", "local"],
        osVaultAvailable: true,
        osProtected: true,
        locked: false,
        testOnly: false,
        liveCallsEnabled: true,
        persistentTaskAccessAvailable: true,
        model: "gpt-6.2-sol",
        catalog: {
          ...baseConnection.catalog,
          state: "ready",
          models: [
            {
              id: "gpt-6.2-sol",
              name: "GPT-6.2 Sol",
              provider: "openai",
              method: "sign-in",
              connectionRef: "acct-remote-os-1",
              recommended: true,
              selectable: true,
              availability: "ready",
            },
          ],
        },
      };
    }
    await route.fulfill({ json: rootPayload() });
  });

  await openProviders(page);
  const editor = page.getByRole("region", { name: "Providers", exact: true });
  await expect(editor).toBeVisible();
  await editor.getByRole("button", { name: "Sign in", exact: true }).click();
  await editor
    .getByRole("button", { name: "Continue with ChatGPT", exact: true })
    .click();

  const modal = editor.getByRole("dialog", { name: "OpenAI", exact: true });
  await expect(modal).toBeVisible();
  await expect(
    modal.getByRole("link", { name: "Open sign-in", exact: true }),
  ).toBeVisible();
  await expect(modal).toContainText("127.0.0.1");
  await expect(
    modal.getByRole("button", { name: "Paste", exact: true }),
  ).toBeVisible();

  await modal
    .getByLabel("Redirect URL", { exact: true })
    .fill(
      "  http://127.0.0.1:48123/auth/callback?code=cb_12345&state=mock-remote-1  ",
    );
  await expect
    .poll(
      () =>
        postedActions.find((a) => a.action === "sign-in-complete")?.callback,
    )
    .toBe(
      "http://127.0.0.1:48123/auth/callback?code=cb_12345&state=mock-remote-1",
    );
  await expect(modal).toHaveCount(0);
  await expect(editor.locator(".provider-editor details")).toHaveCount(0);
  await expect(editor.locator("details")).toHaveCount(0);
  await expect(
    editor.getByRole("button", { name: "Edit", exact: true }),
  ).toBeVisible();
});

test("Host CLI subscription detection, connect, and device-code auth modal", async ({
  page,
}) => {
  await page.goto(url + "/#overview");
  const claim = JSON.parse(
    await readFile(join(dir, "claim-code.json"), "utf8"),
  );
  await openOwnerSetup(page, claim.code);
  await page.getByLabel("Create owner password").fill(fixturePassword);
  await page
    .getByRole("button", { name: "Claim workspace", exact: true })
    .click();
  await expect(
    page.getByRole("heading", { name: "Dashboard", exact: true }),
  ).toBeVisible();
  const token = await page.evaluate(() =>
    sessionStorage.getItem("fased.core.session.v1"),
  );
  const baseConnection = await (
    await page.request.get(url + "/api/v1/ai/connection", {
      headers: { Authorization: `Bearer ${token}` },
    })
  ).json();

  let savedAccount: Record<string, any> | undefined;
  let cliAuth: Record<string, any> | null = null;
  const postedActions: Record<string, any>[] = [];
  const hostClis = [
    {
      provider: "openai",
      binary: "codex",
      label: "Codex CLI",
      installed: true,
      authenticated: true,
      account: "Logged in using ChatGPT",
      supportsDevice: true,
      loginCommand: "codex login --device-auth",
      installHint: "npm install -g @openai/codex",
      models: ["gpt-5.4"],
    },
    {
      provider: "anthropic",
      binary: "claude",
      label: "Claude Code",
      installed: true,
      authenticated: false,
      supportsDevice: false,
      loginCommand: "claude auth login",
      installHint: "npm install -g @anthropic-ai/claude-code",
      models: ["claude-sonnet-4-6"],
    },
    {
      provider: "google",
      binary: "antigravity",
      label: "Antigravity ACP",
      transport: "acp",
      version: "1.5.13",
      binaryPath: "/home/user/.t3/tools/antigravity-acp/antigravity",
      installed: true,
      authenticated: false,
      supportsDevice: false,
      loginCommand: "antigravity acp --login",
      installHint: "Install Antigravity desktop or run antigravity acp",
      models: ["gemini-4-neon", "gemini-4-carbon", "gemini-3.8-flash"],
    },
    {
      provider: "google",
      binary: "gemini",
      label: "Gemini CLI",
      transport: "cli",
      installed: false,
      authenticated: false,
      supportsDevice: false,
      loginCommand: "gemini",
      installHint: "npm install -g @google/gemini-cli",
      models: ["gemini-2.5-pro"],
    },
  ];

  const rootPayload = () => ({
    ...baseConnection,
    ...(savedAccount ?? {}),
    credentialModes: ["openai", "anthropic", "google", "local"],
    osVaultAvailable: true,
    signInAvailable: true,
    liveCallsEnabled: true,
    persistentTaskAccessAvailable: true,
    hostClis,
    ...(cliAuth ? { cliAuth } : {}),
    connections: savedAccount ? [savedAccount] : [],
  });

  await page.route("**/api/v1/ai/connection", async (route) => {
    if (route.request().method() === "GET") {
      await route.fulfill({ json: rootPayload() });
      return;
    }
    const body = route.request().postDataJSON() as Record<string, any>;
    postedActions.push(body);
    const now = Math.floor(Date.now() / 1000);
    if (body.action === "cli-connect") {
      cliAuth = null;
      savedAccount = {
        ...baseConnection,
        ref: "acct-cli-openai-1",
        name: body.name || "Codex CLI",
        provider: body.provider || "openai",
        authMethod: "cli",
        credentialMode: "cli",
        osVaultAvailable: true,
        osProtected: true,
        locked: false,
        testOnly: false,
        liveCallsEnabled: true,
        model: "gpt-5.4",
        catalog: {
          ...baseConnection.catalog,
          state: "ready",
          models: [
            {
              id: "gpt-5.4",
              name: "GPT-5.4",
              provider: "openai",
              method: "cli",
              connectionRef: "acct-cli-openai-1",
              recommended: true,
              selectable: true,
              availability: "available",
            },
          ],
        },
      };
    } else if (body.action === "cli-auth-start") {
      cliAuth = {
        id: "cli-auth-1",
        provider: body.provider || "anthropic",
        binary: body.provider === "anthropic" ? "claude" : "codex",
        state: "awaiting-code",
        verificationUrl: "https://auth.example.com/device",
        userCode: "ABCD-1234",
        expiresAt: now + 300,
      };
    } else if (body.action === "cli-auth-cancel") {
      cliAuth = null;
    } else if (body.action === "set-enabled" && savedAccount) {
      savedAccount = {
        ...savedAccount,
        disabled: !!body.disabled,
      };
    }
    await route.fulfill({ json: rootPayload() });
  });

  await openProviders(page);
  const editor = page.getByRole("region", { name: "Providers", exact: true });
  await expect(editor).toBeVisible();

  await editor.getByRole("button", { name: "CLI", exact: true }).click();
  await expect(editor.locator(".cli-status-card")).toContainText("Codex CLI");
  await expect(editor.locator(".cli-status-card")).toContainText("Connected");
  await expect(editor.locator(".cli-status-card")).toContainText(
    "Logged in using ChatGPT",
  );
  await editor
    .getByRole("button", { name: "Connect CLI", exact: true })
    .click();

  await expect
    .poll(() => postedActions.find((a) => a.action === "cli-connect"))
    .toEqual({ action: "cli-connect", provider: "openai" });
  await expect(editor.getByRole("status")).toContainText("Unlocked");

  await editor
    .getByRole("button", { name: "Add account", exact: true })
    .click();
  await page.getByRole("button", { name: /^Anthropic$/ }).click();
  await editor.getByRole("button", { name: "CLI", exact: true }).click();
  await expect(editor.locator(".cli-status-card")).toContainText("Claude Code");
  await expect(editor.locator(".cli-status-card")).toContainText(
    "Sign in required",
  );
  await editor
    .getByRole("button", { name: "Sign in via CLI", exact: true })
    .click();

  const authDialog = editor.getByRole("dialog", {
    name: "Claude Code",
    exact: true,
  });
  await expect(authDialog).toBeVisible();
  await expect(
    authDialog.getByRole("link", { name: "Open sign-in", exact: true }),
  ).toHaveAttribute("href", "https://auth.example.com/device");
  await expect(authDialog.getByLabel("Device code")).toContainText("ABCD-1234");
  await authDialog.getByRole("button", { name: "Cancel", exact: true }).click();
  await expect
    .poll(() => postedActions.some((a) => a.action === "cli-auth-cancel"))
    .toBe(true);
  await expect(authDialog).toHaveCount(0);

  await page.getByRole("button", { name: /^Google$/ }).click();
  await editor.getByRole("button", { name: "CLI", exact: true }).click();
  await expect(editor.locator(".cli-status-card")).toContainText(
    "Antigravity ACP",
  );
  await expect(editor.locator(".cli-status-card")).toContainText("v1.5.13");
  await expect(editor.locator(".cli-status-card")).toContainText(
    "Sign in required",
  );
  await editor.getByRole("button", { name: "Gemini CLI", exact: true }).click();
  await expect(editor.locator(".cli-status-card")).toContainText("Gemini CLI");
  await expect(editor.locator(".cli-status-card")).toContainText(
    "Not installed",
  );
  await editor
    .getByRole("button", { name: "Check again", exact: true })
    .click();
  await expect
    .poll(() => postedActions.some((a) => a.action === "cli-probe"))
    .toBe(true);

  await editor.locator('[data-account="acct-cli-openai-1"]').click();
  const enabledSwitch = editor.getByRole("checkbox", {
    name: "Enabled",
    exact: true,
  });
  await expect(enabledSwitch).toBeChecked();
  await enabledSwitch.uncheck();
  await expect
    .poll(() => postedActions.find((a) => a.action === "set-enabled"))
    .toEqual({
      action: "set-enabled",
      ref: "acct-cli-openai-1",
      disabled: true,
    });
  await expect(editor.getByRole("status")).toContainText("Disabled");
});

test("unified Settings Providers inline toggle and 3-step Add provider wizard work end-to-end", async ({
  page,
  isMobile,
}) => {
  await page.goto(url + "/#overview");
  await openOwnerSetup(
    page,
    JSON.parse(await readFile(join(dir, "claim-code.json"), "utf8")).code,
  );
  await page.getByLabel("Create owner password").fill(fixturePassword);
  await page
    .getByRole("button", { name: "Claim workspace", exact: true })
    .click();
  await expect(
    page.getByRole("button", { name: "Sign out", exact: true }),
  ).toBeVisible();

  const postedActions: Record<string, any>[] = [];
  let savedAccount: Record<string, any> | null = null;
  const baseConnection = await privateCLI(["ai-connection"]);
  const hostClis = [
    {
      provider: "google",
      binary: "antigravity",
      label: "Antigravity ACP",
      transport: "acp",
      version: "1.5.13",
      binaryPath: "/home/user/.t3/tools/antigravity-acp/antigravity",
      installed: true,
      authenticated: true,
      account: "Google AI Ultra",
      supportsDevice: false,
      loginCommand: "antigravity acp --login",
      installHint: "Install Antigravity desktop or run antigravity acp",
      models: ["gemini-4-neon", "gemini-3.8-flash"],
    },
  ];
  const rootPayload = () => ({
    ...baseConnection,
    ...(savedAccount ?? {}),
    osVaultAvailable: true,
    signInAvailable: true,
    liveCallsEnabled: true,
    hostClis,
    connections: savedAccount ? [savedAccount] : [],
  });

  await page.route("**/api/v1/ai/connection", async (route) => {
    if (route.request().method() === "GET") {
      await route.fulfill({ json: rootPayload() });
      return;
    }
    const body = route.request().postDataJSON() as Record<string, any>;
    postedActions.push(body);
    if (body.action === "cli-connect") {
      savedAccount = {
        ...baseConnection,
        ref: "acct-wiz-1",
        name: body.name || "Antigravity ACP",
        provider: body.provider || "google",
        authMethod: "cli",
        credentialMode: "cli",
        binary: body.binary || "antigravity",
        binaryPath: body.binaryPath || "",
        configDir: body.configDir || "",
        accentColor: body.accentColor || "",
        cliVersion: "1.5.13",
        disabled: false,
        osVaultAvailable: true,
        osProtected: true,
        locked: false,
        testOnly: false,
        liveCallsEnabled: true,
        model: "gemini-3.8-flash",
        catalog: {
          ...baseConnection.catalog,
          state: "ready",
          models: [
            {
              id: "gemini-3.8-flash",
              name: "Gemini 3.8 Flash",
              provider: "google",
              method: "cli",
              connectionRef: "acct-wiz-1",
              recommended: true,
              selectable: true,
              availability: "available",
            },
          ],
        },
      };
    } else if (body.action === "set-enabled" && savedAccount) {
      savedAccount = { ...savedAccount, disabled: !!body.disabled };
    }
    await route.fulfill({ json: rootPayload() });
  });

  await page.getByRole("button", { name: "Settings", exact: true }).click();

  const settingsDialog = page.getByRole("dialog", { name: /Settings \// });
  await settingsDialog
    .locator(".settings-modal-tabs")
    .getByRole("button", { name: "AI Providers", exact: true })
    .click();
  await settingsDialog
    .getByRole("button", { name: "Add provider", exact: true })
    .click();

  const wizard = page.getByRole("dialog", {
    name: "Add provider",
    exact: true,
  });
  await expect(wizard).toBeVisible();
  await wizard
    .getByRole("group", { name: "Provider", exact: true })
    .getByRole("button", { name: /Google/ })
    .click();
  await wizard.getByRole("button", { name: "Next", exact: true }).click();

  await wizard.getByLabel("Label", { exact: true }).fill("Ultra ACP");
  await wizard
    .getByRole("group", { name: "Accent color", exact: true })
    .getByRole("button", { name: "#33a9b8", exact: true })
    .click();
  await wizard.getByRole("button", { name: "Next", exact: true }).click();

  await expect(wizard.locator(".cli-status-card")).toContainText("v1.5.13");
  await expect(wizard.locator(".cli-status-card")).toContainText(
    "Google AI Ultra",
  );
  await wizard.getByLabel("Binary path", { exact: true }).fill("/opt/ag/acp");
  await wizard
    .getByLabel("Config directory", { exact: true })
    .fill("~/.config/ag-ultra");
  await wizard
    .getByRole("button", { name: "Add instance", exact: true })
    .click();

  await expect
    .poll(() => postedActions.find((a) => a.action === "cli-connect"))
    .toEqual({
      action: "cli-connect",
      provider: "google",
      binary: "antigravity",
      name: "Ultra ACP",
      binaryPath: "/opt/ag/acp",
      configDir: "~/.config/ag-ultra",
      accentColor: "#33a9b8",
    });

  await expect(
    settingsDialog.locator(".settings-providers-list"),
  ).toContainText("Ultra ACP");
  await expect(
    settingsDialog.locator(".settings-providers-detail"),
  ).toContainText("/opt/ag/acp");

  const inlineSwitch = settingsDialog
    .locator(".settings-provider-row")
    .getByRole("checkbox", { name: "Enabled Ultra ACP", exact: true });
  await expect(inlineSwitch).toBeChecked();
  await inlineSwitch.uncheck();
  await expect
    .poll(() => postedActions.find((a) => a.action === "set-enabled"))
    .toEqual({ action: "set-enabled", ref: "acct-wiz-1", disabled: true });
  await expect(
    settingsDialog.locator(".settings-providers-detail"),
  ).toContainText("Disabled");
});

test("Add provider wizard Step 3 renders Codex shadowHome and launchArgs and shows them in Settings detail", async ({
  page,
  isMobile,
}) => {
  await page.goto(url + "/#overview");
  await openOwnerSetup(
    page,
    JSON.parse(await readFile(join(dir, "claim-code.json"), "utf8")).code,
  );
  await page.getByLabel("Create owner password").fill(fixturePassword);
  await page
    .getByRole("button", { name: "Claim workspace", exact: true })
    .click();
  await expect(
    page.getByRole("button", { name: "Sign out", exact: true }),
  ).toBeVisible();

  const postedActions: Record<string, any>[] = [];
  let savedAccount: Record<string, any> | null = null;
  const baseConnection = await privateCLI(["ai-connection"]);
  const hostClis = [
    {
      provider: "openai",
      binary: "codex",
      label: "Codex CLI",
      transport: "cli",
      version: "0.171.0",
      binaryPath: "/usr/local/bin/codex",
      installed: true,
      authenticated: true,
      account: "ChatGPT Pro",
      supportsDevice: true,
      loginCommand: "codex login --device-auth",
      installHint: "npm i -g @openai/codex",
      models: ["gpt-5.4", "gpt-5.4-mini"],
    },
    {
      provider: "anthropic",
      binary: "claude",
      label: "Claude Code CLI",
      transport: "cli",
      version: "2.1.329",
      binaryPath: "/usr/local/bin/claude",
      installed: true,
      authenticated: true,
      account: "Claude Max",
      supportsDevice: false,
      loginCommand: "claude auth login",
      installHint: "npm i -g @anthropic-ai/claude-code",
      models: ["claude-sonnet-4-6"],
    },
  ];
  const rootPayload = () => ({
    ...baseConnection,
    ...(savedAccount ?? {}),
    osVaultAvailable: true,
    signInAvailable: true,
    liveCallsEnabled: true,
    hostClis,
    connections: savedAccount ? [savedAccount] : [],
  });

  await page.route("**/api/v1/ai/connection", async (route) => {
    if (route.request().method() === "GET") {
      await route.fulfill({ json: rootPayload() });
      return;
    }
    const body = route.request().postDataJSON() as Record<string, any>;
    postedActions.push(body);
    if (body.action === "cli-connect") {
      savedAccount = {
        ...baseConnection,
        ref: "acct-codex-1",
        name: body.name || "Codex CLI",
        provider: body.provider || "openai",
        authMethod: "cli",
        credentialMode: "cli",
        binary: body.binary || "codex",
        binaryPath: body.binaryPath || "",
        configDir: body.configDir || "",
        shadowHome: body.shadowHome || "",
        launchArgs: body.launchArgs || "",
        accentColor: body.accentColor || "",
        cliVersion: "0.171.0",
        disabled: false,
        osVaultAvailable: true,
        osProtected: true,
        locked: false,
        testOnly: false,
        liveCallsEnabled: true,
        model: "gpt-5.4",
      };
    }
    await route.fulfill({ json: rootPayload() });
  });

  await page.getByRole("button", { name: "Settings", exact: true }).click();

  const settingsDialog = page.getByRole("dialog", { name: /Settings \// });
  await settingsDialog
    .locator(".settings-modal-tabs")
    .getByRole("button", { name: "AI Providers", exact: true })
    .click();
  await settingsDialog
    .getByRole("button", { name: "Add provider", exact: true })
    .click();

  const wizard = page.getByRole("dialog", {
    name: "Add provider",
    exact: true,
  });
  await expect(wizard).toBeVisible();

  // Verify non-Codex CLI shows Launch arguments but hides Shadow home path.
  await wizard
    .getByRole("group", { name: "Provider", exact: true })
    .getByRole("button", { name: /Anthropic/ })
    .click();
  await wizard.getByRole("button", { name: "Next", exact: true }).click();
  await wizard.getByRole("button", { name: "Next", exact: true }).click();
  await expect(
    wizard.getByLabel("Launch arguments", { exact: true }),
  ).toBeVisible();
  await expect(
    wizard.getByLabel("Shadow home path", { exact: true }),
  ).toHaveCount(0);

  // Switch back to Codex and configure Shadow home path + Launch arguments.
  await wizard.getByRole("button", { name: "Back", exact: true }).click();
  await wizard.getByRole("button", { name: "Back", exact: true }).click();
  await wizard
    .getByRole("group", { name: "Provider", exact: true })
    .getByRole("button", { name: /OpenAI/ })
    .click();
  await wizard
    .getByRole("button", { name: "Configure manually", exact: true })
    .click();
  await wizard.getByLabel("Label", { exact: true }).fill("Codex Work");
  await wizard.getByRole("button", { name: "Next", exact: true }).click();

  await wizard.getByLabel("Config directory", { exact: true }).fill("~/.codex");
  await wizard
    .getByLabel("Shadow home path", { exact: true })
    .fill("~/.codex-fased/work");
  await wizard
    .getByLabel("Launch arguments", { exact: true })
    .fill("--enable web_search_request");
  await wizard
    .getByRole("button", { name: "Add instance", exact: true })
    .click();

  await expect
    .poll(() => postedActions.find((a) => a.action === "cli-connect"))
    .toEqual({
      action: "cli-connect",
      provider: "openai",
      binary: "codex",
      name: "Codex Work",
      configDir: "~/.codex",
      shadowHome: "~/.codex-fased/work",
      launchArgs: "--enable web_search_request",
    });

  const detail = settingsDialog.locator(".settings-providers-detail");
  await expect(detail).toContainText("~/.codex-fased/work");
  await expect(detail).toContainText("--enable web_search_request");
});

test("AddProviderWizard sends remote:true and accentColor on Remote OAuth sign-in-start", async ({
  page,
  isMobile,
}) => {
  await page.route("**/api/v1/health", async (route) => {
    const response = await route.fetch();
    const body = await response.json();
    body.connection = { location: "remote", transport: "loopback" };
    await route.fulfill({ response, json: body });
  });
  await page.goto(url + "/#overview");
  await openOwnerSetup(
    page,
    JSON.parse(await readFile(join(dir, "claim-code.json"), "utf8")).code,
  );
  await page.getByLabel("Create owner password").fill(fixturePassword);
  await page
    .getByRole("button", { name: "Claim workspace", exact: true })
    .click();
  await expect(
    page.getByRole("button", { name: "Sign out", exact: true }),
  ).toBeVisible();

  const postedActions: Record<string, any>[] = [];
  const baseConnection = await privateCLI(["ai-connection"]);
  await page.route("**/api/v1/ai/connection", async (route) => {
    if (route.request().method() === "GET") {
      await route.fulfill({
        json: {
          ...baseConnection,
          osVaultAvailable: true,
          signInAvailable: true,
          liveCallsEnabled: true,
          hostClis: [],
          connections: [],
        },
      });
      return;
    }
    const body = route.request().postDataJSON() as Record<string, any>;
    postedActions.push(body);
    await route.fulfill({
      json: {
        ...baseConnection,
        osVaultAvailable: true,
        signInAvailable: true,
        liveCallsEnabled: true,
        hostClis: [],
        connections: [],
        signIn: {
          id: "si-wizard-remote-1",
          provider: body.provider || "openai",
          state: "waiting",
          url: "https://auth.openai.com/api/accounts/authorize?state=wiz-remote-1",
          expiresAt: Math.floor(Date.now() / 1000) + 600,
          remote: !!body.remote,
        },
      },
    });
  });

  await page.getByRole("button", { name: "Settings", exact: true }).click();

  const settingsDialog = page.getByRole("dialog", { name: /Settings \// });
  await settingsDialog
    .locator(".settings-modal-tabs")
    .getByRole("button", { name: "AI Providers", exact: true })
    .click();
  await settingsDialog
    .getByRole("button", { name: "Add provider", exact: true })
    .click();

  const wizard = page.getByRole("dialog", {
    name: "Add provider",
    exact: true,
  });
  await expect(wizard).toBeVisible();
  await wizard
    .getByRole("group", { name: "Provider", exact: true })
    .getByRole("button", { name: /OpenAI/ })
    .click();
  await wizard
    .getByRole("button", { name: "Configure manually", exact: true })
    .click();

  await wizard.getByLabel("Label", { exact: true }).fill("Remote ChatGPT");
  await wizard
    .getByRole("group", { name: "Accent color", exact: true })
    .getByRole("button", { name: "#33a9b8", exact: true })
    .click();
  await wizard.getByRole("button", { name: "Next", exact: true }).click();

  await wizard
    .getByRole("button", { name: "Continue with ChatGPT", exact: true })
    .click();

  await expect
    .poll(() => postedActions.find((a) => a.action === "sign-in-start"))
    .toEqual({
      action: "sign-in-start",
      provider: "openai",
      remote: true,
      name: "Remote ChatGPT",
      accentColor: "#33a9b8",
    });
});

test("CLI auto-install button posts cli-install and connected CLI account renders MCP Tools badge", async ({
  page,
}) => {
  await page.goto(url + "/#overview");
  const claim = JSON.parse(
    await readFile(join(dir, "claim-code.json"), "utf8"),
  );
  await openOwnerSetup(page, claim.code);
  await page.getByLabel("Create owner password").fill(fixturePassword);
  await page
    .getByRole("button", { name: "Claim workspace", exact: true })
    .click();
  await expect(
    page.getByRole("heading", { name: "Dashboard", exact: true }),
  ).toBeVisible();
  const token = await page.evaluate(() =>
    sessionStorage.getItem("fased.core.session.v1"),
  );
  const baseConnection = await (
    await page.request.get(url + "/api/v1/ai/connection", {
      headers: { Authorization: `Bearer ${token}` },
    })
  ).json();

  let installed = false;
  let connectedCLI = false;
  const postedActions: Record<string, unknown>[] = [];
  const claudeCLI = () => ({
    provider: "anthropic",
    binary: "claude",
    label: "Claude Code",
    transport: "cli",
    installed,
    authenticated: installed,
    canAutoInstall: !installed,
    supportsDevice: false,
    loginCommand: "claude auth login",
    installHint: "npm install -g @anthropic-ai/claude-code",
    version: installed ? "2.1.329" : undefined,
    account: installed ? "owner@example.com" : undefined,
    models: ["claude-sonnet-4-6"],
  });
  const cliAccount = () => ({
    ...baseConnection,
    ref: "acct-cli-1",
    name: "Claude Code",
    provider: "anthropic",
    authMethod: "cli",
    credentialMode: "cli",
    binary: "claude",
    cliVersion: "2.1.329",
    mcpBridgeEnabled: true,
    osVaultAvailable: true,
    osProtected: true,
    locked: false,
    liveCallsEnabled: true,
    model: "claude-sonnet-4-6",
    catalog: {
      ...baseConnection.catalog,
      state: "ready",
      models: [
        {
          id: "claude-sonnet-4-6",
          name: "Claude Sonnet 4.6",
          provider: "anthropic",
          method: "cli",
          connectionRef: "acct-cli-1",
          recommended: true,
          selectable: true,
          availability: "ready",
        },
      ],
    },
  });
  const rootPayload = () => ({
    ...baseConnection,
    ...(connectedCLI ? cliAccount() : {}),
    osVaultAvailable: true,
    liveCallsEnabled: true,
    hostClis: [claudeCLI()],
    connections: connectedCLI ? [cliAccount()] : [],
  });

  await page.route("**/api/v1/ai/connection", async (route) => {
    if (route.request().method() === "GET") {
      await route.fulfill({ json: rootPayload() });
      return;
    }
    const body = route.request().postDataJSON() as Record<string, any>;
    postedActions.push(body);
    if (body.action === "cli-install") {
      installed = true;
    } else if (body.action === "cli-connect") {
      connectedCLI = true;
    }
    await route.fulfill({ json: rootPayload() });
  });

  await openProviders(page);
  const editor = page.getByRole("region", { name: "Providers", exact: true });
  await editor
    .locator('[data-provider="anthropic"] > .provider-brand-button')
    .click();
  await editor.getByRole("button", { name: "CLI", exact: true }).click();
  const installBtn = editor.getByTestId("cli-install-btn");
  await expect(installBtn).toBeVisible();
  await installBtn.click();
  await expect
    .poll(() => postedActions.some((a) => a.action === "cli-install"))
    .toBe(true);
  await expect(editor.getByTestId("cli-install-btn")).toHaveCount(0);
  await editor
    .getByRole("button", { name: "Connect CLI", exact: true })
    .click();
  await expect(editor.getByTestId("cli-mcp-badge")).toContainText("MCP Tools");
});
