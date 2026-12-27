import { getNotificationPreferences } from "../automation";
import { DataPermissions } from "./DataPermissions";
import type { DataTarget } from "../workspace-route";
import { listEVMWallets, setEVMFreeze } from "../evm-wallets";
import { useEffect, useState } from "react";
import { listAgentProfilesV2, type AgentV2CoreClient } from "../agents-v2";
import {
  listWallets,
  listVenueAccounts,
  setWalletFreeze,
  setVenueAccountLiveTrading,
} from "../wallets";
import {
  pauseUniversalTask,
  taskPermissions,
  affectedTasks,
  type TaskPermission,
  taskConfirmation,
  requestTaskStepUpToken,
  type ConfirmationMode,
} from "../tasks";
import { StepUpModal } from "./wallets/StepUpModal";
import { requestPasskeyStepUpToken } from "../auth-passkeys";
import { getLocalMcpStatus, revokeLocalMcpKey } from "../mcp-access";
import type { SystemAuditLogView } from "../system-admin";
import { useUI } from "../ui-preferences";
import { Dialog } from "./shared";
import { RefreshCw } from "../icons";

const tabs = [
  "Overview",
  "Data",
  "Wallets",
  "Tasks",
  "Agents",
  "Tools",
  "History",
] as const;
type Tab = (typeof tabs)[number];
type Action = { label: string; run: () => Promise<unknown> };
type Row = {
  grant?: Sharing;
  name: string;
  source: string;
  status: string;
  expiry?: number;
  actions?: Action[];
  details?: string[];
};
export type Sharing = {
  method?: string;
  exclude?: Record<string, boolean>;
  connectionRef: string;
  accountName?: string;
  provider: string;
  model: string;
  purpose: string;
  approved: boolean;
  until: string;
  exact: boolean;
  tools: boolean;
  review: string;
  classes: Record<string, string>;
};
const sharing = "agents/v2/ai-privacy/sharing";
const expired = (v?: number) => !!v && v <= Date.now() / 1000;

const reasons: Record<string, string> = {
  "sharing expiry": "Sharing ends before run",
  "task expiry": "Task ends before run",
  sharing: "Sharing required",
  model: "Model unavailable",
  task: "Limit reached",
  grant: "Review required",
};
function taskDetails(job: TaskPermission) {
  const details: string[] = [];
  const date = (label: string, time?: number) => {
    if (time)
      details.push(label + " · " + new Date(time * 1000).toLocaleString());
  };
  date("Next run", job.nextRunAt);
  date("Task ends", job.expiresAt);
  date("Start by", job.startUntil);
  for (const r of job.routes ?? []) {
    const available = r.researchNode ? r.research : r.scheduled;
    const status = !available
      ? "Unavailable"
      : !r.shared
        ? "Sharing required"
        : r.researchNode
          ? "Research"
          : "Scheduled";
    details.push(
      [r.inherited ? "Task" : "Node", r.account, r.model, status]
        .filter(Boolean)
        .join(" · "),
    );
    date("Sharing ends", r.until);
  }
  return details;
}

