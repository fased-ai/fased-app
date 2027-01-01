// The reload marker has no credentials. A cookie may be retried only for
// the same public session on the same Core. Never persist a signed-out bearer.
const key = "fased.pending-session-end.v1";
export const pendingMessage =
  "Workspace locked. Server revocation pending. Reconnect to retry.";
export const unconfirmedMessage =
  "Server revocation unconfirmed. Review active sessions after signing in.";
export type SessionEnd = {
  action: "lock" | "logout";
  instance: string;
  session: string;
  bearer?: string;
  csrf?: string;
};

export function saveEnd(end: SessionEnd | null) {
  try {
    if (!end) sessionStorage.removeItem(key);
    else {
      const { action, instance, session } = end;
      sessionStorage.setItem(
        key,
        JSON.stringify({
          action,
          instance,
          session: end.bearer ? "" : session,
        }),
      );
    }
  } catch {
    /* Keep the retry in memory if tab storage is unavailable. */
  }
}

export function loadEnd(): SessionEnd | null {
  try {
    const { action, instance, session } = JSON.parse(
      sessionStorage.getItem(key) || "{}",
    );
    if (
      (action === "lock" || action === "logout") &&
      typeof instance === "string" &&
      instance &&
      typeof session === "string"
    )
      return { action, instance, session };
  } catch {
    /* No usable marker. */
  }
  return null;
}

export async function confirmEnd(end: SessionEnd) {
  const headers = new Headers({ "X-Fased-Instance": end.instance });
  if (end.bearer) headers.set("Authorization", "Bearer " + end.bearer);
  const init = {
    headers,
    cache: "no-store",
    credentials: "same-origin",
    redirect: "error",
    signal: AbortSignal.timeout(10000),
  } as const;
  async function state() {
    const response = await fetch("/api/v1/auth/state", init);
    if (!response.ok) throw new Error(pendingMessage);
    const result = await response.json();
    if (typeof result?.authenticated !== "boolean")
      throw new Error(pendingMessage);
    return result;
  }
  let proof = end.csrf;
  if (!proof) {
    if (!end.session) return false;
    const current = await state();
    if (!current.authenticated || current.sessionId !== end.session)
      return false;
    proof = current.csrfToken;
  }
  if (!proof) throw new Error(pendingMessage);
  headers.set("Content-Type", "application/json");
  headers.set("X-CSRF-Token", proof);
  const response = await fetch("/api/v1/auth/" + end.action, {
    ...init,
    method: "POST",
    body: "{}",
  });
  if (response.status === 401 || response.status === 403) {
    const current = await state();
    if (
      !current.authenticated ||
      (end.session && current.sessionId && current.sessionId !== end.session)
    )
      return false;
  }
  if (!response.ok || (await response.json())?.authenticated !== false)
    throw new Error(pendingMessage);
  return true;
}
