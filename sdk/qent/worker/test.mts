import { unstable_dev } from "wrangler";
import { spawn } from "node:child_process";
import { URL, fileURLToPath } from "node:url";
import { once } from "node:events";
import { createServer } from "node:net";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
process.chdir(fileURLToPath(new URL(".", import.meta.url)));
const listener = createServer();
listener.listen(0, "127.0.0.1");
await once(listener, "listening");
const addr = listener.address();
if (!addr || typeof addr === "string") throw Error("unavailable listener");
const port = addr.port;
listener.close();
await once(listener, "close");
const dir = await mkdtemp(join(tmpdir(), "qent-"));
const worker = await unstable_dev("index.ts", {
  config: "wrangler.jsonc",
  local: true,
  port: 0,
  persistTo: dir,
  vars: { ALLOWED_ORIGINS: "http://127.0.0.1:" + port },
  experimental: { disableExperimentalWarning: true },
});
try {
  const server = "http://" + worker.address + ":" + worker.port;
  const child = spawn(
    "go",
    [
      "test",
      "-count=1",
      "-timeout=100s",
      "-v",
      "-run",
      "TestExternal|TestBrowser",
      ".",
    ],
    {
      cwd: "..",
      stdio: "inherit",
      env: {
        ...process.env,
        GOWORK: "off",
        QENT_TEST_SERVER: server,
        QENT_BROWSER_SERVER: server,
        QENT_BROWSER_PORT: String(port),
      },
    },
  );
  const [code] = await once(child, "exit");
  process.exitCode = code ?? 1;
} finally {
  await worker.stop();
  await rm(dir, { recursive: true, force: true });
}