export async function permissionRows(
  core: AgentV2CoreClient,
  tab: Tab,
  account?: string,
): Promise<Row[]> {
  switch (tab) {
    case "Data": {
      const grants = (await core.request<Sharing[]>(sharing)).filter(
        (g) => !account || g.connectionRef === account,
      );
      const jobs = grants.some((g) => g.purpose === "governor")
        ? await taskPermissions(core).catch(() => null)
        : [];
      return [
        {
          name: "Remote sharing",
          source: "Instance default",
          status: "Off unless approved",
        },
        ...grants.map((g) => {
          const stale =
            !Number.isFinite(Date.parse(g.until)) ||
            expired(Date.parse(g.until) / 1000);
          const active = g.approved && !stale;
          const edit = (action: string) => () =>
            core.request(sharing, "PUT", {
              action,
              review: g.review,
              until: g.until,
            });
          return {
            grant: active ? g : undefined,
            name: g.model,
            source:
              (g.accountName || g.provider) +
              " · " +
              ({
                governor: "Tasks",
                chat: "Chat",
                probe: "Test",
                classify: "Analysis",
                translate: "Language",
                news_thesis: "News",
                prompt: "Background",
              }[g.purpose] ?? "Other"),
            status: stale
              ? "Expired"
              : !g.approved
                ? "Blocked"
                : g.provider === "local" && g.method === "local"
                  ? "Local mask"
                  : g.exact
                    ? "Exact amounts"
                    : "Masked",
            expiry: Date.parse(g.until) / 1000,
            details: [
              ...(jobs
                ? affectedTasks(jobs, g).map((j) => "Task · " + j.name)
                : g.purpose === "governor"
                  ? ["Affected Tasks unavailable"]
                  : []),
              ...Object.entries(g.classes).map(
                ([k, v]) => k + " · " + (active ? v : "off"),
              ),
              "Tool results · " + (active && g.tools ? "On" : "Off"),
            ],
            actions: stale
              ? []
              : [
                  ...(active && (g.exact || g.tools)
                    ? [{ label: "Mask & exclude tools", run: edit("mask") }]
                    : []),
                  { label: "Revoke", run: edit("revoke") },
                ],
          };
        }),
      ];
    }
    case "Wallets":
    case "Agents": {
      const { wallets } = await listWallets(core);
      const local = (wallets ?? []).filter((w) => w.role !== "mining");
      if (tab === "Agents")
        return (await listAgentProfilesV2(core)).map((a) => {
          const links = local.filter((w) =>
            w.connections?.agentIds?.includes(a.id),
          );
          return {
            name: a.name,
            source: "Agent profile",
            status: links.length ? "Wallet rules apply" : "No linked wallet",
            details: links.map(
              (w) =>
                w.name +
                " · " +
                (w.policy.frozen ||
                w.policy.archived ||
                w.policy.draining ||
                expired(w.policy.expiresAt)
                  ? "Blocked"
                  : w.role),
            ),
          };
        });
      const [{ accounts }, evm] = await Promise.all([
        listVenueAccounts(core),
        listEVMWallets(core),
      ]);
      return [
        ...[...local, ...(evm.wallets ?? [])].map((w) => {
          const p = w.policy;
          return {
            name: w.name,
            source:
              w.role +
              " · " +
              ("connections" in w
                ? w.rpc?.cluster || "Solana"
                : w.rpc?.networkName || "EVM"),
            status: p.frozen
              ? "Frozen"
              : p.archived || ("draining" in p && p.draining)
                ? "Blocked"
                : w.role === "watch"
                  ? "Read only"
                  : w.role === "vault" || p.approvalMode === "manual_review"
                    ? "Manual"
                    : p.approvalMode === "bounded_auto"
                      ? "Bounded"
                      : "Review",
            expiry: "expiresAt" in p ? p.expiresAt : undefined,
            details:
              "connections" in w
                ? [
                    ...(w.policy.operations ?? []),
                    ...(w.connections?.skillGrants ?? []).map(
                      (g) => g.skillId + " · " + g.actions.join(", "),
                    ),
                    ...(w.policy.maxDailyUsd
                      ? ["Daily cap · $" + w.policy.maxDailyUsd]
                      : []),
                  ]
                : [
                    "Agents · " +
                      (w.role === "trading" &&
                      w.policy.allowAgents &&
                      !p.frozen &&
                      !p.archived
                        ? "Scoped"
                        : "Off"),
                  ],
            actions:
              p.frozen || p.archived || w.role === "watch"
                ? []
                : [
                    {
                      label: "Freeze",
                      run: () =>
                        "connections" in w
                          ? setWalletFreeze(core, w.id, true, "Owner freeze")
                          : setEVMFreeze(core, w.id, true),
                    },
                  ],
          };
        }),
        ...(accounts ?? []).map((a) => {
          const testnet = a.network === "testnet";
          const automated =
            !a.policy.frozen &&
            (testnet ||
              (a.network === "mainnet" && a.policy.liveTradingEnabled)) &&
            a.policy.maxOrderUsd > 0 &&
            a.policy.maxDailyVolumeUsd > 0 &&
            !a.withdrawalsEnabled &&
            a.policy.approvalMode === "bounded_auto";
          return {
            name: a.name,
            source: a.venue + " · " + (a.network || "API"),
            status: a.policy.frozen
              ? "Frozen"
              : testnet
                ? "Testnet"
                : a.policy.liveTradingEnabled
                  ? "Live enabled"
                  : "Live off",
            details: [
              "Tasks · " +
                (automated && a.policy.allowTasks ? "Scoped" : "Off"),
              "Agents · " +
                (automated && a.policy.allowAgents ? "Scoped" : "Off"),
              "Order cap · $" + a.policy.maxOrderUsd,
            ],
            actions: a.policy.liveTradingEnabled
              ? [
                  {
                    label: "Disable live",
                    run: () => setVenueAccountLiveTrading(core, a.id, false),
                  },
                ]
              : [],
          };
        }),
      ];
    }
    case "Tasks":
      return (await taskPermissions(core)).map((x) => ({
        name: x.name,
        source:
          "Task · " +
          x.approvalPolicy +
          (x.limit === "sharing" ? " · Sharing limit" : ""),
        status: x.blockedBy
          ? (reasons[x.blockedBy] ?? "Review required")
          : x.startUntil
            ? "One start approved"
            : x.status,
        expiry: x.effectiveUntil ?? x.startUntil ?? x.expiresAt,
        details: taskDetails(x),
        actions: x.startUntil
          ? [
              {
                label: "Revoke",
                run: () =>
                  core.request(
                    "tasks/" + encodeURIComponent(x.id) + "/preapproval",
                    "DELETE",
                    {},
                  ),
              },
            ]
          : x.status === "active"
            ? [
                {
                  label: "Pause",
                  run: () =>
                    pauseUniversalTask(
                      core,
                      x.id,
                      "Owner paused in Permissions",
                    ),
                },
              ]
            : [],
      }));
    case "Tools": {
      const [mcp, prefs] = await Promise.all([
        getLocalMcpStatus(core),
        getNotificationPreferences(core).catch(() => null),
      ]);
      const keys = (mcp.tokens ?? []).map((k) => ({
        name: k.label,
        source: "MCP key",
        status: k.scopes.join(", "),
        expiry: k.expiresAt,
        actions: [
          { label: "Revoke", run: () => revokeLocalMcpKey(core, k.id) },
        ],
      }));
      if (!prefs?.engines)
        return [
          ...keys,
          { name: "Notifications", source: "Channels", status: "Unavailable" },
        ];
      return [
        ...keys,
        ...Object.entries(prefs.engines)
          .filter(([name]) => name !== "mine" && name !== "mining")
          .map(([name, p]) => {
            const channels = p.channels;
            const enabled = !prefs.dnd && p.enabled && p.style !== "off";
            return {
              name,
              source: "Notifications",
              status:
                enabled && (channels.telegram || channels.webhook)
                  ? [
                      channels.telegram && "Telegram",
                      channels.webhook && "Webhook",
                    ]
                      .filter(Boolean)
                      .join(" · ")
                  : "Off",
              details: [prefs.dnd ? "Do not disturb" : "Channel preferences"],
            };
          }),
      ];
    }
    case "History": {
      const log = await core.request<SystemAuditLogView>(
        "system/audit-log?limit=50",
      );
      return [
        {
          name: "Audit chain",
          source: "Recent events",
          status: log.chainValid ? "Verified" : "Check failed",
        },
        ...(log.entries ?? []).map((e) => ({
          name: e.eventType.replaceAll(".", " "),
          source: new Date(e.createdAt * 1000).toLocaleString(),
          status: e.outcome,
        })),
      ];
    }
    default:
      return [];
  }
}
function TaskConfirmation({ core }: { core: AgentV2CoreClient }) {
  const { t } = useUI();
  const [mode, setMode] = useState<ConfirmationMode>(),
    [prompt, ask] = useState(false),
    [password, edit] = useState(""),
    [busy, wait] = useState(false),
    [error, fail] = useState("");
  useEffect(() => {
    let live = true;
    taskConfirmation(core)
      .then((m) => {
        if (live) setMode(m);
      })
      .catch(() => {
        if (live) fail(t("Unavailable"));
      });
    return () => {
      live = false;
    };
  }, [core]);
  function close() {
    edit("");
    ask(false);
    fail("");
  }
  async function save(next: ConfirmationMode, passkey = false) {
    if (busy) return;
    wait(true);
    fail("");
    try {
      const target = "confirmation-standard";
      const proof =
        next === "standard"
          ? passkey
            ? (await requestPasskeyStepUpToken(core, "task-activate", target))
                .stepUpToken
            : await requestTaskStepUpToken(core, password, target)
          : undefined;
      const result = await core.request<{ mode: ConfirmationMode }>(
        "tasks/confirmation",
        "PUT",
        { mode: next },
        undefined,
        proof ? { "X-Fased-Step-Up": proof } : undefined,
      );
      setMode(result.mode);
      close();
    } catch (e) {
      fail(e instanceof Error ? e.message : t("Unavailable"));
    } finally {
      wait(false);
      edit("");
    }
  }
  return (
    <>
      <div className="perm-actions">
        <strong>{t("Task confirmations")}</strong>
        {(["standard", "strict"] as const).map((m) => (
          <button
            type="button"
            className={mode === m ? "primary" : "wt-btn-soft"}
            key={m}
            aria-pressed={mode === m}
            disabled={busy || !mode || mode === m}
            onClick={() => (m === "strict" ? void save(m) : ask(true))}
          >
            {t(m === "strict" ? "Strict" : "Standard")}
          </button>
        ))}
      </div>
      {error && !prompt && <p role="alert">{error}</p>}
      {prompt && (
        <StepUpModal
          inline
          mode="step_up"
          summary={[{ label: t("Task confirmations"), value: t("Standard") }]}
          password={password}
          confirmPassword=""
          securityPosture={null}
          passkeyEnabled
          busy={busy}
          t={t}
          error={error}
          onPasswordChange={edit}
          onConfirmPasswordChange={() => {}}
          onSubmit={(e) => {
            e.preventDefault();
            void save("standard");
          }}
          onSubmitPasskey={() => void save("standard", true)}
          onClose={close}
        />
      )}
    </>
  );
}

