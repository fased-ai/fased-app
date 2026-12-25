import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { ProviderList } from "./ProviderList";
import type { ProviderSetup } from "./useProviderSetup";
function list(search = "") {
  const providers = ["openai", "anthropic", "google", "other", "local"].map(
    (id) => ({ id, name: id }),
  );
  const providerSetup = {
    uiText: (s: string) => s,
    search,
    selectionChosen: {},
    root: {
      catalog: { providers },
      connections: [
        {
          provider: "openai",
          ref: "one",
          name: "Personal",
          authMethod: "cli",
          binary: "codex",
        },
      ],
    },
  } as unknown as ProviderSetup;
  return renderToStaticMarkup(
    createElement(ProviderList, { embedded: true, providerSetup }),
  );
}
it("shows primary connections once and exposes the complete catalog without dropdowns", () => {
  const html = list();
  expect(html).not.toMatch(/<details|>Accounts<|>Add provider</);
  expect(html).toContain('aria-label="Add provider"');
  expect(html).toContain("Personal");
  expect(html).toContain("Google AI");
  expect(html).toContain("Claude");
  expect(html).toContain("Local AI");
  expect(html).toContain('data-provider="other"');
  expect(list("other")).toContain('data-provider="other"');
  expect(list("chatgpt")).toContain('data-account="one"');
});
