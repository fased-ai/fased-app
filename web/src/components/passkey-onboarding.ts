const DISMISSED_PREFIX = "fased:passkey-onboarding-dismissed:";

export function isLoopbackIPHost(hostname: string): boolean {
  const host = (hostname || "").trim().toLowerCase();
  return host === "127.0.0.1" || host === "::1" || host === "[::1]";
}

export function localhostPasskeyURL(
  loc: Pick<
    Location,
    "protocol" | "hostname" | "port" | "pathname" | "search" | "hash"
  >,
): string | null {
  if (loc.protocol !== "http:" || !isLoopbackIPHost(loc.hostname)) {
    return null;
  }
  const port = loc.port ? `:${loc.port}` : "";
  return `http://localhost${port}${loc.pathname || "/"}${loc.search || ""}${loc.hash || ""}`;
}

export function defaultPasskeyLabel(
  userAgent = typeof navigator !== "undefined" ? navigator.userAgent : "",
  date = new Date(),
): string {
  const ua = userAgent || "";
  const day = date.toISOString().slice(0, 10);
  if (/iphone|ipad/i.test(ua)) return `iOS Passkey (${day})`;
  if (/android/i.test(ua)) return `Android Passkey (${day})`;
  if (/macintosh|mac os x/i.test(ua)) return `Mac Passkey (${day})`;
  if (/windows/i.test(ua)) return `Windows Hello (${day})`;
  if (/linux/i.test(ua)) return `Linux Passkey (${day})`;
  return `Passkey (${day})`;
}

export function passkeyOnboardingDismissedKey(instanceId: string): string {
  return `${DISMISSED_PREFIX}${instanceId || "default"}`;
}

export function isPasskeyOnboardingDismissed(instanceId: string): boolean {
  try {
    return (
      localStorage.getItem(passkeyOnboardingDismissedKey(instanceId)) === "1"
    );
  } catch {
    return false;
  }
}

export function markPasskeyOnboardingDismissed(instanceId: string): void {
  try {
    localStorage.setItem(passkeyOnboardingDismissedKey(instanceId), "1");
  } catch {
    // ignore storage errors
  }
}

export function shouldOfferPasskeyOnboarding(opts: {
  webAuthnAvailable: boolean;
  passkeyCount: number;
  dismissed: boolean;
}): boolean {
  return opts.webAuthnAvailable && opts.passkeyCount === 0 && !opts.dismissed;
}
