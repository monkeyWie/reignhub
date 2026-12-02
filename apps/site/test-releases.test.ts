import { test } from "node:test";
import assert from "node:assert/strict";
import { parseReleases, releasesURL } from "./lib/releases";
import {
  D1ReleaseStore,
  ReleaseService,
  type ReleaseRow,
  type ReleaseStore,
} from "./lib/release-cache";
import { DatabaseSync } from "node:sqlite";
import { readFileSync } from "node:fs";
import type { D1Database } from "@cloudflare/workers-types";

function fixture(version = "0.1.0-rc.1") {
  const tag = "v" + version;
  const names = [
    "macos-arm64.dmg",
    "macos-x64.dmg",
    "windows-x64-setup.exe",
    "windows-arm64-setup.exe",
    "linux-x64.deb",
    "linux-x64.pkg.tar.gz",
    "linux-x64.AppImage",
    "linux-arm64.deb",
    "linux-arm64.pkg.tar.gz",
    "linux-arm64.AppImage",
    "android-arm64.apk",
    "ios-unsigned.ipa",
  ];
  return {
    tag_name: tag,
    draft: false,
    prerelease: true,
    published_at: "2026-11-14T00:00:00Z",
    assets: [
      ...names.map((name) => `reignhub-${version}-${name}`),
      "SHA256SUMS",
    ].map((name) => ({
      name,
      size: 12345678,
      browser_download_url: `${releasesURL}/download/${tag}/${name}`,
    })),
  };
}
class MemoryStore implements ReleaseStore {
  row: ReleaseRow = { body: null, etag: null, checked_at: 0, refresh_after: 0 };
  token: string | null = null;
  until = 0;
  async read() {
    return { ...this.row };
  }
  async acquire(now: number, token: string) {
    if (this.row.refresh_after > now || this.until > now) return false;
    this.until = now + 20;
    this.token = token;
    this.row.refresh_after = now + 3600;
    return true;
  }
  async save(token: string, row: ReleaseRow) {
    if (token === this.token) {
      this.row = { ...row };
      this.until = 0;
      this.token = null;
    }
  }
}
test("the native Worker fetch function is called with the global receiver", async () => {
  const nativeLikeFetch = async function (this: unknown) {
    assert.equal(this, globalThis);
    return Response.json([fixture()]);
  };
  const service = new ReleaseService(
    new MemoryStore(),
    nativeLikeFetch,
    () => 10000,
  );
  assert.equal((await service.get()).release?.assets.length, 12);
});
test("published release assets match every CI client platform, excluding untrusted URLs and development signatures", () => {
  const release = fixture();
  release.assets.push({
    name: "reignhub-0.1.0-rc.1-android-arm64-debug.apk",
    size: 12,
    browser_download_url: `${releasesURL}/download/v0.1.0-rc.1/debug.apk`,
  });
  release.assets.push({
    name: "reignhub-0.1.0-rc.1-windows-x64-setup.exe",
    size: 123,
    browser_download_url: "https://malicious.test/download.exe",
  });
  for (const suffix of [
    "windows-x64.zip",
    "macos-arm64.tar.gz",
    "macos-arm64.deb",
  ]) {
    const name = `reignhub-0.1.0-rc.1-${suffix}`;
    release.assets.push({
      name,
      size: 123,
      browser_download_url: `${releasesURL}/download/v0.1.0-rc.1/${name}`,
    });
  }
  const parsed = parseReleases([release])!;
  assert.equal(parsed.version, "0.1.0-rc.1");
  assert.equal(parsed.assets.length, 12);
  assert.equal(
    parsed.assets.find((a) => a.platform === "windows")?.format,
    "exe",
  );
  assert.deepEqual(
    new Set(
      parsed.assets.filter((a) => a.platform === "linux").map((a) => a.format),
    ),
    new Set(["deb", "arch", "appimage"]),
  );
  assert.ok(parsed.checksumsURL?.endsWith("/SHA256SUMS"));
  assert.ok(
    parsed.assets.every((a) =>
      a.url.startsWith("https://github.com/monkeyWie/reignhub/releases/download/"),
    ),
  );
  const draft = { ...fixture("0.2.0"), draft: true };
  assert.equal(parseReleases([draft, release])?.version, "0.1.0-rc.1");
  assert.equal(parseReleases([]), null);
  assert.throws(() => parseReleases({ message: "rate limit" }));
});
test("one upstream lookup for a burst of requests, including across isolated Worker services", async () => {
  const store = new MemoryStore();
  let requests = 0;
  const fetcher: typeof fetch = async () => {
    requests++;
    await new Promise((r) => setTimeout(r, 10));
    return Response.json([fixture()], { headers: { etag: '"v1"' } });
  };
  const services = Array.from(
    { length: 20 },
    () => new ReleaseService(store, fetcher, () => 10000),
  );
  await Promise.all(
    Array.from({ length: 500 }, (_, i) => services[i % services.length].get()),
  );
  assert.equal(requests, 1);
  for (const service of services)
    assert.equal(
      (await new ReleaseService(store, fetcher, () => 10001).get()).release
        ?.version,
      "0.1.0-rc.1",
    );
  assert.equal(requests, 1);
});
test("ETag revalidation refreshes the shared snapshot without redownloading metadata", async () => {
  const store = new MemoryStore();
  let now = 10000,
    count = 0;
  const service = new ReleaseService(
    store,
    async (_url, options) => {
      count++;
      if (count === 1)
        return Response.json([fixture()], { headers: { etag: '"v1"' } });
      assert.equal(
        (options?.headers as Record<string, string>)["If-None-Match"],
        '"v1"',
      );
      return new Response(null, { status: 304 });
    },
    () => now,
  );
  await service.get();
  now += 3601;
  const tasks: Promise<unknown>[] = [];
  const stale = await service.get((task) => tasks.push(task));
  assert.equal(stale.stale, true);
  await Promise.all(tasks);
  const next = await service.get();
  assert.equal(count, 2);
  assert.equal(next.stale, false);
  assert.equal(next.release?.assets.length, 12);
});
test("429 respects GitHub's reset time and serves the last working downloads throughout the outage", async () => {
  const store = new MemoryStore();
  let now = 10000,
    requests = 0;
  const service = new ReleaseService(
    store,
    async () => {
      requests++;
      return requests === 1
        ? Response.json([fixture()])
        : Response.json(
            {},
            {
              status: 429,
              headers: { "x-ratelimit-reset": "20000", "retry-after": "120" },
            },
          );
    },
    () => now,
  );
  await service.get();
  now = 14000;
  const tasks: Promise<unknown>[] = [];
  assert.equal((await service.get((task) => tasks.push(task))).stale, true);
  await Promise.all(tasks);
  now = 17000;
  assert.equal((await service.get()).release?.version, "0.1.0-rc.1");
  assert.equal(requests, 2);
  assert.equal(store.row.refresh_after, 20000);
});
test("network and malformed-response failures keep a cached release, cold failures are negatively cached", async () => {
  for (const fail of [
    async () => {
      throw new Error("offline");
    },
    async () => Response.json({ unexpected: true }),
  ]) {
    const store = new MemoryStore();
    let count = 0;
    const fetcher: typeof fetch = async () => {
      count++;
      return fail();
    };
    const cold = new ReleaseService(store, fetcher, () => 10000);
    assert.equal((await cold.get()).release, null);
    assert.equal(
      (await new ReleaseService(store, fetcher, () => 10030).get()).checkedAt,
      null,
    );
    assert.equal(count, 1);
    store.row = {
      ...store.row,
      body: JSON.stringify(parseReleases([fixture()])),
      checked_at: 5000,
      refresh_after: 0,
    };
    assert.equal(
      (await new ReleaseService(store, fetcher, () => 11000).get()).release
        ?.assets.length,
      12,
    );
  }
});
test("actual SQLite schema enforces leases and rejects stale lease writers", async () => {
  const db = new DatabaseSync(":memory:");
  db.exec(
    readFileSync(
      new URL(
        "../../packages/worker-core/migrations/0001_initial.sql",
        import.meta.url,
      ),
      "utf8",
    ),
  );
  // Execute exactly the SQL used by the D1 adapter against real SQLite.
  const binding = {
    prepare(sql: string) {
      return {
        bind(...values: (string | number | null)[]) {
          return {
            async first() {
              return db.prepare(sql).get(...values) ?? null;
            },
            async run() {
              return db.prepare(sql).run(...values);
            },
          };
        },
      };
    },
  } as unknown as D1Database;
  const store = new D1ReleaseStore(binding);
  assert.equal((await store.read()).body, null);
  assert.equal(await store.acquire(10000, "first"), true);
  assert.equal(await store.acquire(10001, "other"), false);
  assert.equal(await store.acquire(10021, "newer"), false);
  assert.equal(await store.acquire(13601, "newer"), true);
  await store.save("first", {
    body: "old",
    etag: null,
    checked_at: 10000,
    refresh_after: 20000,
  });
  assert.equal((await store.read()).body, null);
  await store.save("newer", {
    body: "new",
    etag: '"etag"',
    checked_at: 13601,
    refresh_after: 20000,
  });
  assert.equal((await store.read()).body, "new");
  assert.equal(await store.acquire(13602, "extra"), false);
  db.close();
});

