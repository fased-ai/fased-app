export const roleNames = {
  fast: "Fast / Background",
  chat: "Chat / Code",
  deep: "Deep Review",
};
export type Role = keyof typeof roleNames;
export type Pin = { connectionRef: string; model: string };
export type Choice = Pin | { ask: true };
export type Roles = Partial<Record<Role, Choice>>;

// Select whole bindings. Never combine a thread model with another account.
export function pickRoute(
  roles: Roles | undefined,
  role: Role,
  ...choices: (Pin | undefined)[]
): Choice | undefined {
  return (
    choices.find((p) => p?.connectionRef && p.connectionRef !== "auto") ??
    roles?.[role]
  );
}
