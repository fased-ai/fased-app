import { afterEach, expect, it, vi } from "vitest";
import { confirmEnd, loadEnd, saveEnd, pendingMessage } from "./session-end";

const end = {
  action: "logout",
  instance: "core-a",
  session: "public-a",
  csrf: "csrf-a",
  bearer: "token-a",
} as const;

afterEach(() => {
  vi.unstubAllGlobals();
});

it("keeps the credential for the original request out of the reload marker", async () => {
  let value: string | null = null;
  vi.stubGlobal("sessionStorage", {
    setItem: (_: string, v: string) => {
      value = v;
    },
    getItem: () => value,
    removeItem: () => {
      value = null;
    },
  });
  saveEnd(end);
  expect(loadEnd()).toEqual({
    action: "logout",
    instance: "core-a",
    session: "",
  });
  await expect(confirmEnd(loadEnd()!)).resolves.toBe(false);
  saveEnd({ ...end, bearer: "" });
  const marker = loadEnd();
  expect(marker).toEqual({
    action: "logout",
    instance: "core-a",
    session: "public-a",
  });
  const send = vi.fn().mockResolvedValueOnce(
    Response.json({
      authenticated: true,
      sessionId: "replacement",
      csrfToken: "other",
    }),
  );
  vi.stubGlobal("fetch", send);
  expect(await confirmEnd(marker!)).toBe(false);
  expect(send).toHaveBeenCalledOnce();
  expect(send.mock.calls[0][0]).toBe("/api/v1/auth/state");
  saveEnd(null);
  expect(loadEnd()).toBeNull();
});

it("retries a cookie lock only for the original session and Core", async () => {
  const send = vi
    .fn()
    .mockResolvedValueOnce(
      Response.json({
        authenticated: true,
        sessionId: end.session,
        csrfToken: "fresh",
      }),
    )
    .mockResolvedValueOnce(
      Response.json({ authenticated: false, locked: true }),
    );
  vi.stubGlobal("fetch", send);
  expect(
    await confirmEnd({
      action: "lock",
      session: end.session,
      instance: end.instance,
    }),
  ).toBe(true);
  const [path, init] = send.mock.calls[1];
  expect(path).toBe("/api/v1/auth/lock");
  expect(init.headers.get("X-Fased-Instance")).toBe(end.instance);
  expect(init.headers.get("X-CSRF-Token")).toBe("fresh");
  expect(init.headers.has("Authorization")).toBe(false);
});

it("does not confirm a failed or malformed bearer logout", async () => {
  const send = vi
    .fn()
    .mockResolvedValueOnce(Response.json({}, { status: 500 }))
    .mockResolvedValueOnce(Response.json({}))
    .mockResolvedValueOnce(Response.json({ authenticated: false }));
  vi.stubGlobal("fetch", send);
  await expect(confirmEnd(end)).rejects.toThrow(pendingMessage);
  await expect(confirmEnd(end)).rejects.toThrow(pendingMessage);
  expect(await confirmEnd(end)).toBe(true);
  expect(send.mock.calls[2][1].headers.get("Authorization")).toBe(
    "Bearer token-a",
  );
});
