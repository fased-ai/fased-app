export function instanceOrigin(value: string): string {
  const input = value.trim();
  if (
    input.length > 2048 ||
    !/^https?:\/\/[^/?#]+\/?$/.test(input) ||
    !/^https?:\/\//.test(input) ||
    /[\\\u0000-\u001f\u007f]/.test(input)
  )
    throw new Error("Enter an HTTPS instance address.");
  let url: URL;
  try {
    url = new URL(input);
  } catch {
    throw new Error("Enter an HTTPS instance address.");
  }
  const host = url.hostname.toLowerCase();
  const explicitPort = input.match(/:(\d+)\/?$/)?.[1] ?? "";
  if (
    url.protocol !== "https:" ||
    !/^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]*[a-z0-9])?)*\.ts\.net$/.test(
      host,
    ) ||
    (explicitPort !== "" && explicitPort !== url.port) ||
    (url.port !== "" && Number(url.port) < 1024)
  )
    throw new Error("Remote requires its Tailscale HTTPS address.");
  if (
    url.username ||
    url.password ||
    url.pathname !== "/" ||
    input.includes("?") ||
    input.includes("#")
  )
    throw new Error(
      "Use an instance origin without credentials, path, query or fragment.",
    );
  if (
    (url.port && (Number(url.port) < 1024 || Number(url.port) > 65535)) ||
    /:\/?$/.test(input)
  )
    throw new Error("Invalid instance port.");
  return url.origin;
}

export function remoteInstanceOrigin(value: string): string {
  const input = value.trim();
  if (
    input.length > 2048 ||
    !/^https?:\/\/[^/?#]+\/?$/.test(input) ||
    !/^https?:\/\//.test(input) ||
    /[\\\u0000-\u001f\u007f]/.test(input)
  )
    throw new Error("Enter an HTTPS instance address.");
  let url: URL;
  try {
    url = new URL(input);
  } catch {
    throw new Error("Enter an HTTPS instance address.");
  }
  const host = url.hostname.toLowerCase();
  const explicitPort = input.match(/:(\d+)\/?$/)?.[1] ?? "";
  if (
    url.protocol !== "https:" ||
    !/^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+$/.test(
      host,
    ) ||
    /^\d+$/.test(host.split(".").pop() ?? "") ||
    host.endsWith(".localhost") ||
    host.endsWith(".local") ||
    (explicitPort !== "" && explicitPort !== url.port) ||
    (url.port !== "" && Number(url.port) < 1024)
  )
    throw new Error(
      "Remote requires an HTTPS address (Tailscale HTTPS, Cloudflare Tunnel, or your own HTTPS domain).",
    );
  if (
    url.username ||
    url.password ||
    url.pathname !== "/" ||
    input.includes("?") ||
    input.includes("#")
  )
    throw new Error(
      "Use an instance origin without credentials, path, query or fragment.",
    );
  if (
    (url.port && (Number(url.port) < 1024 || Number(url.port) > 65535)) ||
    /:\/?$/.test(input)
  )
    throw new Error("Invalid instance port.");
  return url.origin;
}

// Match auth.CheckPassword on creation only. Never normalize the stored secret.
export function ownerPasswordError(value: string, minimum: 6 | 8): string {
  if (
    /[\uD800-\uDFFF]/u.test(value) ||
    new TextEncoder().encode(value).length > 1024
  )
    return "Use a valid password of at most 1024 bytes.";
  if (
    Array.from(value.replace(/^\p{White_Space}+|\p{White_Space}+$/gu, ""))
      .length < minimum
  )
    return minimum === 8
      ? "Use at least 8 characters."
      : "Use at least 6 characters.";
  return "";
}
