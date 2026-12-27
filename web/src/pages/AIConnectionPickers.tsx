import { useLayoutEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { accountLabel, catalogExpired } from "../provider-signin-ui";
import { useUI } from "../ui-preferences";
import { useAIConnection, type Connection } from "../ai-connection";
import { roleNames, type Pin, type Role } from "../ai-routes";
import { Dialog } from "../components/shared";
import { Search, ChevronDown, Check } from "../icons";
import "./ModelPicker.css";

type Props = {
  pin: Pin;
  onPick: (pin: Pin, provider: string) => void;
  empty: string;
  scheduled?: boolean;
  research?: boolean;
  sharing?: boolean;
  disabled?: boolean;
  defaults?: boolean;
  reply?: string;
  onReset?: () => void;
};
function choices(a: Connection, restricted = false, research = false) {
  if (research && a.researchModels?.length)
    return a.researchModels.filter(
      (m) =>
        !m.disabled &&
        m.provider === a.provider &&
        m.connectionRef === a.ref &&
        m.method === a.authMethod,
    );
  return a.catalog?.version === 1
    ? a.catalog.models.filter(
        (m) =>
          m.provider === a.provider &&
          !(restricted && a.authMethod === "local" && /cloud/i.test(m.id)) &&
          m.connectionRef === a.ref &&
          m.method === a.authMethod &&
          m.availability !== "hidden" &&
          !m.disabled,
      )
    : [];
}
function usable(
  a: Connection,
  model: ReturnType<typeof choices>[number],
  scheduled?: boolean,
) {
  return (
    model.selectable &&
    (model.availability === "available" ||
      (!scheduled && a.testOnly && model.availability === "fixture"))
  );
}
function label(a: Connection) {
  return accountLabel(a) || a.provider || "";
}
export function taskReady(a: Connection | undefined, research = false) {
  return !!(research
    ? a?.capabilities?.researchCandidate
    : a?.capabilities?.taskCandidate);
}
function reason(a: Connection) {
  if (a.disabled) return "Disabled";
  if (a.locked) return "Locked";
  if (a.planPaused) return "Paused";
  if (catalogExpired(a)) return "Refresh models";
  return "";
}
function useAccounts() {
  const { view } = useAIConnection();
  return {
    accounts: view?.connections ?? (view?.ref ? [view] : []),
    roles: view?.roles,
  };
}
export function ModelChoices({
  pin,
  onPick,
  empty,
  scheduled,
  research,
  sharing,
  defaults,
  onReset,
  close,
}: Props & { close: () => void }) {
  const { t } = useUI();
  const { accounts, roles } = useAccounts();
  const [query, setQuery] = useState("");
  const search = useRef<HTMLInputElement>(null);
  useLayoutEffect(() => search.current?.focus(), []);
  const match = (s: string) =>
    s.toLowerCase().includes(query.trim().toLowerCase());
  function pick(next: Pin, provider: string) {
    onPick(next, provider);
    close();
  }
  const eligible = (a?: Connection) =>
    taskReady(a, research) || (sharing && taskReady(a));
  const rows = accounts
    .map((a) => {
      const status =
        research &&
        a.researchModels?.length &&
        !a.locked &&
        !a.disabled &&
        !a.planPaused
          ? ""
          : reason(a);
      const models = choices(a, scheduled || research, research).filter((m) =>
        match([a.provider, label(a), m.name, m.id].join(" ")),
      );
      if (!models.length && !match(label(a) + " " + a.provider)) return null;
      const held = scheduled && !eligible(a);
      return (
        <section key={a.ref}>
          <header>
            <strong>{label(a)}</strong>
            {(status || held) && (
              <small>
                {t(status || "Draft only · scheduling unavailable")}
              </small>
            )}
          </header>
          {!models.length && !status && (
            <small>{t("No available models")}</small>
          )}
          {models.map((m) => {
            const selected = pin.connectionRef === a.ref && pin.model === m.id;
            const unavailable = !usable(a, m, scheduled);
            return (
              <button
                type="button"
                key={m.id}
                disabled={!!status || unavailable}
                aria-pressed={selected}
                onClick={() =>
                  pick({ connectionRef: a.ref, model: m.id }, a.provider || "")
                }
              >
                <span>
                  {m.name === "OpenAI fixture" || m.id === "fixture-openai-v1"
                    ? t("OpenAI test")
                    : m.name || m.id}
                  {unavailable && (
                    <small>
                      {t(m.availability)}
                      {m.replacement ? " → " + m.replacement : ""}
                    </small>
                  )}
                </span>
                {selected && <Check size={15} />}
              </button>
            );
          })}
        </section>
      );
    })
    .filter(Boolean);
  return (
    <div
      className="ai-options"
      onKeyDown={(e) => {
        if (e.key === "Escape") {
          e.preventDefault();
          e.stopPropagation();
          close();
        }
        if (e.key === "Enter" && e.target === search.current) {
          e.preventDefault();
          if (query.trim())
            e.currentTarget
              .querySelector<HTMLButtonElement>("section button:enabled")
              ?.focus();
        }
        if (e.key === "ArrowDown" || e.key === "ArrowUp") {
          e.preventDefault();
          const nodes = Array.from(
            e.currentTarget.querySelectorAll<HTMLElement>(
              "input,button:enabled",
            ),
          );
          const i = nodes.indexOf(e.target as HTMLElement);
          nodes[
            (i + nodes.length + (e.key === "ArrowDown" ? 1 : -1)) % nodes.length
          ]?.focus();
        }
      }}
    >
      <label>
        <Search size={15} />
        <input
          type="search"
          ref={search}
          value={query}
          aria-label={t("Search models")}
          placeholder={t("Search models or providers")}
          onChange={(e) => setQuery(e.target.value)}
        />
      </label>
      <div className="ai-options-scroll">
        {!query && (
          <button
            type="button"
            onClick={() => pick({ connectionRef: "", model: "" }, "none")}
          >
            {t(empty)}
          </button>
        )}
        {!query && onReset && (
          <button
            type="button"
            onClick={() => {
              onReset();
              close();
            }}
          >
            {t("Use agent default")}
          </button>
        )}
        {!defaults &&
          !query &&
          (Object.keys(roleNames) as Role[]).map((role) => {
            const p = roles?.[role];
            if (!p || !("model" in p)) return null;
            const a = accounts.find((x) => x.ref === p.connectionRef);
            const ok =
              a &&
              !reason(a) &&
              choices(a, scheduled || research, research).some(
                (m) => m.id === p.model && usable(a, m, scheduled),
              );
            return (
              <button
                type="button"
                key={role}
                disabled={!ok}
                onClick={() => a && pick(p, a.provider || "")}
              >
                <span>
                  {t(roleNames[role])}
                  <small>
                    {a ? label(a) : t("Unavailable")} · {p.model}
                    {scheduled && !eligible(a)
                      ? " · " + t("Draft only · scheduling unavailable")
                      : ""}
                  </small>
                </span>
              </button>
            );
          })}
        {rows.length ? (
          rows
        ) : (
          <p>
            {t(
              query
                ? "No matching models"
                : "Connect a provider to choose a model.",
            )}
          </p>
        )}
      </div>
      <button type="button" className="secondary" onClick={close}>
        {t("Cancel")}
      </button>
    </div>
  );
}
export function ModelPicker(props: Props) {
  const { t } = useUI();
  const { accounts } = useAccounts();
  const [open, setOpen] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  const a = accounts.find((x) => x.ref === props.pin.connectionRef);
  const m =
    a &&
    choices(a, props.scheduled || props.research, props.research).find(
      (x) => x.id === props.pin.model,
    );
  const value = props.pin.connectionRef
    ? (a ? label(a) + " · " : "") +
      (m?.name || props.pin.model || t("Choose model"))
    : t(props.empty);
  const parent = open ? trigger.current?.closest("dialog") : null;
  function close() {
    setOpen(false);
    requestAnimationFrame(() => trigger.current?.focus());
  }
  const body = open ? <ModelChoices {...props} close={close} /> : null;
  const title = t("Choose model");
  return (
    <>
      <button
        type="button"
        className="ai-model-trigger"
        ref={trigger}
        aria-label={props.reply ? t("Reply model") : undefined}
        title={props.reply}
        disabled={props.disabled}
        aria-haspopup="dialog"
        aria-expanded={open}
        onClick={() => setOpen(true)}
      >
        <span>{props.reply || value}</span>
        <ChevronDown size={15} />
      </button>
      {!!props.pin.connectionRef &&
        (!a || !m || !usable(a, m, props.scheduled) || reason(a)) && (
          <small>{t("Previous selection unavailable")}</small>
        )}
      {open &&
        (parent ? (
          createPortal(
            <div className="ai-picker-page" role="group" aria-label={title}>
              <h2>{title}</h2>
              {body}
            </div>,
            parent,
          )
        ) : (
          <Dialog
            className="wt-modal-compact ai-picker-modal"
            title={title}
            onClose={close}
          >
            {body}
          </Dialog>
        ))}
    </>
  );
}
