import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { expect, it, vi } from "vitest";
import { ClusterRecoveryModal } from "./ClusterRecoveryModal";

vi.mock("../../ui-preferences", () => ({
  useUI: () => ({ t: (key: string) => key }),
}));

it("leaves child count and roles to the authenticated backup", () => {
  const html = renderToStaticMarkup(
    createElement(ClusterRecoveryModal, {
      mode: "import",
      busy: false,
      t: (key) => key,
      onClose: () => {},
    }),
  );
  expect(html).toContain("Recovery passphrase");
  expect(html).toContain("Review wallet addresses");
  expect(html).not.toContain(">Restore Cluster</span>");
  expect(html).not.toContain('type="number"');
  expect(html).not.toContain("<select");
});

it("distinguishes an encrypted export from a verified restore", () => {
  const html = renderToStaticMarkup(
    createElement(ClusterRecoveryModal, {
      mode: "export",
      exportResult: { archive: { nextIndex: 10000 }, fingerprint: "fixture" },
      busy: false,
      t: (key) => key,
      onClose: () => {},
    }),
  );
  expect(html).toContain("Restore unverified");
  expect(html).toContain("fixture");
});

it("shows the preview when owner verification finishes after the form returns", async () => {
  const { useWalletActions } = await import("./useWalletActions");
  let preview!: ReturnType<
    typeof useWalletActions
  >["handlePreviewClusterRecovery"];
  let resume!: (token: string) => Promise<void>;
  const result = [{ address: "fixture", role: "vault" }];
  const request = vi.fn().mockResolvedValue(result);
  function Probe() {
    preview = useWalletActions({
      core: { request },
      setBusy: vi.fn(),
      setError: vi.fn(),
      t: (key: string) => key,
      runWithStepUp: async (
        action: string,
        scope: string,
        fn: typeof resume,
      ) => {
        expect([action, scope]).toEqual(["restore-preview", "*"]);
        resume = fn;
        return false;
      },
    } as unknown as Parameters<
      typeof useWalletActions
    >[0]).handlePreviewClusterRecovery;
    return null;
  }
  renderToStaticMarkup(createElement(Probe));
  const show = vi.fn();
  await preview({ archive: {}, passphrase: "fixture" }, show);
  expect(show).not.toHaveBeenCalled();
  await resume("one-shot");
  expect(show).toHaveBeenCalledWith(result);
  expect(request).toHaveBeenCalledOnce();
  expect(request.mock.calls[0][0]).toBe("wallets/clusters/preview-recovery");
});

it("discards a consumed preview when a deferred import fails without retrying it", async () => {
  const { useWalletActions } = await import("./useWalletActions");
  let restore!: ReturnType<
    typeof useWalletActions
  >["handleImportClusterRecovery"];
  let resume!: (token: string) => Promise<void>;
  const request = vi.fn().mockRejectedValue(new Error("preview consumed"));
  function Probe() {
    restore = useWalletActions({
      core: { request },
      setBusy: vi.fn(),
      setError: vi.fn(),
      t: (key: string) => key,
      runWithStepUp: async (
        action: string,
        scope: string,
        fn: typeof resume,
      ) => {
        expect([action, scope]).toEqual(["restore", "*"]);
        resume = fn;
        return false;
      },
    } as unknown as Parameters<
      typeof useWalletActions
    >[0]).handleImportClusterRecovery;
    return null;
  }
  renderToStaticMarkup(createElement(Probe));
  const reset = vi.fn();
  await restore({ archive: {}, passphrase: "fixture" }, reset);
  expect(reset).not.toHaveBeenCalled();
  await expect(resume("one-shot")).rejects.toThrow("preview consumed");
  expect(reset).toHaveBeenCalledOnce();
  expect(request).toHaveBeenCalledOnce();
});
