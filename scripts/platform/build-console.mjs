import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import {
  cpSync,
  existsSync,
  mkdirSync,
  readFileSync,
  readdirSync,
  rmSync,
  statSync,
  writeFileSync,
} from "node:fs";
import { fileURLToPath } from "node:url";
import { join } from "node:path";

const root = fileURLToPath(new URL("../../", import.meta.url));
const output = join(root, "build/nsgo-console");
const selfHosted = process.argv.includes("--self-hosted");
const publicDir = join(
  root,
  selfHosted ? "build/self-hosted-assets" : "apps/site/public",
);
if (selfHosted) rmSync(publicDir, { recursive: true, force: true });
const assets = join(publicDir, "assets/chat");
const version =
  process.env.VERSION ||
  readFileSync(join(root, "clients/nsgo/nsgo.yaml"), "utf8").match(
    /^version:\s*([0-9.]+)\s*$/m,
  )[1];
mkdirSync(output, { recursive: true });
const result = spawnSync(
  "sh",
  ["scripts/build.sh", "web", "-output", output, "-version", version],
  {
    cwd: root,
    stdio: "inherit",
    env: process.env,
  },
);
if (result.status !== 0) process.exit(result.status ?? 1);
const built = join(output, `ReignHub-${version}-web`);
if (!existsSync(join(built, "nsgo.json")))
  throw new Error("NSGo did not produce the Web manifest");
const config = JSON.parse(readFileSync(join(built, "nsgo.json"), "utf8"));
rmSync(assets, { recursive: true, force: true });
mkdirSync(assets, { recursive: true });
// NSGo owns the manifest, splitting, compression and loader. Static hosts
// serve its client-decoded gzip copies only. Raw data can exceed CF's 25 MiB.
const { boot, data, lazy } = config.wasmChunks;
const modules = [config, ...boot, ...Object.values(lazy ?? {})];
const chunks = [...modules.map((m) => m.wasmGzip), ...data.map((d) => d.gzip)];
for (const file of [
  "nsgo.json",
  config.loader,
  config.exec,
  config.worker,
  ...Object.values(config.resources ?? {}),
  ...chunks,
  "sqlite-worker.mjs",
  "wa-sqlite-async.wasm",
  "wa-sqlite-LICENSE.txt",
]) {
  cpSync(join(built, file), join(assets, file));
}
const css = readFileSync(
  join(root, "apps/site/components/console-loading.css"),
);
const cssFile =
  "loading." +
  createHash("sha256").update(css).digest("hex").slice(0, 10) +
  ".css";
writeFileSync(join(assets, cssFile), css);
cpSync(join(root, "apps/site/app/icon.png"), join(assets, "icon.png"));
const html = readFileSync(join(root, "clients/nsgo/web/index.html"), "utf8")
  .replace("__LOADER__", config.loader)
  .replace("__PRIMARY__", config.wasmGzip)
  .replace("__LOADING_CSS__", cssFile)
  .replace(
    "__NSGO_CONFIG__",
    JSON.stringify(config).replaceAll("<", "\\u003c"),
  );
writeFileSync(join(assets, "index.html"), html);
const headers = readdirSync(assets)
  .filter((file) => /\.[0-9a-f]{10}\./.test(file))
  .map(
    (file) =>
      `/assets/chat/${file}\n  Cache-Control: public, max-age=31536000, immutable\n`,
  )
  .join("\n");
writeFileSync(
  join(publicDir, "_headers"),
  headers +
    "\n/assets/chat/nsgo.json\n  Cache-Control: no-cache\n\n/assets/chat/index.html\n  Cache-Control: no-cache\n",
);
for (const file of readdirSync(assets)) {
  if (statSync(join(assets, file)).size > 25 * 1024 * 1024)
    throw new Error(`CF asset exceeds 25 MiB: ${file}`);
}
const bytes = chunks.reduce(
  (sum, file) => sum + statSync(join(assets, file)).size,
  0,
);
console.log(
  `NSGo console: ${modules.length} modules, ${data.length} data chunks, ${(bytes / 1048576).toFixed(2)} MiB gzip`,
);
