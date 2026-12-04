import { readdir, readFile, unlink, writeFile } from "node:fs/promises";
import { extname, join, resolve } from "node:path";
import { gzipSync } from "node:zlib";
import { defineConfig } from "vitest/config";
import react from "@vitejs/plugin-react";
import type { Plugin } from "vite";
import { catalog } from "./web/src/ui-language-catalog";

const localeSlotByCode = { ru: 0, es: 1, zh: 2, ko: 3 } as const;
type NonEnglishLocale = keyof typeof localeSlotByCode;

function splitLocaleCatalogPlugin(): Plugin {
  const virtualPrefix = "virtual:fased-locale/";
  const resolvedPrefix = `\0${virtualPrefix}`;
  return {
    name: "fased-split-locale-catalog",
    resolveId(id) {
      if (id.startsWith(virtualPrefix)) {
        return `\0${id}`;
      }
      return undefined;
    },
    load(id) {
      if (!id.startsWith(resolvedPrefix)) {
        return undefined;
      }
      const code = id.slice(resolvedPrefix.length) as NonEnglishLocale;
      const slot = localeSlotByCode[code];
      if (slot === undefined) {
        throw new Error(`Unsupported locale module: ${code}`);
      }
      const out: Record<string, string> = {};
      for (const [key, row] of Object.entries(catalog)) {
        out[key] = row[slot];
      }
      return `export const locale = ${JSON.stringify(out)};`;
    },
  };
}

const precompressExtensions = new Set([".js", ".css", ".svg", ".json", ".txt"]);

function precompressEmbeddedDist(): Plugin {
  let outDir = resolve(process.cwd(), "dist");
  async function compressDir(dir: string): Promise<void> {
    const entries = await readdir(dir, { withFileTypes: true });
    for (const entry of entries) {
      const fullPath = join(dir, entry.name);
      if (entry.isDirectory()) {
        await compressDir(fullPath);
        continue;
      }
      if (!entry.isFile() || entry.name === "index.html") {
        continue;
      }
      if (!precompressExtensions.has(extname(entry.name).toLowerCase())) {
        continue;
      }
      const raw = await readFile(fullPath);
      if (raw.length < 1024) {
        continue;
      }
      const gz = gzipSync(raw, { level: 9 });
      if (gz.length < raw.length) {
        await writeFile(`${fullPath}.gz`, gz);
        await unlink(fullPath);
      }
    }
  }
  return {
    name: "fased-precompress-dist",
    apply: "build",
    configResolved(cfg) {
      outDir = resolve(cfg.root, cfg.build.outDir);
    },
    async closeBundle() {
      await compressDir(outDir);
    },
  };
}

export default defineConfig({
  plugins: [react(), splitLocaleCatalogPlugin(), precompressEmbeddedDist()],
  root: "web",
  server: { host: "127.0.0.1", port: 5173, strictPort: true },
  build: {
    outDir: "../dist",
    emptyOutDir: true,
    rolldownOptions: {
      output: {
        codeSplitting: {
          groups: [
            {
              name: "react-vendor",
              test: /node_modules[\\/](?:react|react-dom|scheduler)[\\/]/,
            },
            {
              name: "charts-vendor",
              test: /node_modules[\\/](?:lightweight-charts|fancy-canvas)[\\/]/,
            },
            {
              name: "icons-vendor",
              test: /node_modules[\\/]lucide-react[\\/]/,
            },
          ],
        },
      },
    },
  },
  test: {
    include: ["src/**/*.test.ts"],
    setupFiles: ["./src/test-setup.ts"],
    reporters: ["default", "json"],
    outputFile: "../.evidence/unit-results.json",
  },
});
