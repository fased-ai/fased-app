import { useWorkspace } from "../../workspace";
import { useState, type FormEvent } from "react";
import { KeyRound, Shield, ShieldCheck } from "../../icons";
import { useUI } from "../../ui-preferences";
import {
  formatApprovalFields,
  type AgentApproval,
  type AgentV2SecretSubmission,
} from "../../agents-v2";

type SecretCardPayload = {
  kind?: string;
  provider?: string;
  accountName?: string;
  rpcEndpoint?: string;
  label?: string;
  reason?: string;
  osVaultAvailable?: boolean;
};

function parseSecretCardPayload(raw: string): SecretCardPayload | null {
  try {
    const parsed = JSON.parse(raw) as unknown;
    return parsed && typeof parsed === "object" && !Array.isArray(parsed)
      ? (parsed as SecretCardPayload)
      : null;
  } catch {
    return null;
  }
}

function reviewedScript(ap: AgentApproval) {
  if (ap.toolName !== "draft_lab_script") return;
  try {
    const value = JSON.parse(ap.payloadJson);
    if (
      typeof value?.source === "string" &&
      (value.before === null || typeof value.before === "string")
    )
      return value as {
        source: string;
        before: string | null;
        id: string;
        name: string;
      };
  } catch {
    return;
  }
}

