// Regression test of HTTP leases against an isolated development serve: start, renewal, expiry, close receipts, tokens,
// leaving the queue, groups on one monitor, lock timeout. It connects only to WINGRID_API (never 9530) and closes only its own
// leases. The development serve must have exactly 2 slots on the same monitor (WINGRID_SLOTS=...@DISPLAYn), a recording capacity
// of 2 (default) and no other instances. The expiry case waits for the real 60 seconds.
import assert from 'node:assert/strict';
import { randomBytes } from 'node:crypto';
import { setTimeout as delay } from 'node:timers/promises';

const api = process.env.WINGRID_API;
if (!api || !/^127\.0\.0\.1:\d+$/.test(api) || api.endsWith(':9530')) {
  throw new Error('set WINGRID_API=127.0.0.1:<port> of an isolated development instance (not 9530)');
}
const base = `http://${api}`;
const owner = `wingrid-lease-e2e-${process.pid}`;
const leases = new Map(); // lease id -> { token, port }; closed ones are removed
const renewing = new Set(); // lease ids renewed in the background

async function call(route, body = {}, { token = '', signal, timeoutMs = 180000 } = {}) {
  const res = await fetch(base + route, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'X-Wingrid-Token': token },
    body: JSON.stringify(body),
    signal: signal ?? AbortSignal.timeout(timeoutMs),
  });
  return { status: res.status, json: await res.json() };
}

function expectError(r, status, code, label) {
  assert.equal(r.status, status, `${label}: HTTP ${r.status} ${JSON.stringify(r.json)}`);
  assert.equal(r.json.code, code, `${label}: ${JSON.stringify(r.json)}`);
}

async function start(extra = {}, renew = true) {
  const r = await call('/start', { owner, waitSec: 60, lease: { idleCleanup: false }, ...extra });
  assert.equal(r.status, 200, `start: ${JSON.stringify(r.json)}`);
  assert.match(r.json.lease.id, /^lease-[0-9a-f]{32}$/);
  assert.equal(r.json.lease.ttlMs, 60000);
  assert.ok(r.json.created > 0 && r.json.pid > 0);
  leases.set(r.json.lease.id, { token: r.json.token, port: r.json.port });
  if (renew) renewing.add(r.json.lease.id);
  return r.json;
}

async function stopLease(s, extra = {}) {
  const r = await call('/stop', { leaseId: s.lease.id, ...extra }, { token: s.token });
  assert.equal(r.status, 200, `stop: ${JSON.stringify(r.json)}`);
  leases.delete(s.lease.id);
  renewing.delete(s.lease.id);
  return r.json;
}

const status = async () => (await fetch(`${base}/status`)).json();

// Renews the leases that must stay alive every 10 seconds, one request each
const renewer = setInterval(() => {
  for (const id of renewing) {
    const l = leases.get(id);
    if (l) call('/renew', { leaseId: id }, { token: l.token, timeoutMs: 5000 }).catch(() => {});
  }
}, 10000);

const steps = [];
const step = async (name, fn) => {
  const t0 = Date.now();
  await fn();
  steps.push(`${name} (${((Date.now() - t0) / 1000).toFixed(1)} s)`);
  console.log(`ok: ${name}`);
};

