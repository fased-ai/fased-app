// Generate a Go test overlay only. The installed Tasks writer has no timing hooks.
// Run from the repository root, passing an empty disposable directory.
import { readFileSync, readdirSync, writeFileSync } from "node:fs";
import { resolve } from "node:path";

const out = resolve(process.argv[2] || ".");
if (readdirSync(out).length)
  throw new Error("Expected an empty scratch directory");
const store = resolve("internal/tasks/store.go");
const test = resolve("internal/core/workflow_latency_linux_test.go");
const source = readFileSync(store, "utf8");
const start = source.indexOf("func (s *Store) recordRun(");
const end = source.indexOf("\nfunc ", start + 1);
if (start < 0 || end < 0) throw new Error("Cannot locate receipt transaction");
const receipt = source.slice(start, end);
if (!receipt.includes("tx.Commit()"))
  throw new Error("No receipt commit found");

const writer =
  source.slice(0, start) +
  receipt.replaceAll("tx.Commit()", "measureReceiptCommit(tx, run.ID)") +
  source.slice(end) +
  `
var ReceiptCommitSamples sync.Map
type ReceiptTiming struct { Start time.Time; Duration time.Duration }

func measureReceiptCommit(tx *sql.Tx, id string) error {
 start := time.Now()
 err := tx.Commit()
 elapsed := time.Since(start)
 if _, duplicate := ReceiptCommitSamples.LoadOrStore(id, ReceiptTiming{start, elapsed}); duplicate {
  panic("duplicate receipt commit in budget test")
 }
 return err
}
`;

const hook =
  "var receiptCommitSample func(string) (time.Time, time.Duration, bool)";
const fixture = readFileSync(test, "utf8");
if (!fixture.includes(hook)) throw new Error("Missing workflow timer hook");
const measured = fixture.replace(
  hook,
  `var receiptCommitSample = func(id string) (time.Time, time.Duration, bool) {
 sample, ok := tasks.ReceiptCommitSamples.LoadAndDelete(id)
 if !ok { return time.Time{}, 0, false }
 timing := sample.(tasks.ReceiptTiming)
 return timing.Start, timing.Duration, true
}`,
);
const Replace = {};
for (const [path, name, code] of [
  [store, "store.go", writer],
  [test, "workflow_latency_linux_test.go", measured],
]) {
  Replace[path] = resolve(out, name);
  writeFileSync(Replace[path], code, { flag: "wx" });
}
writeFileSync(resolve(out, "overlay.json"), JSON.stringify({ Replace }), {
  flag: "wx",
});
