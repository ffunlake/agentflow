import { build } from "esbuild";
import { mkdir, copyFile } from "node:fs/promises";
await mkdir("dist/renderer", { recursive: true });
await Promise.all([
  build({
    entryPoints: ["electron/main.ts", "electron/preload.ts"],
    outdir: "dist/electron",
    outExtension: { ".js": ".cjs" },
    bundle: true,
    platform: "node",
    target: "node22",
    external: ["electron"],
    sourcemap: true,
  }),
  build({
    entryPoints: ["src/main.tsx"],
    outfile: "dist/renderer/app.js",
    bundle: true,
    platform: "browser",
    target: "chrome140",
    sourcemap: true,
    define: { "process.env.NODE_ENV": '"production"' },
  }),
  copyFile("index.html", "dist/renderer/index.html"),
]);
