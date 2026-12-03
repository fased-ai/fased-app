import assert from "node:assert/strict";
import type { Page } from "@playwright/test";

const sessionKey = "fased.core.session.v1";

export async function installedConversationAccount(
  request: (route: string, method?: string, body?: unknown) => Promise<any>,
  passphrase: string,
  defaultRef: string,
) {
  const name = "Installed conversation account";
  const prior =
    (await request("ai/connection")).connections?.filter(
      (c: any) => c.name === name,
    ) ?? [];
  assert.ok(prior.length <= 1, "ambiguous conversation fixture account");
  const account =
    prior[0] ??
    (await request("ai/connection", "POST", {
      action: "add",
      provider: "openai",
      credentialMode: "test",
      name,
      key: "fased-test-installed-conversation-key",
      passphrase,
    }));
  assert.equal(account.provider, "openai");
  assert.ok(typeof account.ref === "string" && account.ref.length > 0);
  assert.notEqual(account.ref, defaultRef);
  assert.equal(account.locked, false);
  assert.equal(account.testOnly, true);
  assert.equal(account.liveCallsEnabled, false);
  return account;
}

export async function browserRequest(
  page: Page,
  route: string,
  method = "GET",
  body?: unknown,
) {
  return page.evaluate(
    async ({ route, method, body, sessionKey }) => {
      const token = sessionStorage.getItem(sessionKey);
      const headers: Record<string, string> = {};
      if (token) headers.Authorization = `Bearer ${token}`;
      if (method !== "GET") {
        const state = await (
          await fetch("/api/v1/auth/state", {
            headers,
            credentials: "same-origin",
          })
        ).json();
        if (!state.authenticated || !state.csrfToken)
          throw Error("authenticated staged mutation required");
        headers["Content-Type"] = "application/json";
        headers["X-CSRF-Token"] = state.csrfToken;
      }
      const response = await fetch("/api/v1/" + route, {
        method,
        headers,
        credentials: "same-origin",
        body: body === undefined ? undefined : JSON.stringify(body),
      });
      if (!response.ok)
        throw Error(`staged request failed: HTTP ${response.status}`);
      return response.json();
    },
    { route, method, body, sessionKey },
  );
}

export async function prepareNamedConversation(
  page: Page,
  {
    name,
    draft,
    ref,
    model,
  }: { name: string; draft: string; ref: string; model: string },
) {
  const form = page.locator(".chat-message-form");
  await form.getByLabel("Message", { exact: true }).fill(draft);
  await form.getByLabel("Reply model", { exact: true }).click();
  await form.getByLabel("Provider", { exact: true }).selectOption(ref);
  await form.getByLabel("Model", { exact: true }).selectOption(model);
  const conversations = page.getByRole("button", {
    name: "Conversations",
    exact: true,
  });
  if (
    (await conversations.isVisible()) &&
    (await conversations.getAttribute("aria-expanded")) !== "true"
  )
    await conversations.click();
  await page
    .getByLabel("Search conversations", { exact: true })
    .fill("unmatched search");
  await page
    .locator(".rail-heading")
    .getByRole("button", { name: "New conversation", exact: true })
    .click();
  await page.getByLabel("Conversation name", { exact: true }).fill(name);
}

export async function finishNamedConversation(
  page: Page,
  expect: any,
  {
    name,
    draft,
    ref,
    model,
  }: { name: string; draft: string; ref: string; model: string },
) {
  await page
    .getByRole("button", { name: "Create conversation", exact: true })
    .click();
  await expect(page.getByRole("heading", { name, exact: true })).toBeVisible();
  await expect(page.getByLabel("Message", { exact: true })).toHaveValue(draft);
  const menu = page.locator(".chat-composer-toolbar .reply-model-menu");
  if ((await menu.getAttribute("open")) === null)
    await menu.locator("summary").click();
  await expect(menu.getByLabel("Provider", { exact: true })).toHaveValue(ref);
  await expect(menu.getByLabel("Model", { exact: true })).toHaveValue(model);
}

export async function openExactNoticeResult(
  page: Page,
  expect: any,
  {
    index,
    runId,
    otherRunId,
    noticeText,
    isMobile = false,
  }: {
    index: number;
    runId: string;
    otherRunId: string;
    noticeText?: string;
    isMobile?: boolean;
  },
) {
  if (isMobile) {
    const more = page.getByRole("button", { name: "Menu", exact: true });
    if ((await more.getAttribute("aria-expanded")) !== "true")
      await more.click();
  }
  await page.getByRole("button", { name: /^Notifications,/ }).click();
  const inbox = page.getByRole("dialog", {
    name: "Notification inbox",
    exact: true,
  });
  let notices = inbox.locator(".notice-list article");
  if (noticeText) notices = notices.filter({ hasText: noticeText });
  await notices
    .nth(index)
    .getByRole("button", { name: "Result", exact: true })
    .click();
  const results = page.getByRole("region", {
    name: "Run results",
    exact: true,
  });
  await expect(
    results.getByRole("article", { name: "Run " + runId, exact: true }),
  ).toBeVisible();
  await expect(
    results.getByRole("article", { name: "Run " + otherRunId, exact: true }),
  ).toHaveCount(0);
}
