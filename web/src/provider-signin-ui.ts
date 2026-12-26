import type { Connection, HostCLIStatus } from "./ai-connection";

export function accountLabel(account: Connection) {
  const name = account.name ?? "";
  if (
    !name &&
    account.provider === "local" &&
    account.endpoint &&
    URL.canParse(account.endpoint)
  ) {
    const { port } = new URL(account.endpoint);
    if (port) return `Local AI · ${port}`;
  }
  if (account.binary === "antigravity" && name === "Antigravity ACP")
    return "Google";
  if (
    account.binary === "codex" &&
    /^Codex (Desktop|VPS) [0-9]+\.[0-9]+\.[0-9]+$/.test(name)
  )
    return "ChatGPT";
  return account.binary === "codex" && /^Codex CLI( [0-9]+)?$/.test(name)
    ? name.replace("Codex CLI", "ChatGPT")
    : name;
}

export function connectionMethod(account: Connection) {
  switch (account.authMethod) {
    case "oauth":
    case "sign-in":
      return account.provider === "google" ? "Google Cloud project" : "Sign in";
    case "cli":
      if (account.binary === "antigravity") return "Google account";
      return account.binary === "codex" ? "Subscription" : "Connected app";
    case "local":
      return "Server";
    default:
      return "API key";
  }
}

export function preferDeviceLogin(
  _remote: boolean,
  provider: string,
  cli?: Pick<
    HostCLIStatus,
    "binary" | "installed" | "supportsDevice" | "canAutoInstall"
  > | null,
) {
  return (
    provider === "openai" &&
    cli?.binary === "codex" &&
    (cli.installed || !!cli.canAutoInstall) &&
    cli.supportsDevice
  );
}

/**
 * Determine whether a manually pasted remote sign-in callback contains a complete
 * authorization payload ready to submit without extra user clicks.
 */
export function isCompleteSignInCallback(
  provider: string,
  raw: string,
): boolean {
  const trimmed = raw.trim();
  if (!trimmed) return false;
  if (provider === "openrouter") {
    try {
      const url = new URL(trimmed);
      return Boolean(url.searchParams.get("code")?.trim());
    } catch {
      return trimmed.length >= 8 && !/\s/.test(trimmed);
    }
  }
  try {
    const url = new URL(trimmed);
    if (url.protocol !== "http:") return false;
    if (url.hostname !== "127.0.0.1" && url.hostname !== "localhost") {
      return false;
    }
    if (url.pathname !== "/auth/callback") return false;
    return (
      Boolean(url.searchParams.get("code")?.trim()) &&
      Boolean(url.searchParams.get("state")?.trim())
    );
  } catch {
    return false;
  }
}

export function codexModelCount(view: Connection, now = Date.now() / 1000) {
  const c = view.catalog;
  if (
    view.authMethod !== "cli" ||
    view.binary !== "codex" ||
    !view.ref ||
    view.locked ||
    view.disabled ||
    view.planPaused ||
    view.testOnly ||
    !view.liveCallsEnabled ||
    c?.state !== "ready" ||
    c.source !== "codex:model/list" ||
    !c.fetchedAt ||
    !c.expiresAt ||
    now < c.fetchedAt ||
    now >= c.expiresAt
  )
    return 0;
  return c.models.filter(
    (m) =>
      m.connectionRef === view.ref &&
      m.provider === view.provider &&
      m.method === "cli" &&
      m.selectable &&
      m.availability === "available",
  ).length;
}

export function primaryAccount<T extends { ref?: string }>(
  accounts: T[],
  selected?: string,
  preferred?: string,
): T | undefined {
  return (
    accounts.find((a) => a.ref === selected) ??
    accounts.find((a) => a.ref === preferred) ??
    accounts[0]
  );
}

export function setupRuntimes(
  provider: string,
  all: HostCLIStatus[] = [],
  family = provider,
) {
  return all.filter(
    (c) =>
      (c.provider === provider || c.provider === family) &&
      c.provider !== "anthropic" &&
      (c.provider !== "google" || c.binary === "antigravity"),
  );
}

// The host owns discovery. Clients only reread the shared account view.
export function catalogCheckAt(
  accounts: Connection[],
  now: number,
  futureOnly = false,
) {
  let next = Infinity;
  for (const a of accounts) {
    if (
      !a.ref ||
      a.disabled ||
      a.locked ||
      a.planPaused ||
      a.testOnly ||
      (a.authMethod === "sign-in" && !a.planUse)
    )
      continue;
    const c = a.catalog;
    if (!c) continue;
    if (!futureOnly && (c.state === "loading" || c.state === "unverified"))
      return 0;
    if (
      c.state === "ready" &&
      c.expiresAt &&
      (!futureOnly || c.expiresAt > now)
    )
      next = Math.min(next, c.expiresAt <= now ? 0 : c.expiresAt);
  }
  return next;
}

export function catalogExpired(account: Connection, now = Date.now() / 1000) {
  const c = account.catalog;
  return (
    !!c &&
    ((!!c.expiresAt && now >= c.expiresAt) ||
      (!!c.fetchedAt && now < c.fetchedAt))
  );
}

export function chatProbeStatus(result: {
  ok: boolean;
  detail?: string;
  error?: string;
}) {
  if (result.ok && result.detail?.endsWith("ready (cloud)"))
    return "Chat verified";
  if (!result.ok && result.error?.startsWith("local only or approval expired."))
    return "Permissions → Data";
  return "Chat test failed";
}
