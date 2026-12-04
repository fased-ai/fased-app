import { existsSync } from "node:fs";
import { readdir, readFile, unlink, writeFile } from "node:fs/promises";
import { extname, join, relative, resolve } from "node:path";
import { gunzipSync, gzipSync } from "node:zlib";
import { defineConfig } from "vitest/config";
import react from "@vitejs/plugin-react";
import type { Plugin } from "vite";
import { catalog, trCatalog } from "./web/src/ui-language-catalog";

const localeSlotByCode = { ru: 0, es: 1, zh: 2, ko: 3 } as const;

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
      const code = id.slice(resolvedPrefix.length);
      if (code === "tr") {
        return `export const locale = ${JSON.stringify(trCatalog)};`;
      }
      const slot = localeSlotByCode[code as keyof typeof localeSlotByCode];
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
    configurePreviewServer(server) {
      const mimeByExt: Record<string, string> = {
        ".js": "text/javascript; charset=utf-8",
        ".mjs": "text/javascript; charset=utf-8",
        ".css": "text/css; charset=utf-8",
        ".svg": "image/svg+xml",
        ".json": "application/json; charset=utf-8",
        ".txt": "text/plain; charset=utf-8",
      };
      server.middlewares.use(async (req, res, next) => {
        if (req.method !== "GET" && req.method !== "HEAD") {
          next();
          return;
        }
        const rawPath = (req.url || "/").split("?")[0] || "/";
        const relPath = rawPath.replace(/^\/+/, "");
        if (!relPath || relPath.includes("\0")) {
          next();
          return;
        }
        const gzPath = resolve(outDir, `${relPath}.gz`);
        const relCheck = relative(outDir, gzPath);
        if (
          relCheck.startsWith("..") ||
          !existsSync(gzPath) ||
          existsSync(resolve(outDir, relPath))
        ) {
          next();
          return;
        }
        const ext = extname(relPath).toLowerCase();
        const ct = mimeByExt[ext];
        if (!ct) {
          next();
          return;
        }
        try {
          const gz = await readFile(gzPath);
          const ae = String(req.headers["accept-encoding"] || "").toLowerCase();
          const sendGzip = ae.includes("gzip") && !ae.includes("gzip;q=0");
          res.setHeader("Content-Type", ct);
          res.setHeader("Vary", "Accept-Encoding");
          if (sendGzip) {
            res.setHeader("Content-Encoding", "gzip");
            res.setHeader("Content-Length", String(gz.length));
            if (req.method === "HEAD") {
              res.end();
              return;
            }
            res.end(gz);
            return;
          }
          const plain = gunzipSync(gz);
          res.setHeader("Content-Length", String(plain.length));
          if (req.method === "HEAD") {
            res.end();
            return;
          }
          res.end(plain);
        } catch {
          next();
        }
      });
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
