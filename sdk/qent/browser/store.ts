export async function indexedDBStore(
  name = "qent",
): Promise<Store & { close(): void }> {
  const db = await new Promise<IDBDatabase>((resolve, reject) => {
    const req = indexedDB.open(name, 1);
    req.onupgradeneeded = () => req.result.createObjectStore("state");
    req.onsuccess = () => resolve(req.result);
    req.onerror = () => reject(req.error);
  });
  return {
    close: () => db.close(),
    load: (key) =>
      new Promise((resolve, reject) => {
        const r = db.transaction("state").objectStore("state").get(key);
        r.onsuccess = () => resolve(r.result ?? null);
        r.onerror = () => reject(r.error);
      }),
    commit: (key, revision, value) =>
      new Promise((resolve, reject) => {
        const tx = db.transaction("state", "readwrite"),
          table = tx.objectStore("state"),
          r = table.get(key);
        let ok = false;
        r.onsuccess = () => {
          if ((r.result?.revision ?? 0) === revision) {
            table.put({ revision: revision + 1, value }, key);
            ok = true;
          }
        };
        tx.oncomplete = () => resolve(ok);
        tx.onabort = () => reject(tx.error);
      }),
  };
}
export interface Store {
  load(key: string): Promise<{ value: Uint8Array; revision: number } | null>;
  commit(key: string, revision: number, value: Uint8Array): Promise<boolean>;
}
