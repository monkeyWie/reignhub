import { open, indexedDBStore, webRTC } from "../../browser/index.js";
const report = (body: string) => fetch("/report", { method: "POST", body });
try {
  Reflect.deleteProperty(globalThis, "WebAssembly");
  const store = await indexedDBStore(),
    server = await (await fetch("/endpoint")).text();
  let old = "";
  for (const [mode, security] of [
    ["relay", "transport"],
    ["direct", "transport"],
    ["auto", "transport"],
    ["direct", "always"],
  ] as const) {
    const providers =
      mode === "auto" ? [webRTC(), webRTC({ id: "other" })] : undefined;
    const n = await open({ server, mode, store, security, providers });
    if (old && n.id !== old) throw Error("lost identity");
    old = n.id;
    const peer = await (
      await fetch("/pair?id=" + n.id, { method: "POST" })
    ).text();
    if (mode === "relay") await n.pair(peer);
    const c = await n.dial(peer, "echo");
    if (c.provider !== (mode !== "direct" ? "websocket" : "webrtc"))
      throw Error("wrong transport");
    if (
      c.protection !==
      (mode === "direct" && security === "transport"
        ? "transport"
        : "webcrypto")
    )
      throw Error("wrong protection");
    await c.write(new TextEncoder().encode("hello"));
    if (new TextDecoder().decode(await c.read()) !== "hello")
      throw Error("echo");
    let other = await n.dial(peer, "echo");
    if (mode === "auto") {
      for (let i = 0; i < 100 && other.provider !== "webrtc"; i++) {
        await other.close();
        await new Promise((r) => setTimeout(r, 30));
        other = await n.dial(peer, "echo");
      }
      if (other.provider !== "webrtc" || other.protection !== "transport")
        throw Error("no upgrade");
    }
    const canceled = AbortSignal.abort();
    if (
      await n.dial(peer, "echo", canceled).then(
        () => true,
        () => false,
      )
    )
      throw Error("canceled operation");

    const data = Uint8Array.from({ length: 600000 }, (_, i) => i & 255);
    const transfer = c.write(data);
    await other.write(Uint8Array.of(13));
    if ((await other.read())[0] !== 13) throw Error("shared channel");
    for (let i = 0; i < data.length;) {
      const block = await c.read();
      for (const x of block)
        if (x !== data[i++]) throw Error("corrupt payload");
    }
    if ((await transfer) !== data.length) throw Error("short write");
    if (security === "always") {
      await n.revoke(peer);
      if (
        await other.write(data).then(
          () => true,
          () => false,
        )
      )
        throw Error("revoked stream");
      if (
        await n.dial(peer, "echo").then(
          () => true,
          () => false,
        )
      )
        throw Error("revoked dial");
    }
    await other.close();
    await c.close();
    await n.close();
    await report(mode);
  }
  const reopened = await open({ server, store, providers: [] });
  if (reopened.id !== old) throw Error("lost ID");
  const peer = await (
    await fetch("/pair?id=" + old, { method: "POST" })
  ).text();
  if (
    await reopened.dial(peer, "echo").then(
      () => true,
      () => false,
    )
  )
    throw Error("lost revocation");
  await reopened.pair(peer);
  const relay = await reopened.dial(peer, "echo");
  if (relay.provider !== "websocket") throw Error("empty providers");
  await relay.close();
  await reopened.close();
  store.close();
  await report("ok");
} catch (e) {
  await report("error " + String(e) + " " + (e as Error).stack);
}