export function PermissionsPanel({
  core,
  target,
}: {
  core: AgentV2CoreClient;
  target?: DataTarget;
}) {
  const [scope, setScope] = useState(target?.connectionRef);
  const { t } = useUI();
  const [tab, select] = useState<Tab>(target ? "Data" : "Overview");
  const [rows, set] = useState<Row[]>();
  const [rev, refresh] = useState(0);
  const [error, fail] = useState("");
  const [row, inspect] = useState<Row>();
  const [busy, wait] = useState(false);
  function reload(next: Tab) {
    if (next !== "Data") setScope(undefined);
    select(next);
    set(undefined);
    fail("");
    inspect(undefined);
    refresh((n) => n + 1);
  }
  useEffect(() => {
    let live = true;
    const fetchRows =
      tab === "Overview"
        ? Promise.all(
            tabs.slice(1).map(async (name) => {
              try {
                const items = await permissionRows(core, name);
                return {
                  name,
                  source: {
                    Data: "Sharing rules",
                    Wallets: "Roles and limits",
                    Tasks: "Schedules",
                    Agents: "Wallet links",
                    Tools: "MCP & notifications",
                    History: "Recent events",
                    Overview: "",
                  }[name],
                  status:
                    name === "Data"
                      ? String(
                          items.filter(
                            (r) =>
                              r.expiry &&
                              r.status !== "Blocked" &&
                              !expired(r.expiry),
                          ).length,
                        ) + " active"
                      : name === "History"
                        ? items[0].status
                        : name === "Tasks"
                          ? String(
                              items.filter(
                                (r) =>
                                  r.status === "active" && !expired(r.expiry),
                              ).length,
                            ) + " active"
                          : String(items.length),
                };
              } catch {
                return { name, source: "", status: "Unavailable" };
              }
            }),
          )
        : permissionRows(core, tab, scope);
    fetchRows.then(
      (data) => {
        if (live) set(data);
      },
      () => {
        if (live) fail("Unable to load permissions");
      },
    );
    return () => {
      live = false;
    };
  }, [core.request, core.instanceId, tab, rev, scope]);
  useEffect(() => {
    const deadline = rows?.reduce(
      (first, r) =>
        r.expiry && !expired(r.expiry) ? Math.min(first, r.expiry) : first,
      Infinity,
    );
    if (!deadline || !Number.isFinite(deadline)) return;
    const timer = window.setTimeout(
      () => reload(tab),
      Math.min(2147483647, Math.max(0, deadline * 1000 - Date.now()) + 5),
    );
    return () => window.clearTimeout(timer);
  }, [rows, tab]);
  async function apply(action: Action) {
    wait(true);
    try {
      await action.run();
      reload(tab);
    } catch {
      inspect(undefined);
      set([]);
      fail("Change failed. Refresh and review access.");
    } finally {
      wait(false);
    }
  }
  function status(r: Row) {
    return expired(r.expiry)
      ? tab === "Tasks" && r.status !== "active"
        ? r.status + " · Expired"
        : "Expired"
      : r.status;
  }
  return (
    <section className="perm-panel">
      <nav aria-label={t("Permissions")}>
        {tabs.map((x) => (
          <button key={x} aria-pressed={tab === x} onClick={() => reload(x)}>
            {t(x)}
          </button>
        ))}
        <button aria-label={t("Refresh")} onClick={() => reload(tab)}>
          <RefreshCw size={14} />
        </button>
      </nav>
      {tab === "Overview" && <TaskConfirmation core={core} />}
      {tab === "Data" && (
        <DataPermissions
          grants={rows?.flatMap((r) => (r.grant ? [r.grant] : [])) ?? []}
          key={rev}
          target={scope ? target : undefined}
          onPick={() => setScope(undefined)}
          onSaved={() => reload("Data")}
        />
      )}
      {error ? (
        <p role="alert">{t(error)}</p>
      ) : !rows ? (
        <p role="status">{t("Loading")}</p>
      ) : !rows.length ? (
        <p>{t("No entries")}</p>
      ) : (
        rows.map((r, i) => (
          <button
            className="perm-row"
            key={i}
            disabled={
              tab !== "Overview" && !r.actions?.length && !r.details?.length
            }
            onClick={() =>
              tab === "Overview" ? reload(r.name as Tab) : inspect(r)
            }
          >
            <span>
              {tab === "Overview" ? t(r.name) : r.name}
              <small>{r.source}</small>
            </span>
            <span>
              {t(status(r))}
              {!!r.expiry && (
                <small>{new Date(r.expiry * 1000).toLocaleString()}</small>
              )}
            </span>
          </button>
        ))
      )}
      {row && (
        <Dialog
          title={row.name}
          onClose={() => {
            if (!busy) inspect(undefined);
          }}
        >
          <p>
            {row.source} · {t(status(row))}
          </p>
          {!!row.expiry && (
            <p>
              {t("Expires")} · {new Date(row.expiry * 1000).toLocaleString()}
            </p>
          )}
          {row.details?.map((d, i) => (
            <div key={i}>{d}</div>
          ))}
          <div className="perm-actions">
            {row.actions?.map((a) => (
              <button
                className="f-btn"
                key={a.label}
                disabled={busy}
                onClick={() => void apply(a)}
              >
                {t(a.label)}
              </button>
            ))}
          </div>
        </Dialog>
      )}
    </section>
  );
}