export function ChatApprovalCard({
  approval,
  busy,
  onDecide,
}: {
  approval: AgentApproval;
  busy: boolean;
  onDecide: (
    id: string,
    decision: "approve" | "reject",
    note: string,
    secret?: AgentV2SecretSubmission,
  ) => Promise<boolean>;
}) {
  const { t } = useUI();
  const [note, setNote] = useState("");
  const [secretValue, setSecretValue] = useState("");
  const [passphrase, setPassphrase] = useState("");
  const { launchChatPrompt, agents } = useWorkspace();
  const script = reviewedScript(approval);
  const [changes, revise] = useState<string>();
  const source = changes ?? script?.source;
  const edited = source !== script?.source;
  const fields = script
    ? []
    : formatApprovalFields(approval.toolName, approval.payloadJson);
  const pending = approval.status === "pending";
  const isSecretRequest = approval.toolName === "request_secret";
  const secretPayload = isSecretRequest
    ? parseSecretCardPayload(approval.payloadJson)
    : null;
  const needsPassphrase =
    isSecretRequest && secretPayload?.osVaultAvailable === false;

  async function submitSecret(e: FormEvent) {
    e.preventDefault();
    const val = secretValue.trim();
    if (!val || busy) return;
    const pass = passphrase;
    setSecretValue("");
    setPassphrase("");
    const ok = await onDecide(approval.id, "approve", "", {
      value: val,
      ...(pass ? { passphrase: pass } : {}),
    });
    if (ok && secretPayload?.kind === "provider_api_key") {
      window.dispatchEvent(new Event("ai-connection-changed"));
    }
  }

  return (
    <article
      className={`cht-approval-card cht-approval-${approval.status}${isSecretRequest ? " cht-secret-card" : ""}`}
      aria-label={approval.title}
    >
      <div className="cht-approval-head">
        <span className="cht-approval-title">
          {isSecretRequest ? (
            <KeyRound size={15} aria-hidden="true" />
          ) : approval.status === "approved" ? (
            <ShieldCheck size={15} aria-hidden="true" />
          ) : (
            <Shield size={15} aria-hidden="true" />
          )}
          <strong>{approval.title}</strong>
        </span>
        <span className={`cht-pill cht-pill-${approval.status}`}>
          {isSecretRequest
            ? pending
              ? t("Secret required")
              : approval.status === "approved"
                ? t("Saved encrypted")
                : t("Rejected")
            : pending
              ? t("Approval required")
              : approval.status === "approved"
                ? t("Approved")
                : t("Rejected")}
        </span>
      </div>

      {script && (
        <details open={pending}>
          <summary>
            {script.id} ·{" "}
            {edited
              ? t("Request a new compile check")
              : t("Compiled · save only")}
          </summary>
          <pre style={{ whiteSpace: "pre-wrap" }}>
            {[
              (script.before ?? "")
                .split("\n")
                .map((x) => "- " + x)
                .join("\n"),
              source
                ?.split("\n")
                .map((x) => "+ " + x)
                .join("\n"),
            ].join("\n")}
          </pre>
          {pending && (
            <>
              <textarea
                aria-label={t("Proposed FasedScript")}
                value={source}
                onChange={(e) => revise(e.target.value)}
                disabled={busy}
              />
              {edited && (
                <button
                  type="button"
                  disabled={busy || !source?.trim()}
                  onClick={async () => {
                    if (await onDecide(approval.id, "reject", ""))
                      launchChatPrompt({
                        profileId: agents.profileId || "trading-analyst",
                        draftOnly: true,
                        prompt: JSON.stringify({
                          request:
                            "Preview this revised FasedScript with draft_lab_script",
                          id: script.id,
                          name: script.name,
                          source,
                        }),
                      });
                  }}
                >
                  {t("Reject original and review edits in Chat")}
                </button>
              )}
            </>
          )}
        </details>
      )}
      {fields.length > 0 && (
        <dl className="cht-approval-grid">
          {fields.map((f) => (
            <div key={f.label} className="cht-approval-row">
              <dt>{t(f.label)}</dt>
              <dd>{f.value}</dd>
            </div>
          ))}
        </dl>
      )}

      {!pending && approval.decisionNote && (
        <p className="cht-approval-note">{approval.decisionNote}</p>
      )}

      {pending && isSecretRequest && (
        <form
          className="cht-secret-inputs"
          onSubmit={(e) => void submitSecret(e)}
        >
          <div className="cht-secret-fields">
            <input
              type="password"
              autoComplete="new-password"
              aria-label={t("API key or token")}
              placeholder={t("API key or token")}
              value={secretValue}
              disabled={busy}
              maxLength={512}
              onChange={(e) => setSecretValue(e.target.value)}
            />
            {needsPassphrase && (
              <input
                type="password"
                autoComplete="new-password"
                aria-label={t("Vault passphrase")}
                placeholder={t("Vault passphrase")}
                value={passphrase}
                disabled={busy}
                maxLength={256}
                onChange={(e) => setPassphrase(e.target.value)}
              />
            )}
          </div>
          <div className="cht-secret-actions">
            <button
              type="submit"
              className="wt-btn-rose-sm"
              disabled={busy || !secretValue.trim()}
            >
              {t("Save encrypted")}
            </button>
            <button
              type="button"
              className="wt-btn-soft"
              disabled={busy}
              onClick={() => {
                setSecretValue("");
                setPassphrase("");
                void onDecide(approval.id, "reject", "");
              }}
            >
              {t("Decline")}
            </button>
          </div>
        </form>
      )}

      {pending && !isSecretRequest && (
        <div className="cht-approval-actions">
          <input
            type="text"
            aria-label={t("Approval note")}
            placeholder={t("Optional note")}
            value={note}
            disabled={busy}
            maxLength={400}
            onChange={(e) => setNote(e.target.value)}
            onKeyDown={(e) => {
              if (
                e.key === "Enter" &&
                !e.shiftKey &&
                !e.nativeEvent.isComposing &&
                note.trim() &&
                !busy
              ) {
                e.preventDefault();
                void onDecide(approval.id, "reject", note);
              }
            }}
          />
          <button
            type="button"
            className="wt-btn-rose-sm"
            disabled={
              busy ||
              edited ||
              (approval.toolName === "draft_lab_script" && !script)
            }
            onClick={() => void onDecide(approval.id, "approve", note)}
          >
            {t("Approve")}
          </button>
          <button
            type="button"
            className="wt-btn-soft"
            disabled={busy}
            onClick={() => void onDecide(approval.id, "reject", note)}
          >
            {t("Reject")}
          </button>
        </div>
      )}
    </article>
  );
}