test("persistent snapshots never block on GitHub; attempts are globally spaced by at least an hour", async () => {
  const store = new MemoryStore();
  let now = 10000,
    requests = 0;
  let releaseGate!: () => void;
  const gate = new Promise<void>((resolve) => {
    releaseGate = resolve;
  });
  const service = new ReleaseService(
    store,
    async () => {
      requests++;
      if (requests > 1) await gate;
      return Response.json([fixture(requests === 1 ? "0.1.0" : "0.2.0")]);
    },
    () => now,
  );
  assert.equal((await service.get()).release?.version, "0.1.0");
  now = 13599;
  for (let i = 0; i < 100; i++)
    assert.equal(
      (
        await new ReleaseService(
          store,
          async () => {
            throw Error("must not fetch before one hour");
          },
          () => now,
        ).get()
      ).release?.version,
      "0.1.0",
    );
  assert.equal(requests, 1);
  now = 13601;
  const tasks: Promise<unknown>[] = [];
  // The upstream gate stays closed: a stale cached response must still resolve.
  const stale = await service.get((task) => tasks.push(task));
  assert.equal(stale.release?.version, "0.1.0");
  assert.equal(stale.stale, true);
  assert.equal(tasks.length, 1);
  releaseGate();
  await Promise.all(tasks);
  assert.equal((await service.get()).release?.version, "0.2.0");
  assert.equal(requests, 2);
});

test("cold-cache failures do not retry from new isolates within one hour", async () => {
  const store = new MemoryStore();
  let requests = 0;
  const fetcher: typeof fetch = async () => {
    requests++;
    return new Response(null, { status: 503 });
  };
  await new ReleaseService(store, fetcher, () => 10000).get();
  for (const now of [10001, 10300, 12000, 13599])
    await new ReleaseService(store, fetcher, () => now).get();
  assert.equal(requests, 1);
  await new ReleaseService(store, fetcher, () => 13600).get();
  assert.equal(requests, 2);
});
