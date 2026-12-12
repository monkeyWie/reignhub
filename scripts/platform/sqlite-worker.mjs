import { build } from "esbuild";
import { copyFileSync, existsSync, readFileSync, writeFileSync } from "node:fs";
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
const root = fileURLToPath(new URL("../../", import.meta.url));
const base = resolve(process.argv[2]);
const version =
  process.env.REIGNHUB_BUILD_VERSION ||
  readFileSync(join(root, "clients/nsgo/nsgo.yaml"), "utf8").match(
    /^version:\s*([0-9.]+)\s*$/m,
  )[1];
const dir = join(base, `ReignHub-${version}-web`);
if (!existsSync(join(dir, "nsgo.json")))
  throw Error("Missing Web build directory");
await build({
  entryPoints: [join(root, "clients/nsgo/web/sqlite-worker.mjs")],
  format: "esm",
  platform: "browser",
  bundle: true,
  minify: true,
  outfile: join(dir, "sqlite-worker.mjs"),
});
const pkg = join(root, "node_modules/@journeyapps/wa-sqlite");
copyFileSync(
  join(pkg, "dist/wa-sqlite-async.wasm"),
  join(dir, "wa-sqlite-async.wasm"),
);
copyFileSync(join(pkg, "LICENSE"), join(dir, "wa-sqlite-LICENSE.txt"));
const name = `reignhub-${version}-web.zip`;
const archive = join(base, "releases", name);
if (existsSync(archive)) {
  execFileSync(
    "zip",
    [
      "-q",
      archive,
      "sqlite-worker.mjs",
      "wa-sqlite-async.wasm",
      "wa-sqlite-LICENSE.txt",
    ],
    { cwd: dir },
  );
  const digest = createHash("sha256")
    .update(readFileSync(archive))
    .digest("hex");
  writeFileSync(archive + ".sha256", digest + "  " + name + "\n");
}
