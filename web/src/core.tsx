import {
  confirmEnd,
  loadEnd,
  pendingMessage,
  unconfirmedMessage,
  saveEnd,
  type SessionEnd,
} from "./session-end";
import { validOwnerHandoff } from "./owner-handoff";
import { performPasskeyLogin } from "./auth-passkeys";
import { parseSSEChunkBuffer, type SSEFrame } from "./lib/sse";
import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import type { SetupSettings } from "./state";
export type CoreSetup = { revision: number; settings: SetupSettings };
export type InstanceConnection = {
  instanceId: string;
  location: "local" | "remote";
  transport: "loopback" | "private-https";
  remoteTransport?: string;
  ownerUid?: number;
  ownerKind?: "custody";
};
type Health = {
  status: string;
  apiVersion: string;
  instanceId: string;
  version: string;
  capabilities?: {
    aiConnections?: boolean;
    walletSigner?: boolean;
    financialExecution?: boolean;
    updater?: boolean;
    aiFixture?: boolean;
    sessionFixture?: boolean;
  };
  connection: {
    location: "local" | "remote";
    transport: "loopback" | "private-https";
    remoteTransport?: string;
    ownerUid?: number;
    ownerKind?: "custody";
  };
};
type Mode = "loading" | "unclaimed" | "locked" | "ready" | "error";
const sessionKey = "fased.core.session.v1";
function retryDelay(status: number, header?: string | null) {
  if ((status !== 429 && status !== 503) || !header) return;
  const value = header.trim();
  const max = 3600000;
  if (/^\d+$/.test(value)) return Math.min(max, Number(value) * 1000);
  const date = new Date(value);
  const delay = date.getTime() - Date.now();
  if (date.toUTCString() === value && delay > 0) return Math.min(max, delay);
}

export class CoreError extends Error {
  static fromResponse(
    status: number,
    result: Record<string, unknown> | null,
    fallback = "Core request failed",
    retryAfter?: string | null,
  ) {
    const text = (field: string) =>
      typeof result?.[field] === "string" ? result[field] : undefined;
    return new CoreError(
      text("error") || fallback,
      status,
      text("code"),
      text("bindingDigest"),
      text("action"),
      text("walletId"),
      retryDelay(status, retryAfter),
    );
  }

