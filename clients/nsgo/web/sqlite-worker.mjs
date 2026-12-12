import SQLiteModule from "@journeyapps/wa-sqlite/dist/wa-sqlite-async.mjs";
import * as SQLite from "@journeyapps/wa-sqlite";
import { IDBBatchAtomicVFS } from "@journeyapps/wa-sqlite/src/examples/IDBBatchAtomicVFS.js";

async function initialize() {
  const module = await SQLiteModule({
    locateFile: () =>
      new URL("./wa-sqlite-async.wasm", self.location.href).href,
  });
  const api = SQLite.Factory(module);
  const vfs = await IDBBatchAtomicVFS.create("reignhub-sqlite", module);
  api.vfs_register(vfs, true);
  const db = await api.open_v2("reignhub.db");
  await api.exec(
    db,
    "PRAGMA foreign_keys=ON; PRAGMA journal_mode=DELETE; PRAGMA temp_store=MEMORY;",
  );
  return { api, db };
}

// Go's database/sql pool grants exactly one in-flight request per worker.
let ready;
self.onmessage = async ({ data: { sql, args } }) => {
  try {
    const { api, db } = await (ready ??= initialize());
    const rows = [];
    let columns = [];
    for await (const stmt of api.statements(db, sql)) {
      if (args.length !== api.bind_parameter_count(stmt))
        throw Error("SQLite parameter count");
      api.bind_collection(
        stmt,
        args.map((a) => (a?.int64 !== undefined ? BigInt(a.int64) : a)),
      );
      columns = api.column_names(stmt);
      while ((await api.step(stmt)) === SQLite.SQLITE_ROW) {
        rows.push(
          api
            .row(stmt)
            .map((v) => (typeof v === "bigint" ? { int64: v.toString() } : v)),
        );
      }
    }
    self.postMessage({
      columns,
      rows,
      changes: api.changes(db),
      id: String(api.last_insert_id(db)),
    });
  } catch (e) {
    self.postMessage({ error: String(e.message || "SQLite worker failed") });
  }
};
