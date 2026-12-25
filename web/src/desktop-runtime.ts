import { useEffect, useState } from "react";
import { remoteInstanceOrigin } from "./connection";

type WailsRuntimeWindow = Window & {
  runtime?: {
    BrowserOpenURL?: (url: string) => void;
  };
};

export function isSafeExternalWebURL(
  href: string,
  currentHref: string,
): string | null {
  const trimmed = href.trim();
  if (!trimmed) return null;
  let parsed: URL;
  let current: URL;
  try {
    current = new URL(currentHref);
    parsed = new URL(trimmed, current);
  } catch {
    return null;
  }
  if (parsed.protocol !== "https:" && parsed.protocol !== "http:") {
    return null;
  }
  if (parsed.origin === current.origin) {
    return null;
  }
  return parsed.toString();
}

export type EditableTargetLike = {
  tagName?: string;
  isContentEditable?: boolean;
  closest?: (selector: string) => unknown;
};

export function isEditableTarget(
  target: EventTarget | EditableTargetLike | null,
): boolean {
  if (!target || typeof target !== "object") return false;
  const el = target as EditableTargetLike;
  const tag = (el.tagName || "").toUpperCase();
  if (tag === "INPUT" || tag === "TEXTAREA") return true;
  if (el.isContentEditable) return true;
  if (typeof el.closest === "function") {
    return Boolean(
      el.closest(
        'input, textarea, [contenteditable="true"], [contenteditable=""]',
      ),
    );
  }
  return false;
}

export function shouldAllowNativeContextMenu(
  target: EventTarget | EditableTargetLike | null,
  selectionText: string,
): boolean {
  return isEditableTarget(target) || selectionText.trim().length > 0;
}

export function isDesktopAppRuntime(): boolean {
  return (
    typeof window !== "undefined" &&
    typeof (window as WailsRuntimeWindow).runtime?.BrowserOpenURL === "function"
  );
}

export function openExternalBrowserURL(url: string): boolean {
  if (typeof window === "undefined") return false;
  const trimmed = url.trim();
  if (!trimmed) return false;
  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    return false;
  }
  if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
    return false;
  }
  const openExternal = (window as WailsRuntimeWindow).runtime?.BrowserOpenURL;
  if (typeof openExternal === "function") {
    openExternal(parsed.toString());
    return true;
  }
  if (typeof window.open === "function") {
    window.open(parsed.toString(), "_blank", "noopener,noreferrer");
    return true;
  }
  return false;
}

export async function resolveDesktopBrowserOrigin(): Promise<string> {
  if (typeof window === "undefined") return "";
  if (!isDesktopAppRuntime())
    return resolveMcpDisplayOrigin(window.location.href);
  try {
    const res = await fetch("/api/v1/installation/browser-url", {
      cache: "no-store",
      redirect: "error",
    });
    if (!res.ok) return "";
    const data = await res.json();
    const raw = typeof data.url === "string" ? data.url : "";
    if (!/^https?:\/\/[^/?#\\\s]+\/?$/.test(raw)) return "";
    return resolveMcpDisplayOrigin(raw);
  } catch {
    return "";
  }
}

export function resolveMcpDisplayOrigin(locationHref: string): string {
  try {
    const parsed = new URL(locationHref);
    if (parsed.username || parsed.password) return "";
    if (parsed.protocol === "https:")
      return remoteInstanceOrigin(parsed.origin);
    if (
      parsed.protocol === "http:" &&
      ["127.0.0.1", "localhost", "[::1]"].includes(parsed.hostname) &&
      Number(parsed.port) >= 1024
    )
      return parsed.origin;
  } catch {
    // An unavailable instance has no usable endpoint.
  }
  return "";
}

export function useBrowserOrigin(active: boolean) {
  const [origin, setOrigin] = useState("");
  useEffect(() => {
    let current = true;
    if (active)
      void resolveDesktopBrowserOrigin().then((value) => {
        if (current) setOrigin(value);
      });
    else setOrigin("");
    return () => {
      current = false;
    };
  }, [active]);
  return active ? origin : "";
}

let desktopRuntimeInitialized = false;

export function initDesktopRuntime(): void {
  if (desktopRuntimeInitialized || typeof window === "undefined") return;
  const openExternal = (window as WailsRuntimeWindow).runtime?.BrowserOpenURL;
  if (typeof openExternal !== "function") return;
  desktopRuntimeInitialized = true;

  document.addEventListener(
    "click",
    (event) => {
      if (event.defaultPrevented || event.button !== 0) return;
      const target = event.target as Element | null;
      const anchor = target?.closest?.("a[href]") as HTMLAnchorElement | null;
      if (!anchor) return;
      const href = anchor.getAttribute("href") || "";
      const externalURL = isSafeExternalWebURL(href, window.location.href);
      if (!externalURL) return;
      if (anchor.target === "_blank" || externalURL) {
        event.preventDefault();
        openExternal(externalURL);
      }
    },
    true,
  );

  document.addEventListener("contextmenu", (event) => {
    const selectionText = window.getSelection?.()?.toString() ?? "";
    if (!shouldAllowNativeContextMenu(event.target, selectionText)) {
      event.preventDefault();
    }
  });
}
