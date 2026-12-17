import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { mkdtemp, mkdir, readFile, readdir, rm, symlink, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { pinWorkspace, workspaceTransferExecutor } from "../src/transfer.js";
import { createToolFactory } from "../src/tool.js";
import { createPeerService } from "../src/service.js";
import { createFakeDaemon } from "./support/fake-daemon.js";

test("transfer executor confines local paths and publishes without replacing", async (t) => {
  const parent = await mkdtemp(join(tmpdir(), "ocp-transfer-"));
  t.after(() => rm(parent, { recursive: true, force: true }));
  const workspace = join(parent, "work");
  await mkdir(workspace);
  await writeFile(join(parent, "outside"), "secret");
  await writeFile(join(workspace, "input"), "report");
  await writeFile(join(workspace, "existing"), "old");
  await symlink(parent, join(workspace, "escape"));
  const executor = workspaceTransferExecutor(() => workspace);
  const signal = new AbortController().signal;
  const src = await executor.openTransferSource(signal, "input");
  const buf = Buffer.alloc(src.size());
  try {
    assert.equal(await src.read(buf), buf.length);
    await src.verify();
    assert.equal(buf.toString(), "report");
  } finally {
    await src.close();
  }
  await assert.rejects(executor.openTransferSource(signal, "../outside"), /outside workspace/);
  await assert.rejects(executor.openTransferSource(signal, "escape/outside"), /outside workspace/);
  await assert.rejects(executor.openTransferDestination(signal, "escape/new", false), /outside workspace/);
  await assert.rejects(executor.openTransferDestination(signal, "existing", true), /do not overwrite/);
  const received = await executor.openTransferDestination(signal, "received", false);
  await received.write(buf);
  assert.equal((await received.commit()).published, true);
  assert.equal(await readFile(join(workspace, "received"), "utf8"), "report");
  const collision = await executor.openTransferDestination(signal, "existing", false);
  await collision.write(buf);
  assert.equal((await collision.commit()).published, false);
  await collision.abort();
  assert.equal(await readFile(join(workspace, "existing"), "utf8"), "old");
  assert.deepEqual((await readdir(workspace)).sort(), ["escape", "existing", "input", "received"]);
});

test("the sessionbus tool passes transfer calls once, using the bound ordinary or lane identity", async () => {
  const calls = [];
  const service = {
    bindingFor: () => ({ sessionKey: "agent:main:main" }),
    peerFor: () => ({ action: async (...args) => { calls.push(["peer", ...args]); throw new Error("not connected"); } }),
    laneConn: (sessionKey) => sessionKey === "lane" ? {
      request: async (...args) => { calls.push(["lane", ...args]); return { result: { id: "offer1" } }; },
    } : null,
  };
  const factory = createToolFactory(service);
  const owner = factory({ agentId: "main", sessionKey: "agent:main:main" });
  const lane = factory({ agentId: "main", sessionKey: "lane" });
  assert.equal(factory({ agentId: "main", sessionKey: "unbound" }), null);
  const action = "transfer.offer";
  const args = { target: "receiver", source: "report.csv", name: "report" };
  const signal = new AbortController().signal;
  assert.ok(owner.parameters.properties.action.enum.includes(action));
  assert.ok(Object.hasOwn(owner.parameters.properties.arguments.properties, "source"));
  assert.equal((await owner.execute("1", { action, arguments: args }, signal)).isError, true);
  const result = await lane.execute("2", { action, arguments: args }, signal);
  assert.deepEqual(JSON.parse(result.content[0].text), { id: "offer1" });
  assert.deepEqual(calls, [
    ["peer", action, args, signal],
    ["lane", "bus.action", { action, arguments: args }, signal],
  ]);
});

test("Gateway tool transfers bytes both ways using the negotiated JS SDK", { timeout: 5000 }, async (t) => {
  const workspace = await mkdtemp(join(tmpdir(), "ocp-xt-"));
  const contents = Buffer.from([0, 0x0a, 0xff, 0x10]);
  const hash = createHash("sha256").update(contents).digest("hex");
  await writeFile(join(workspace, "source.bin"), contents);
  let finish;
  const finished = new Promise((resolve) => { finish = resolve; });
  const chunks = [];
  const descriptor = (id, state) => ({
    id, sender: "openclaw-main@testhost", receiver: "other@testhost",
    created_by: "source", name: "sample", state, bytes: 0,
  });
  const daemon = createFakeDaemon({ methods: {
    "transfer.offer": (args) => {
      assert.deepEqual(args, { target: "other@testhost", name: "sample" });
      return descriptor("tx-out", "offered");
    },
    "transfer.accept": (args) => {
      assert.deepEqual(args, { id: "tx-in" });
      return { ...descriptor("tx-in", "streaming"), sender: "other@testhost", receiver: "openclaw-main@testhost" };
    },
    "transfer.chunk": ({ id, offset, data }) => {
      assert.equal(id, "tx-out");
      chunks.push(Buffer.from(data, "base64"));
      return { offset: offset + chunks.at(-1).length };
    },
    "transfer.finish": (args) => {
      assert.deepEqual(args, { id: "tx-out", bytes: contents.length, sha256: hash });
      finish();
      return { ...args, outcome: "completed" };
    },
  } }, { capabilities: ["transfer/1"] });
  const config = {
    agents: { entries: { main: {} } },
    plugins: { entries: { sessionbus: { config: {
      socket: "/tmp/dot-fake-sessionbus.sock", agents: { main: { enabled: true, groups: ["g"] } },
    } } } },
  };
  const service = createPeerService({ runtime: { config: { current: () => config } } }, {
    connect: (path) => daemon.connect(path),
    lanes: { resolveAgentWorkspaceDir: (_config, agent) => {
      assert.equal(agent, "main");
      return workspace;
    } },
  });
  t.after(async () => {
    await service.stop();
    await daemon.close();
    await rm(workspace, { recursive: true, force: true });
  });
  await service.start({ logger: {} });
  await service.peerFor("main").ready;
  const tool = createToolFactory(service)({ agentId: "main", sessionKey: "agent:main:main" });
  async function call(action, args) {
    const result = await tool.execute("test", { action, arguments: args });
    assert.ok(!result.isError, result.content[0].text);
    return JSON.parse(result.content[0].text);
  }
  assert.equal((await call("transfer.offer", { target: "other@testhost", source: "source.bin", name: "sample" })).id, "tx-out");
  assert.deepEqual(await daemon.callPeer("transfer.prepare", { id: "tx-out", role: "source" }), { id: "tx-out", size: contents.length });
  await daemon.callPeer("transfer.start", { id: "tx-out", role: "source", size: contents.length, credit: 262144 });
  await finished;
  await daemon.callPeer("transfer.notice", { id: "tx-out", kind: "terminal", outcome: "completed", bytes: contents.length, sha256: hash });
  assert.deepEqual(Buffer.concat(chunks), contents);

  await daemon.callPeer("transfer.notice", {
    id: "tx-in", kind: "offer", name: "sample", from: { session_id: "other@testhost", product: "test", groups: [] },
  });
  assert.deepEqual(await readdir(workspace), ["source.bin"]);
  assert.equal((await call("transfer.accept", { id: "tx-in", destination: "received.bin" })).id, "tx-in");
  await daemon.callPeer("transfer.prepare", { id: "tx-in", role: "destination", size: contents.length });
  await daemon.callPeer("transfer.start", { id: "tx-in", role: "destination", size: contents.length });
  await daemon.callPeer("transfer.chunk", { id: "tx-in", offset: 0, data: contents.toString("base64") });
  const received = await daemon.callPeer("transfer.finish", { id: "tx-in", bytes: contents.length, sha256: hash });
  assert.equal(received.outcome, "completed");
  await daemon.callPeer("transfer.notice", { kind: "terminal", ...received });
  assert.deepEqual(await readFile(join(workspace, "received.bin")), contents);
});

test("a pending offer must not read the next workspace after a config reload", { timeout: 5000 }, async (t) => {
  const parent = await mkdtemp(join(tmpdir(), "ocp-reload-"));
  const a = join(parent, "a"), b = join(parent, "b");
  await mkdir(a);
  await mkdir(b);
  await writeFile(join(a, "report"), "AAAA");
  await writeFile(join(b, "report"), "BBBB");
  let config = {
    root: a, agents: { entries: { main: {} } },
    plugins: { entries: { sessionbus: { config: {
      socket: "/tmp/dot-fake-sessionbus.sock", agents: { main: { enabled: true, groups: ["g"] } },
    } } } },
  };
  const chunks = [];

  const daemon = createFakeDaemon({ methods: {
    "transfer.offer": () => ({
      id: "tx-reload", sender: "openclaw-main@testhost", receiver: "other@testhost",
      created_by: "source", name: "report", state: "offered", bytes: 0,
    }),
    "transfer.chunk": ({ offset, data }) => {
      chunks.push(Buffer.from(data, "base64"));
      return { offset: offset + chunks.at(-1).length };
    },

  } }, { capabilities: ["transfer/1"] });
  const service = createPeerService({ runtime: { config: { current: () => config } } }, {
    connect: (path) => daemon.connect(path),
    lanes: { resolveAgentWorkspaceDir: (cfg) => cfg.root },
  });
  t.after(async () => {
    await service.stop();
    await daemon.close();
    await rm(parent, { recursive: true, force: true });
  });
  await service.start({ logger: {} });
  await service.peerFor("main").ready;
  const tool = createToolFactory(service)({ agentId: "main", sessionKey: "agent:main:main" });
  const offer = { target: "other@testhost", source: "report" };
  const result = await tool.execute("test", { action: "transfer.offer", arguments: offer });
  assert.ok(!result.isError, result.content[0].text);
  const id = JSON.parse(result.content[0].text).id;
  config = { ...config, root: b };
  await assert.rejects(daemon.callPeer("transfer.prepare", { id, role: "source" }), /internal/);
  assert.equal(chunks.length, 0);
});

test("root replacement invalidates pending destinations and stays invalid after reversal", async (t) => {
  const parent = await mkdtemp(join(tmpdir(), "ocp-pin-"));
  t.after(() => rm(parent, { recursive: true, force: true }));
  const a = join(parent, "a"), b = join(parent, "b"), link = join(parent, "current");
  await mkdir(a);
  await mkdir(b);
  await symlink(a, link);
  const check = pinWorkspace(link, () => link);
  const file = await workspaceTransferExecutor(check).openTransferDestination(new AbortController().signal, "out", false);
  await rm(link);
  await symlink(b, link);
  const result = await file.commit();
  assert.equal(result.published, false);
  assert.match(result.error.message, /workspace changed/);
  await file.abort();
  await rm(link);
  await symlink(a, link);
  assert.throws(check, /workspace changed/);
  assert.deepEqual(await readdir(a), []);
  assert.deepEqual(await readdir(b), []);
});
for (const [action, args] of [
  ["transfer.offer", { target: "other@testhost", source: "report" }],
  ["transfer.request", { target: "other@testhost", what: "report", destination: "out" }],
  ["transfer.accept", { id: "tx-in", destination: "out" }],
  ["transfer.accept", { id: "tx-in", source: "report" }],
]) {
  test(action + " refuses a changed root before RPC, even if restored afterwards", async (t) => {
    let root = tmpdir();
    let calls = 0;
    const config = { agents: { entries: { main: {} } }, plugins: { entries: { sessionbus: { config: {
      socket: "/tmp/dot-fake-sessionbus.sock", agents: { main: { enabled: true, groups: ["g"] } },
    } } } } };
    const daemon = createFakeDaemon({ methods: {
      [action]: () => { calls++; throw new Error("unexpected binding"); },
    } }, { capabilities: ["transfer/1"] });
    const service = createPeerService({ runtime: { config: { current: () => config } } }, {
      connect: (path) => daemon.connect(path), lanes: { resolveAgentWorkspaceDir: () => root },
    });
    t.after(async () => { await service.stop(); await daemon.close(); });
    await service.start({ logger: {} });
    await service.peerFor("main").ready;
    const tool = createToolFactory(service)({ agentId: "main", sessionKey: "agent:main:main" });
    for (root of ["/", tmpdir()]) {
      const result = await tool.execute("test", { action, arguments: args });
      assert.match(result.content[0].text, /workspace changed/);
    }
    assert.equal(calls, 0);
  });
}
