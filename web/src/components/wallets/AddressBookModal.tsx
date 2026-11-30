import { useState, type FormEvent } from "react";
import { Plus, ShieldCheck, Trash2 } from "../../icons";
import { Dialog } from "../shared";
import {
  deleteAddressBookEntry,
  upsertAddressBookEntry,
  type AddressBookEntry,
  type CoreRequestOnly,
} from "../../wallets";
import { shortAddress } from "./wallet-helpers";

export function AddressBookModal({
  core,
  entries,
  t,
  onChanged,
  onClose,
}: {
  core: CoreRequestOnly;
  entries: AddressBookEntry[];
  t: (key: string) => string;
  onChanged: (next: AddressBookEntry[]) => void;
  onClose: () => void;
}) {
  const [label, setLabel] = useState("");
  const [address, setAddress] = useState("");
  const [chain, setChain] = useState<"solana" | "evm" | "hyperliquid">(
    "solana",
  );
  const [category, setCategory] = useState<
    "vault" | "exchange" | "whale" | "contact"
  >("vault");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  async function handleAdd(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      const res = await upsertAddressBookEntry(core, {
        label: label.trim(),
        address: address.trim(),
        chain,
        category,
        verified: true,
      });
      const filtered = entries.filter((x) => x.id !== res.entry.id);
      onChanged([...filtered, res.entry]);
      setLabel("");
      setAddress("");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not save contact");
    } finally {
      setBusy(false);
    }
  }

  async function handleDelete(id: string) {
    setBusy(true);
    setError("");
    try {
      await deleteAddressBookEntry(core, id);
      onChanged(entries.filter((x) => x.id !== id));
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not delete entry");
    } finally {
      setBusy(false);
    }
  }

  return (
    <Dialog title={t("Address Book")} onClose={onClose} wide>
      <div className="wt-wmodal-stack">
        {error && <div className="wt-notice-err">{error}</div>}
        <form className="wt-wform" onSubmit={(e) => void handleAdd(e)}>
          <div className="wt-wform-row2">
            <label className="wt-field">
              <span>{t("Label")}</span>
              <input
                value={label}
                onChange={(e) => setLabel(e.target.value)}
                placeholder="@ledger-vault"
                required
              />
            </label>
            <label className="wt-field">
              <span>{t("Category")}</span>
              <select
                value={category}
                onChange={(e) =>
                  setCategory(
                    e.target.value as
                      "vault" | "exchange" | "whale" | "contact",
                  )
                }
              >
                <option value="vault">{t("Vault")}</option>
                <option value="exchange">{t("Exchange")}</option>
                <option value="whale">{t("Whale")}</option>
                <option value="contact">{t("Contact")}</option>
              </select>
            </label>
          </div>
          <div className="wt-wform-row2">
            <label className="wt-field">
              <span>{t("Address")}</span>
              <input
                value={address}
                onChange={(e) => {
                  const val = e.target.value;
                  setAddress(val);
                  if (val.trim().startsWith("0x")) setChain("hyperliquid");
                  else setChain("solana");
                }}
                placeholder={t("Solana Base58 or 0x EVM address")}
                required
              />
            </label>
            <label className="wt-field">
              <span>{t("Network")}</span>
              <select
                value={chain}
                onChange={(e) =>
                  setChain(e.target.value as "solana" | "evm" | "hyperliquid")
                }
              >
                <option value="solana">Solana</option>
                <option value="hyperliquid">Hyperliquid</option>
                <option value="evm">EVM</option>
              </select>
            </label>
          </div>
          <button type="submit" className="wt-btn-rose" disabled={busy}>
            <Plus size={14} aria-hidden="true" />
            <span>{t("Save verified address")}</span>
          </button>
        </form>

        <div className="wt-wtable-wrap">
          {entries.length === 0 ? (
            <div className="wt-wempty-inline">
              {t("No saved addresses yet")}
            </div>
          ) : (
            <table className="wt-wtable">
              <thead>
                <tr>
                  <th>{t("Label")}</th>
                  <th>{t("Address")}</th>
                  <th>{t("Category")}</th>
                  <th />
                </tr>
              </thead>
              <tbody>
                {entries.map((entry) => (
                  <tr key={entry.id}>
                    <td>
                      <span className="wt-winline-badge">
                        {entry.verified && (
                          <ShieldCheck size={13} aria-hidden="true" />
                        )}
                        <strong>{entry.label}</strong>
                      </span>
                    </td>
                    <td className="f-mono" title={entry.address}>
                      {shortAddress(entry.address, 6, 6)}
                    </td>
                    <td>
                      <span className="f-pill">{entry.category}</span>
                    </td>
                    <td className="wt-wcell-right">
                      <button
                        type="button"
                        className="f-icon-btn"
                        aria-label={t("Remove")}
                        disabled={busy}
                        onClick={() => void handleDelete(entry.id)}
                      >
                        <Trash2 size={13} aria-hidden="true" />
                      </button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
        </div>
      </div>
    </Dialog>
  );
}