  constructor(
    message: string,
    readonly status: number,
    readonly code?: string,
    readonly bindingDigest?: string,
    readonly stepUpAction?: string,
    readonly stepUpWalletId?: string,
    readonly retryAfterMs?: number,
  ) {
    super(message);
  }
}
function useCoreState() {
  const [mode, setMode] = useState<Mode>("loading");
  const [setup, setSetup] = useState<CoreSetup | null>(null);
  const [error, setError] = useState("");
  const [pending, setPending] = useState({ generation: 0, count: 0 });
  const [instanceId, setInstanceId] = useState("");
  const [version, setVersion] = useState("");
  const [capabilities, setCapabilities] = useState<
    Health["capabilities"] | null
  >(null);
  const [connection, setConnection] = useState<InstanceConnection | null>(null);
  const [remoteAccess, setRemoteAccess] = useState(false);
  const [remoteEnrolled, setRemoteEnrolled] = useState(false);
  const [remoteSignedOut, setRemoteSignedOut] = useState(false);
  const [pairingAvailable, setPairingAvailable] = useState(false);
  const [remoteTransport, setRemoteTransport] = useState("");
  const [localAccess, setLocalAccess] = useState(false);
  const [localAutoEnter, setLocalAutoEnter] = useState(false);
  const [localSignedOut, setLocalSignedOut] = useState(() => {
    try {
      return sessionStorage.getItem("fased.local.signed-out") === "1";
    } catch {
      return false;
    }
  });
  const [passwordAvailable, setPasswordAvailable] = useState(false);
  const [passkeyLoginAvailable, setPasskeyLoginAvailable] = useState(false);
  const [localPasswordRequired, setLocalPasswordRequired] = useState(false);
  const [signerPasswordConfigured, setSignerPasswordConfigured] =
    useState(false);
  const [sessionAutoLockMinutes, setSessionAutoLockMinutes] = useState(120);
  const lastApiActivityMsRef = useRef(Date.now());
  const lastUiActivityStateMsRef = useRef(Date.now());
  const getSessionLastActivityMs = useCallback(
    () => lastUiActivityStateMsRef.current,
    [],
  );
  const idleRefreshInFlightRef = useRef(false);
  const connectedID = useRef(
    new URL(location.href).searchParams.get("instance") ?? "",
  );
  const record = useRef<CoreSetup | null>(null);
  const csrf = useRef("");
  const sessionID = useRef("");
  const ending = useRef<SessionEnd | null>(null);
  const confirming = useRef(false);
  const token = useRef("");
  const generation = useRef(0);
  const authGeneration = useRef(0);
  const queue = useRef<Promise<void>>(Promise.resolve());
  const changePending = useCallback((epoch: number, delta: number) => {
    setPending((current) => {
      if (epoch !== authGeneration.current) return current;
      return {
        generation: epoch,
        count: Math.max(
          0,
          (current.generation === epoch ? current.count : 0) + delta,
        ),
      };
    });
  }, []);
  const lock = useCallback((reason = "") => {
    authGeneration.current++;
    generation.current++;
    token.current = "";
    csrf.current = "";
    sessionID.current = "";
    record.current = null;
    setSetup(null);
    setInstanceId("");
    setVersion("");
    setCapabilities(null);
    setError(reason);
    setMode("locked");
    try {
      sessionStorage.removeItem(sessionKey);
    } catch {
      /* in-memory credentials have already been cleared */
    }
  }, []);
  const sendRequest = useCallback(
    async <T,>(
      route: string,
      method = "GET",
      body?: unknown,
      signal?: AbortSignal,
      extraHeaders?: Record<string, string>,
    ): Promise<T> => {
      const epoch = authGeneration.current;
      const headers: Record<string, string> = { ...extraHeaders };
      if (token.current && route !== "health")
        headers.Authorization = `Bearer ${token.current}`;
      if (method !== "GET") {
        headers["Content-Type"] = "application/json";
        if (csrf.current) headers["X-CSRF-Token"] = csrf.current;
      }
      const response = await fetch(`/api/v1/${route}`, {
        method,
        signal,
        headers,
        credentials: route === "health" ? "omit" : "same-origin",
        cache: "no-store",
        body: body === undefined ? undefined : JSON.stringify(body),
      });
      if (
        response.status === 401 &&
        route !== "auth/login" &&
        route !== "auth/claim" &&
        route !== "auth/local" &&
        route !== "auth/remote" &&
        route !== "auth/pair" &&
        route !== "auth/passkey/login/begin" &&
        route !== "auth/passkey/login/finish" &&
        route !== "installation/local-owner"
      ) {
        const message = "Your session ended. Sign in again.";
        if (epoch === authGeneration.current && !ending.current) lock(message);
        throw new CoreError(message, 401);
      }
      if (
        route === "stream/ticket" &&
        (response.status === 429 || response.status === 503)
      ) {
        const result = await response.json().catch(() => null);
        throw CoreError.fromResponse(
          response.status,
          result,
          undefined,
          response.headers.get("Retry-After"),
        );
      }
      if (!response.headers.get("content-type")?.includes("application/json"))
        throw new CoreError("Core API is unavailable", 0);
      const result = await response.json();
      if (!response.ok) throw CoreError.fromResponse(response.status, result);
      if (
        route !== "health" &&
        route !== "auth/state" &&
        epoch === authGeneration.current
      ) {
        lastApiActivityMsRef.current = Date.now();
      }
      return result as T;
    },
    [lock],
  );
  // Readers may share in-flight work only within the current login.
  const request = useMemo(
    () =>
      Object.assign(sendRequest, {
        sessionEpoch: () => authGeneration.current,
      }),
    [sendRequest],
  );
  const rawFetch = useCallback(
    async (route: string, init: RequestInit = {}): Promise<Response> => {
      const headers = new Headers(init.headers);
      if (
        token.current &&
        route !== "health" &&
        !headers.has("Authorization")
      ) {
        headers.set("Authorization", `Bearer ${token.current}`);
      }
      const method = (init.method || "GET").toUpperCase();
      if (method !== "GET" && csrf.current && !headers.has("X-CSRF-Token")) {
        headers.set("X-CSRF-Token", csrf.current);
      }
      return fetch(`/api/v1/${route}`, {
        ...init,
        method,
        headers,
        credentials: route === "health" ? "omit" : "same-origin",
        cache: "no-store",
      });
    },
    [],
  );
  const consumeSSEStream = useCallback(
    async (
      route: string,
      method: "GET" | "POST",
      options: {
        body?: unknown;
        signal?: AbortSignal;
        onEvent: (frame: SSEFrame) => void;
      },
    ): Promise<void> => {
      const epoch = authGeneration.current;
      const headers: Record<string, string> = {
        Accept: "text/event-stream",
      };
      if (token.current) headers.Authorization = `Bearer ${token.current}`;
      if (method !== "GET") {
        headers["Content-Type"] = "application/json";
        if (csrf.current) headers["X-CSRF-Token"] = csrf.current;
      }
      const response = await fetch(`/api/v1/${route}`, {
        method,
        signal: options.signal,
        headers,
        credentials: "same-origin",
        cache: "no-store",
        body:
          options.body === undefined ? undefined : JSON.stringify(options.body),
      });
      if (response.status === 401) {
        const message = "Your session ended. Sign in again.";
        if (epoch === authGeneration.current && !ending.current) lock(message);
        throw new CoreError(message, 401);
      }
      if (!response.ok) {
        let message = "Stream request failed";
        try {
          if (
            response.headers.get("content-type")?.includes("application/json")
          ) {
            const parsed = await response.json();
            if (typeof parsed?.error === "string") message = parsed.error;
          }
        } catch {
          /* ignore parse errors on error bodies */
        }
        throw CoreError.fromResponse(
          response.status,
          null,
          message,
          response.headers.get("Retry-After"),
        );
      }
      if (!response.body) {
        throw new CoreError("Streaming body unavailable", response.status);
      }
      const reader = response.body.getReader();
      const decoder = new TextDecoder("utf-8");
      let pendingBuffer = "";
      try {
        while (true) {
          const { done, value } = await reader.read();
          if (done) break;
          pendingBuffer += decoder.decode(value, { stream: true });
          const { frames, rest } = parseSSEChunkBuffer(pendingBuffer);
          pendingBuffer = rest;
          for (const frame of frames) options.onEvent(frame);
        }
        pendingBuffer += decoder.decode();
        if (pendingBuffer.trim()) {
          const { frames } = parseSSEChunkBuffer(`${pendingBuffer}\n\n`);
          for (const frame of frames) options.onEvent(frame);
        }
      } finally {
        reader.releaseLock();
      }
    },
    [lock],
  );
  const stream = useCallback(
    async (
      route: string,
      body: unknown,
      options: {
        signal?: AbortSignal;
        onEvent: (frame: SSEFrame) => void;
      },
    ): Promise<void> =>
      consumeSSEStream(route, "POST", {
        body,
        signal: options.signal,
        onEvent: options.onEvent,
      }),
    [consumeSSEStream],
  );
  const streamGet = useCallback(
    async (
      route: string,
      options: {
        signal?: AbortSignal;
        onEvent: (frame: SSEFrame) => void;
      },
    ): Promise<void> => consumeSSEStream(route, "GET", options),
    [consumeSSEStream],
  );
  const inspect = useCallback(async () => {
    const health = await request<Health>("health");
    if (
      health.status !== "ok" ||
      health.apiVersion !== "1" ||
      !/^[A-Za-z0-9_-]{16,128}$/.test(health.instanceId) ||
      !health.connection ||
      !["local", "remote"].includes(health.connection.location) ||
      !["loopback", "private-https"].includes(health.connection.transport) ||
      !validOwnerHandoff(health.connection)
    )
      throw new Error("This address is not a compatible Fased instance.");
    if (connectedID.current && connectedID.current !== health.instanceId)
      throw new Error(
        "Instance identity changed. Reopen Fased to choose this instance.",
      );
    connectedID.current = health.instanceId;
    return health;
  }, [request]);
  const refresh = useCallback(async () => {
    const signInOnly = ending.current !== null;
    const epoch = authGeneration.current;
    try {
      const [health, auth] = await Promise.all([
        inspect(),
        request<{
          claimed: boolean;
          authenticated: boolean;
          csrfToken?: string;
          sessionId?: string;
          localAccess?: boolean;
          localAutoEnter?: boolean;
          remoteAccess?: boolean;
          remoteEnrolled?: boolean;
          remoteSignedOut?: boolean;
          pairingAvailable?: boolean;
          remoteTransport?: string;
          legacyAuthenticated?: boolean;
          passwordAvailable?: boolean;
          passkeyLoginAvailable?: boolean;
          localPasswordRequired?: boolean;
          signerPasswordConfigured?: boolean;
          sessionAutoLockMinutes?: number;
          sessionIdleRemainingSec?: number;
        }>("auth/state"),
      ]);
      const verifiedConnection: InstanceConnection = {
        instanceId: health.instanceId,
        location: health.connection.location,
        transport: health.connection.transport,
        ...(health.connection.remoteTransport === undefined
          ? {}
          : { remoteTransport: health.connection.remoteTransport }),
        ...(health.connection.ownerUid === undefined
          ? {}
          : { ownerUid: health.connection.ownerUid }),
        ...(health.connection.ownerKind === undefined
          ? {}
          : { ownerKind: health.connection.ownerKind }),
      };
      if (epoch !== authGeneration.current) return;
      setLocalAccess(auth.localAccess === true);
      setLocalAutoEnter(auth.localAutoEnter === true);
      setRemoteAccess(auth.remoteAccess === true);
      setRemoteEnrolled(auth.remoteEnrolled === true);
      setRemoteSignedOut(auth.remoteSignedOut === true);
      setPairingAvailable(auth.pairingAvailable === true);
      setRemoteTransport(
        auth.remoteTransport ?? health.connection.remoteTransport ?? "",
      );
      setPasswordAvailable(auth.passwordAvailable === true);
      setPasskeyLoginAvailable(auth.passkeyLoginAvailable === true);
      setLocalPasswordRequired(auth.localPasswordRequired === true);
      setSignerPasswordConfigured(auth.signerPasswordConfigured === true);
      if (signInOnly) {
        setConnection(verifiedConnection);
        setLocalSignedOut(true);
        setRemoteSignedOut(true);
        return;
      }
      if (auth.legacyAuthenticated) csrf.current = auth.csrfToken ?? "";
      if (
        auth.remoteAccess &&
        !auth.remoteEnrolled &&
        !auth.authenticated &&
        auth.legacyAuthenticated
      ) {
        const session = await request<{ csrfToken: string }>(
          "auth/remote",
          "POST",
          {},
        );
        if (epoch !== authGeneration.current) return;
        csrf.current = session.csrfToken;
        auth.authenticated = true;
        auth.claimed = true;
        setRemoteEnrolled(true);
      }
      if (!auth.claimed) {
        setConnection(verifiedConnection);
        setMode("unclaimed");
        return;
      }
      if (!auth.authenticated) {
        lock();
        setConnection(verifiedConnection);
        return;
      }
      if (!auth.legacyAuthenticated || auth.remoteEnrolled)
        csrf.current = auth.csrfToken ?? "";
      sessionID.current = auth.sessionId ?? "";
      if (typeof auth.sessionAutoLockMinutes === "number") {
        const idleMin = auth.sessionAutoLockMinutes;
        setSessionAutoLockMinutes(idleMin);
      }
      if (!record.current) {
        const elapsed =
          typeof auth.sessionIdleRemainingSec === "number"
            ? Math.max(
                0,
                (auth.sessionAutoLockMinutes ?? 0) * 60 -
                  auth.sessionIdleRemainingSec,
              )
            : 0;
        lastUiActivityStateMsRef.current = Date.now() - elapsed * 1000;
      }
      const current = await request<CoreSetup>("setup");
      if (epoch !== authGeneration.current) return;
      record.current = current;
      setConnection(verifiedConnection);
      setSetup(current);
      setInstanceId(health.instanceId);
      setVersion(health.version);
      setCapabilities(health.capabilities ?? null);
      setMode("ready");
    } catch (e) {
      if (epoch === authGeneration.current) throw e;
    }
  }, [request, lock, inspect]);
  const finishEnd = useCallback(async () => {
    const end = ending.current;
    if (!end || confirming.current) return;
    confirming.current = true;
    try {
      const confirmed = await confirmEnd(end);
      // Reloaded markers have no connection metadata. Recover just the
      // sign-in options, never the previous workspace or a replacement session.
      if (!end.csrf) await refresh();
      ending.current = null;
      saveEnd(null);
      lock(confirmed ? "" : unconfirmedMessage);
    } catch {
      setMode("error");
      setError(pendingMessage);
    } finally {
      confirming.current = false;
    }
  }, [lock, refresh]);
  useEffect(() => {
    let active = true;
    const online = () => void finishEnd();
    window.addEventListener("online", online);
    ending.current ??= loadEnd();
    if (ending.current) {
      lock(pendingMessage);
      setMode("error");
      void finishEnd();
    } else {
      try {
        token.current = sessionStorage.getItem(sessionKey) ?? "";
      } catch {
        token.current = "";
      }
      refresh().catch(() => {
        if (!active) return;
        setLocalAutoEnter(false);
        setMode("error");
        setError(
          "The Fased instance is unavailable. Restart it or retry the connection.",
        );
      });
    }
    return () => {
      active = false;
      window.removeEventListener("online", online);
    };
  }, [refresh, lock, finishEnd]);
  const unlockLocalWalletPassword = useCallback(
    async (password: string) => {
      const epoch = ++authGeneration.current;
      setError("");
      changePending(epoch, 1);
      try {
        await inspect();
        const session = await request<{
          csrfToken: string;
          sessionToken?: string;
          sessionMode?: "bearer" | "cookie";
        }>(
          "auth/local",
          "POST",
          { action: "unlock-password", password },
          undefined,
          { "X-Fased-Local": "1" },
        );
        if (epoch !== authGeneration.current) return;
        try {
          sessionStorage.removeItem("fased.local.signed-out");
        } catch {}
        csrf.current = session.csrfToken;
        const cookieMode = session.sessionMode
          ? session.sessionMode === "cookie"
          : location.protocol === "https:";
        token.current = cookieMode ? "" : (session.sessionToken ?? "");
        try {
          if (token.current) sessionStorage.setItem(sessionKey, token.current);
          else sessionStorage.removeItem(sessionKey);
        } catch {
          /* current-tab memory still works */
        }
        await refresh();
        if (epoch === authGeneration.current) setLocalSignedOut(false);
      } catch (e) {
        if (epoch === authGeneration.current) {
          setError(e instanceof Error ? e.message : "Authentication failed");
          throw e;
        }
      } finally {
        changePending(epoch, -1);
      }
    },
    [request, inspect, refresh, changePending],
  );
  const setOwnerPassword = useCallback(
    async (password: string) => {
      const epoch = ++authGeneration.current;
      setError("");
      changePending(epoch, 1);
      try {
        const res = await request<{
          ok: boolean;
          hasPassword: boolean;
          signerConfigured?: boolean;
        }>("auth/password", "POST", { password });
        if (epoch !== authGeneration.current) return res;
        await refresh();
        return res;
      } catch (e) {
        if (epoch === authGeneration.current) {
          setError(
            e instanceof Error ? e.message : "Failed to set owner password",
          );
        }
        throw e;
      } finally {
        changePending(epoch, -1);
      }
    },
    [request, refresh, changePending],
  );
  const changeOwnerPassword = useCallback(
    async (currentPassword: string, newPassword: string) => {
      const epoch = authGeneration.current;
      setError("");
      changePending(epoch, 1);
      try {
        return await request<{ ok: boolean; revokedOtherSessions: number }>(
          "auth/password/change",
          "POST",
          { currentPassword, newPassword },
        );
      } finally {
        changePending(epoch, -1);
      }
    },
    [request, changePending],
  );
  const loginWithPasskey = useCallback(async () => {
    const epoch = ++authGeneration.current;
    setError("");
    changePending(epoch, 1);
    try {
      await inspect();
      const session = await performPasskeyLogin({ request });
      if (epoch !== authGeneration.current) return;
      try {
        sessionStorage.removeItem("fased.remote.signed-out");
        sessionStorage.removeItem("fased.local.signed-out");
      } catch {}
      csrf.current = session.csrfToken;
      const cookieMode = session.sessionMode
        ? session.sessionMode === "cookie"
        : location.protocol === "https:";
      token.current = cookieMode ? "" : (session.sessionToken ?? "");
      try {
        if (token.current) sessionStorage.setItem(sessionKey, token.current);
        else sessionStorage.removeItem(sessionKey);
      } catch {
        /* current-tab memory still works */
      }
      await refresh();
      if (epoch === authGeneration.current) {
        setRemoteSignedOut(false);
        setLocalSignedOut(false);
      }
    } catch (e) {
      if (epoch === authGeneration.current) {
        setError(e instanceof Error ? e.message : "Passkey sign-in failed");
        throw e;
      }
    } finally {
      changePending(epoch, -1);
    }
  }, [request, inspect, refresh, changePending]);
  const authenticate = useCallback(
    async (
      password: string,
      code?: string,
      local = false,
      remote = false,
      confirm = false,
    ) => {
      const epoch = ++authGeneration.current;
      setError("");
      changePending(epoch, 1);
      try {
        const nativeLocal =
          local &&
          code === undefined &&
          ["wails", "wails.localhost"].includes(location.hostname);
        // The protected native handler independently checks the current instance
        // on this empty owner request. Reuse only a previously verified Local
        // connection here; every other sign-in still performs its own inspection.
        if (
          !nativeLocal ||
          !connection ||
          connection.instanceId !== connectedID.current ||
          connection.location !== "local" ||
          connection.transport !== "loopback"
        )
          await inspect();
        const browserLocal = local && code === undefined && !nativeLocal;
        const session = await request<{
          csrfToken: string;
          sessionToken?: string;
          sessionMode?: "bearer" | "cookie";
        }>(
          remote
            ? "auth/remote"
            : nativeLocal
              ? "installation/local-owner"
              : local
                ? "auth/local"
                : code === undefined
                  ? "auth/login"
                  : "auth/claim",
          "POST",
          remote
            ? confirm
              ? { code, confirm: true }
              : { code }
            : nativeLocal
              ? {}
              : browserLocal
                ? { action: "browser" }
                : local
                  ? { action: "exchange", code }
                  : code === undefined
                    ? { password }
                    : { password, code },
          undefined,
          browserLocal ? { "X-Fased-Local": "1" } : undefined,
        );
        if (epoch !== authGeneration.current) return;
        if (remote) {
          try {
            sessionStorage.removeItem("fased.remote.signed-out");
          } catch {}
        }
        if (local) {
          try {
            sessionStorage.removeItem("fased.local.signed-out");
          } catch {}
        }
        csrf.current = session.csrfToken;
        // HTTP loopback cookies would be shared across ports. Use origin-scoped session
        // storage for loopback/native bearer sessions; private HTTPS uses its cookie.
        const cookieMode = session.sessionMode
          ? session.sessionMode === "cookie"
          : location.protocol === "https:";
        token.current = cookieMode ? "" : (session.sessionToken ?? "");
        try {
          if (token.current) sessionStorage.setItem(sessionKey, token.current);
          else sessionStorage.removeItem(sessionKey);
        } catch {
          /* current-tab memory still works */
        }
        await refresh();
        if (epoch === authGeneration.current && remote)
          setRemoteSignedOut(false);
        if (epoch === authGeneration.current && local) setLocalSignedOut(false);
      } catch (e) {
        if (epoch === authGeneration.current) {
          setError(e instanceof Error ? e.message : "Authentication failed");
          throw e;
        }
      } finally {
        changePending(epoch, -1);
      }
    },
    [request, inspect, refresh, connection, changePending],
  );
  const pair = useCallback(
    async (pairCode: string, label?: string) => {
      const epoch = ++authGeneration.current;
      setError("");
      changePending(epoch, 1);
      try {
        await inspect();
        const session = await request<{
          csrfToken: string;
          sessionToken?: string;
          sessionMode?: "bearer" | "cookie";
        }>(
          "auth/pair",
          "POST",
          label ? { code: pairCode.trim(), label } : { code: pairCode.trim() },
          undefined,
          { "X-Fased-Pair": "1" },
        );
        if (epoch !== authGeneration.current) return;
        try {
          sessionStorage.removeItem("fased.remote.signed-out");
        } catch {}
        csrf.current = session.csrfToken;
        const cookieMode = session.sessionMode
          ? session.sessionMode === "cookie"
          : location.protocol === "https:";
        token.current = cookieMode ? "" : (session.sessionToken ?? "");
        try {
          if (token.current) sessionStorage.setItem(sessionKey, token.current);
          else sessionStorage.removeItem(sessionKey);
        } catch {
          /* current-tab memory still works */
        }
        await refresh();
        if (epoch === authGeneration.current) setRemoteSignedOut(false);
      } catch (e) {
        if (epoch === authGeneration.current) {
          setError(e instanceof Error ? e.message : "Pairing failed");
          throw e;
        }
      } finally {
        changePending(epoch, -1);
      }
    },
    [request, inspect, refresh, changePending],
  );
  const updateSetup = useCallback(
    (patch: Partial<SetupSettings>) => {
      const epoch = generation.current;
      const authEpoch = authGeneration.current;
      let saved = false;
      changePending(authEpoch, 1);
      queue.current = queue.current
        .catch(() => {})
        .then(async () => {
          if (epoch !== generation.current || !record.current) return;
          const current = record.current;
          const updated = await request<CoreSetup>("setup", "PUT", {
            revision: current.revision,
            settings: { ...current.settings, ...patch },
          });
          if (epoch !== generation.current) return;
          record.current = updated;
          setSetup(updated);
          setError("");
          saved = true;
        })
        .catch(async (e) => {
          if (epoch !== generation.current) return;
          generation.current++;
          setError(e instanceof Error ? e.message : "Setup could not be saved");
          if (e instanceof CoreError && e.status === 409)
            await refresh().catch(() => {
              setMode("error");
              setError(
                "The Fased instance is unavailable. Retry the connection.",
              );
            });
        })
        .finally(() => changePending(authEpoch, -1));
      return queue.current.then(() => saved);
    },
    [refresh, request, changePending],
  );
  const endSession = useCallback(
    (action: SessionEnd["action"]) => {
      if (!ending.current && record.current) {
        ending.current = {
          action,
          instance: connectedID.current,
          session: sessionID.current,
          bearer: token.current,
          csrf: csrf.current,
        };
        saveEnd(ending.current);
        lock(pendingMessage);
        setMode("error");
        setLocalSignedOut(true);
        setRemoteSignedOut(true);
        try {
          sessionStorage.setItem("fased.remote.signed-out", "1");
          sessionStorage.setItem("fased.local.signed-out", "1");
        } catch {
          /* In-memory sign-out is immediate. */
        }
      }
      return finishEnd();
    },
    [lock, finishEnd],
  );
  const lockNow = useCallback(() => endSession("lock"), [endSession]);
  const logout = useCallback(() => endSession("logout"), [endSession]);
  useEffect(() => {
    if (mode !== "ready" || sessionAutoLockMinutes <= 0) return;
    const epoch = authGeneration.current;
    const timeout = sessionAutoLockMinutes * 60_000;
    let timer: number;
    const expired = () => {
      if (epoch !== authGeneration.current) return true;
      const elapsed = Date.now() - lastUiActivityStateMsRef.current;
      if (elapsed >= 0 && elapsed < timeout) return false;
      void lockNow();
      return true;
    };
    const check = () => {
      window.clearTimeout(timer);
      if (!expired())
        timer = window.setTimeout(
          check,
          Math.max(
            1,
            timeout - (Date.now() - lastUiActivityStateMsRef.current),
          ),
        );
    };
    const onActivity = (event: Event) => {
      if (!event.isTrusted || document.hidden || expired()) return;
      const nowMs = Date.now();
      lastUiActivityStateMsRef.current = nowMs;
      if (
        !idleRefreshInFlightRef.current &&
        typeof document !== "undefined" &&
        !document.hidden &&
        nowMs - lastApiActivityMsRef.current >= 60_000
      ) {
        idleRefreshInFlightRef.current = true;
        void request<{
          authenticated: boolean;
          sessionAutoLockMinutes?: number;
          sessionIdleRemainingSec?: number;
        }>("auth/state")
          .then((res) => {
            if (epoch !== authGeneration.current) return;
            if (!res.authenticated) {
              lock();
              return;
            }
            lastApiActivityMsRef.current = Date.now();
          })
          .catch(() => {})
          .finally(() => {
            idleRefreshInFlightRef.current = false;
          });
      }
    };
    check();
    document.addEventListener("visibilitychange", check);
    window.addEventListener("pointerdown", onActivity, { passive: true });
    window.addEventListener("keydown", onActivity, { passive: true });
    return () => {
      window.clearTimeout(timer);
      document.removeEventListener("visibilitychange", check);
      window.removeEventListener("pointerdown", onActivity);
      window.removeEventListener("keydown", onActivity);
    };
  }, [mode, sessionAutoLockMinutes, request, lock, lockNow]);
  const updateSessionAutoLock = useCallback(
    async (idleMinutes: number) => {
      const epoch = authGeneration.current;
      type LockInfo = { idleMinutes: number; remainingSec: number };
      try {
        const res = await request<LockInfo>("auth/session-lock", "PUT", {
          idleMinutes,
          expectedIdleMinutes: sessionAutoLockMinutes,
          confirmNever: idleMinutes === 0,
        });
        if (authGeneration.current !== epoch) return;
        setSessionAutoLockMinutes(res.idleMinutes);
        lastApiActivityMsRef.current = Date.now();
        lastUiActivityStateMsRef.current = lastApiActivityMsRef.current;
      } catch (err) {
        if (
          err instanceof CoreError &&
          err.status === 409 &&
          authGeneration.current === epoch
        ) {
          const current = await request<LockInfo>("auth/session-lock");
          if (authGeneration.current === epoch)
            setSessionAutoLockMinutes(current.idleMinutes);
        }
        throw err;
      }
    },
    [request, sessionAutoLockMinutes],
  );
  const retry = useCallback(async () => {
    if (ending.current) return finishEnd();
    setError("");
    try {
      await refresh();
    } catch {
      setLocalAutoEnter(false);
      setMode("error");
      setError("The Fased instance is unavailable. Retry the connection.");
    }
  }, [refresh, finishEnd]);
  const saving =
    pending.generation === authGeneration.current && pending.count > 0;
  return useMemo(
    () => ({
      remoteAccess,
      remoteEnrolled,
      remoteSignedOut,
      pairingAvailable,
      remoteTransport,
      localAccess,
      localAutoEnter,
      localSignedOut,
      passwordAvailable,
      passkeyLoginAvailable,
      localPasswordRequired,
      signerPasswordConfigured,
      mode,
      request,
      rawFetch,
      stream,
      streamGet,
      setup,
      error,
      saving,
      instanceId,
      version,
      capabilities,
      aiFixture: Boolean(capabilities?.aiFixture),
      sessionFixture: Boolean(capabilities?.sessionFixture),
      connection,
      authenticate,
      loginWithPasskey,
      unlockLocalWalletPassword,
      setOwnerPassword,
      changeOwnerPassword,
      pair,
      updateSetup,
      updateSessionAutoLock,
      refreshSession: refresh,
      sessionAutoLockMinutes,
      getSessionLastActivityMs,
      lockNow,
      logout,
      retry,
    }),
    [
      remoteAccess,
      remoteEnrolled,
      remoteSignedOut,
      pairingAvailable,
      remoteTransport,
      localAccess,
      localAutoEnter,
      localSignedOut,
      passwordAvailable,
      passkeyLoginAvailable,
      localPasswordRequired,
      signerPasswordConfigured,
      sessionAutoLockMinutes,
      getSessionLastActivityMs,
      mode,
      request,
      rawFetch,
      stream,
      streamGet,
      setup,
      error,
      saving,
      instanceId,
      version,
      capabilities,
      connection,
      authenticate,
      loginWithPasskey,
      unlockLocalWalletPassword,
      setOwnerPassword,
      changeOwnerPassword,
      pair,
      updateSetup,
      updateSessionAutoLock,
      refresh,
      lockNow,
      logout,
      retry,
    ],
  );
}
const CoreContext = createContext<ReturnType<typeof useCoreState> | null>(null);
export function CoreProvider({ children }: { children: ReactNode }) {
  const value = useCoreState();
  return <CoreContext.Provider value={value}>{children}</CoreContext.Provider>;
}
export function useCore() {
  const core = useContext(CoreContext);
  if (!core) throw new Error("Core provider missing");
  return core;
}
