import { describe, expect, it } from "vitest";
import {
  defaultPasskeyLabel,
  isLoopbackIPHost,
  localhostPasskeyURL,
  shouldOfferPasskeyOnboarding,
} from "./passkey-onboarding";

describe("passkey-onboarding helpers", () => {
  it("detects loopback IP hosts and builds localhost URL preserving port and hash", () => {
    expect(isLoopbackIPHost("127.0.0.1")).toBe(true);
    expect(isLoopbackIPHost("::1")).toBe(true);
    expect(isLoopbackIPHost("[::1]")).toBe(true);
    expect(isLoopbackIPHost("localhost")).toBe(false);
    expect(isLoopbackIPHost("app.example.com")).toBe(false);

    expect(
      localhostPasskeyURL({
        protocol: "http:",
        hostname: "127.0.0.1",
        port: "7332",
        pathname: "/",
        search: "",
        hash: "#wallets/overview",
      }),
    ).toBe("http://localhost:7332/#wallets/overview");

    expect(
      localhostPasskeyURL({
        protocol: "http:",
        hostname: "localhost",
        port: "7332",
        pathname: "/",
        search: "",
        hash: "#mine",
      }),
    ).toBeNull();

    expect(
      localhostPasskeyURL({
        protocol: "https:",
        hostname: "fased.example.ts.net",
        port: "",
        pathname: "/",
        search: "",
        hash: "",
      }),
    ).toBeNull();
  });

  it("derives readable platform passkey labels", () => {
    const fixed = new Date("2026-11-30T12:00:00Z");
    expect(
      defaultPasskeyLabel(
        "Mozilla/5.0 (Macintosh; Intel Mac OS X 15_0)",
        fixed,
      ),
    ).toBe("Mac Passkey (2026-11-30)");
    expect(
      defaultPasskeyLabel("Mozilla/5.0 (Windows NT 10.0; Win64)", fixed),
    ).toBe("Windows Hello (2026-11-30)");
    expect(defaultPasskeyLabel("Mozilla/5.0 (X11; Linux x86_64)", fixed)).toBe(
      "Linux Passkey (2026-11-30)",
    );
  });

  it("offers first-run passkey onboarding only when WebAuthn is available, no passkey exists, and not dismissed", () => {
    expect(
      shouldOfferPasskeyOnboarding({
        webAuthnAvailable: true,
        passkeyCount: 0,
        dismissed: false,
      }),
    ).toBe(true);

    expect(
      shouldOfferPasskeyOnboarding({
        webAuthnAvailable: false,
        passkeyCount: 0,
        dismissed: false,
      }),
    ).toBe(false);

    expect(
      shouldOfferPasskeyOnboarding({
        webAuthnAvailable: true,
        passkeyCount: 1,
        dismissed: false,
      }),
    ).toBe(false);

    expect(
      shouldOfferPasskeyOnboarding({
        webAuthnAvailable: true,
        passkeyCount: 0,
        dismissed: true,
      }),
    ).toBe(false);
  });
});