try {
  await step('health has only ok / pid / startedAt / build', async () => {
    const h = await (await fetch(`${base}/health`)).json();
    assert.deepEqual(Object.keys(h).sort(), ['build', 'ok', 'pid', 'startedAt']);
    expectError(await call('/start', { owner, jobId: 'x' }), 400, 'bad_request', 'unknown field');
    expectError(await call('/start', { owner, lease: {}, slot: 1 }), 400, 'bad_request', 'slot with lease');
  });

  let a;
  await step('start, renewal, lease view in /status, idempotent receipt, unknown lease', async () => {
    a = await start({}, false);
    let r = await call('/renew', { leaseId: a.lease.id }, { token: a.token });
    assert.equal(r.status, 200);
    assert.deepEqual(r.json, { leaseId: a.lease.id, ttlMs: 60000 });
    expectError(await call('/renew', { leaseId: a.lease.id }, { token: 'wrong' }), 403, 'forbidden', 'renew with a wrong token');
    expectError(await call('/renew', { leaseId: a.lease.id }), 403, 'forbidden', 'renew without a token');
    expectError(await call('/renew', { leaseId: `lease-${'f'.repeat(32)}` }, { token: a.token }), 410, 'lease_gone', 'renew an unknown lease');
    const st = await status();
    const inst = st.instances.find((x) => x.port === a.port);
    assert.equal(inst.lease.state, 'active');
    assert.ok(inst.lease.expiresInMs > 50000, JSON.stringify(inst.lease));
    assert.equal(inst.registration.leaseMode, 'service');
    assert.ok(!JSON.stringify(st).includes(a.lease.id), '/status must not expose lease ids');
    const first = await stopLease(a);
    assert.ok(['normal', 'forced'].includes(first.closed), JSON.stringify(first));
    assert.equal(first.leaseId, a.lease.id);
    assert.equal(first.pid, a.pid);
    assert.equal(first.created, a.created);
    assert.ok(first.confirmedAt > 0);
    r = await call('/stop', { leaseId: a.lease.id, timeoutSec: 5 }, { token: a.token });
    assert.equal(r.status, 200);
    assert.deepEqual(r.json, first, 'a repeated stop must return the same receipt');
    expectError(await call('/renew', { leaseId: a.lease.id }, { token: a.token }), 410, 'lease_gone', 'renew a closed lease');
    r = await call('/stop', { leaseId: `lease-${'f'.repeat(32)}` });
    assert.deepEqual(r.json, { leaseId: `lease-${'f'.repeat(32)}`, port: 0, pid: 0, created: 0, closed: 'unknown' });
    expectError(await call('/stop', { leaseId: a.lease.id, port: a.port }, { token: a.token }), 400, 'bad_request', 'stop with both forms');
  });

  let b;
  await step('old token gets 403 after the port is reused', async () => {
    b = await start();
    assert.equal(b.port, a.port, 'without other instances the freed port should be reused');
    expectError(await call('/keep', { port: b.port, keep: true }, { token: a.token }), 403, 'forbidden', 'keep with the old token');
    expectError(await call('/stop', { port: b.port }, { token: a.token }), 403, 'forbidden', 'stop with the old token');
    const r = await call('/keep', { port: b.port, keep: false }, { token: b.token });
    assert.deepEqual(r.json, { port: b.port, keep: false });
  });

  let d;
  await step('locks: units out of range 400, 409 lock_timeout after waitSec without a queue entry left, not_held', async () => {
    d = await start();
    expectError(await call('/lock', { name: 'site-65', port: b.port, units: 2 }, { token: b.token }), 400, 'bad_request', 'pg units 2');
    let r = await call('/lock', { name: 'rec', port: b.port, owner }, { token: b.token });
    assert.equal(r.status, 200, JSON.stringify(r.json));
    assert.deepEqual(Object.keys(r.json).sort(), ['capacity', 'holder', 'lock', 'units', 'waitedMs']);
    assert.equal(r.json.holder, owner);
    const t0 = Date.now();
    r = await call('/lock', { name: 'rec', port: d.port, units: 1, waitSec: 2 }, { token: d.token });
    expectError(r, 409, 'lock_timeout', 'lock wait timeout');
    assert.ok(Date.now() - t0 >= 2000);
    const rec = (await status()).locks.rec;
    assert.ok(!(rec.queue ?? []).some((w) => w.port === d.port), `must not stay in the queue after the timeout: ${JSON.stringify(rec)}`);
    expectError(await call('/unlock', { name: 'rec', port: d.port }, { token: d.token }), 409, 'not_held', 'unlock by a non-holder');
    expectError(await call('/unlock', { name: 'rec', port: b.port, units: 1 }, { token: b.token }), 400, 'bad_request', 'unlock with units');
    r = await call('/unlock', { name: 'rec', port: b.port }, { token: b.token });
    assert.deepEqual(r.json, { lock: 'rec', released: true, units: 0 });
  });

  await step('disconnecting leaves the queue and nothing stays in /status', async () => {
    const queued = `${owner}-queued`;
    const ac = new AbortController();
    const pending = call('/start', { owner: queued, waitSec: 60, lease: { idleCleanup: false } }, { signal: ac.signal });
    await delay(2000);
    let st = await status();
    assert.ok((st.queue ?? []).some((q) => q.owners.includes(queued)), 'should be queued');
    ac.abort();
    await pending.catch(() => {});
    await delay(1500);
    st = await status();
    assert.ok(!(st.queue ?? []).some((q) => q.owners.includes(queued)), `must not stay in the queue after disconnecting: ${JSON.stringify(st.queue)}`);
    assert.ok(!(st.slotWait ?? []).some((w) => w.owner === queued));
    assert.ok(!st.instances.some((x) => x.registration?.owner === queued));
  });

  await step('stopping a lease by {port} equals {leaseId}, the receipt is found by lease id', async () => {
    const r = await call('/stop', { port: d.port, timeoutSec: 5 }, { token: d.token });
    assert.equal(r.status, 200, JSON.stringify(r.json));
    assert.equal(r.json.leaseId, d.lease.id);
    leases.delete(d.lease.id);
    renewing.delete(d.lease.id);
    const again = await call('/stop', { leaseId: d.lease.id }, { token: d.token });
    assert.deepEqual(again.json, r.json);
    await stopLease(b);
  });

  await step('two members of a group on one monitor', async () => {
    const group = `e2e-${process.pid}-${randomBytes(6).toString('hex')}`;
    const [x, y] = await Promise.all([start({ group, groupSize: 2 }), start({ group, groupSize: 2 })]);
    assert.ok(x.display && y.display, 'display information expected');
    assert.equal(x.display.device, y.display.device);
    assert.notEqual(x.slot, y.slot);
    const late = await call('/start', { owner, group, groupSize: 2, waitSec: 5, lease: { idleCleanup: false } });
    expectError(late, 409, 'alloc_failed', 'a group name cannot be reused for 10 minutes');
    await stopLease(x);
    await stopLease(y);
  });

  await step('without renewal the lease expires after 60 seconds and leaves a receipt', async () => {
    const c = await start({}, false);
    const deadline = Date.now() + 80000;
    let inst;
    do {
      await delay(2000);
      inst = (await status()).instances.find((x) => x.port === c.port && x.pid === c.pid);
    } while (inst && Date.now() < deadline);
    assert.ok(!inst, 'the instance should be closed after 60 seconds without renewal');
    const r = await stopLease(c);
    assert.ok(['normal', 'forced'].includes(r.closed), JSON.stringify(r));
    assert.equal(r.pid, c.pid);
    expectError(await call('/renew', { leaseId: c.lease.id }, { token: c.token }), 410, 'lease_gone', 'renew after expiry');
  });
} finally {
  clearInterval(renewer);
  for (const [leaseId, l] of leases) {
    await call('/stop', { leaseId }, { token: l.token }).catch((e) => console.error(`closing ${leaseId} at the end failed: ${e}`));
  }
}
const left = (await status()).instances.filter((x) => x.registration?.owner?.startsWith(owner));
assert.equal(left.length, 0, `instances left at the end: ${JSON.stringify(left.map((x) => x.port))}`);
console.log(`all passed:\n- ${steps.join('\n- ')}`);
