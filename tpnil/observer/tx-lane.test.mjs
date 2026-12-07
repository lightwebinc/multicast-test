import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { execFileSync, spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { InvalidEvidence, observe, vary } from './tx-lane.mjs';

const SCRIPT = new URL('./tx-lane.mjs', import.meta.url).pathname;
const PORT = 8725;
const EDGE = 'fd10:2::a:4', BRIDGE = 'fd10:2::a:5';
const sha256 = bytes => createHash('sha256').update(bytes).digest('hex');
// A deterministic stand-in for an Extended Format transaction.
const fixture = Buffer.from(Array.from({ length: 232 }, (_, i) => (i * 37 + 11) & 0xff));
const expected = { expectBytes: fixture.length, expectSha256: sha256(fixture) };

function ipv6(text) {
  const [head, tail = ''] = text.split('::');
  const h = head === '' ? [] : head.split(':'), t = tail === '' ? [] : tail.split(':');
  const groups = [...h, ...Array(8 - h.length - t.length).fill('0'), ...t];
  const out = Buffer.alloc(16);
  groups.forEach((g, i) => out.writeUInt16BE(parseInt(g, 16), i * 2));
  return out;
}

// One Ethernet + IPv6 + TCP packet.
function packet({ source = EDGE, destination = BRIDGE, sourcePort = 40000, destinationPort = PORT, sequence, payload = Buffer.alloc(0), syn = false }) {
  const tcp = Buffer.alloc(20);
  tcp.writeUInt16BE(sourcePort, 0); tcp.writeUInt16BE(destinationPort, 2);
  tcp.writeUInt32BE(sequence >>> 0, 4); tcp[12] = 5 << 4; tcp[13] = syn ? 0x02 : 0x18;
  const ip = Buffer.alloc(40);
  ip[0] = 0x60; ip.writeUInt16BE(tcp.length + payload.length, 4); ip[6] = 6; ip[7] = 64;
  ipv6(source).copy(ip, 8); ipv6(destination).copy(ip, 24);
  const ethernet = Buffer.alloc(14); ethernet.writeUInt16BE(0x86dd, 12);
  return Buffer.concat([ethernet, ip, tcp, payload]);
}

function pcap(packets, { truncateLast = false } = {}) {
  const header = Buffer.alloc(24);
  header.writeUInt32LE(0xa1b2c3d4, 0); header.writeUInt16LE(2, 4); header.writeUInt16LE(4, 6);
  header.writeUInt32LE(262144, 16); header.writeUInt32LE(1, 20);
  const records = packets.map((bytes, index) => {
    const record = Buffer.alloc(16);
    const captured = truncateLast && index === packets.length - 1 ? bytes.length - 10 : bytes.length;
    record.writeUInt32LE(index + 1, 0); record.writeUInt32LE(captured, 8); record.writeUInt32LE(bytes.length, 12);
    return Buffer.concat([record, bytes.subarray(0, captured)]);
  });
  return Buffer.concat([header, ...records]);
}

const run = capture => observe({ capture, port: PORT, hosts: [BRIDGE], ...expected });
const whole = pcap([packet({ sequence: 1000, payload: fixture })]);

test('one delivery equal to the fixture passes', () => {
  const result = run(whole);
  assert.equal(result.verdict, 'PASS');
  assert.equal(result.deliveries, 1);
  assert.deepEqual(result.payload, { bytes: fixture.length, sha256: sha256(fixture) });
  assert.equal(result.capture.sha256, sha256(whole));
});

test('a delivery split over segments, out of order and across a sequence wrap passes', () => {
  const start = 0xffffff80;
  const parts = [fixture.subarray(0, 100), fixture.subarray(100, 180), fixture.subarray(180)];
  const capture = pcap([
    packet({ sequence: start - 1, syn: true }),
    packet({ sequence: start + 180, payload: parts[2] }),
    packet({ sequence: start, payload: parts[0] }),
    packet({ sequence: start + 100, payload: parts[1] })
  ]);
  const result = run(capture);
  assert.equal(result.verdict, 'PASS');
  assert.equal(result.flows[0].segments, 3);
});

test('a retransmitted segment is not a second delivery', () => {
  const capture = pcap([
    packet({ sequence: 1000, payload: fixture.subarray(0, 120) }),
    packet({ sequence: 1000, payload: fixture.subarray(0, 120) }),
    packet({ sequence: 1120, payload: fixture.subarray(120) })
  ]);
  const result = run(capture);
  assert.equal(result.verdict, 'PASS');
  assert.equal(result.flows[0].retransmittedBytes, 120);
});

test('every one-byte variation of the delivery fails', () => {
  for (let offset = 0; offset < fixture.length; offset++) {
    const changed = Buffer.from(fixture); changed[offset] ^= 0x01;
    const result = run(pcap([packet({ sequence: 1000, payload: changed })]));
    assert.equal(result.verdict, 'FAIL', `offset ${offset}`);
  }
});

test('a different transaction fails, at the same length and at another', () => {
  const other = Buffer.from(fixture).reverse();
  assert.equal(run(pcap([packet({ sequence: 1, payload: other })])).verdict, 'FAIL');
  assert.equal(run(pcap([packet({ sequence: 1, payload: fixture.subarray(0, 200) })])).verdict, 'FAIL');
  assert.equal(run(pcap([packet({ sequence: 1, payload: Buffer.concat([fixture, Buffer.from([0])]) })])).verdict, 'FAIL');
});

test('a second delivery fails, on the same connection and on another', () => {
  const same = run(pcap([packet({ sequence: 1, payload: fixture }), packet({ sequence: 1 + fixture.length, payload: fixture })]));
  assert.equal(same.verdict, 'FAIL');
  assert.equal(same.deliveries, 2);
  const other = run(pcap([packet({ sequence: 1, payload: fixture }), packet({ sourcePort: 40001, sequence: 9, payload: fixture })]));
  assert.equal(other.verdict, 'FAIL');
  assert.equal(other.deliveries, 2);
  assert.equal(other.flows.length, 2);
});

test('the fixture spread over two connections fails', () => {
  const result = run(pcap([
    packet({ sequence: 1, payload: fixture.subarray(0, 100) }),
    packet({ sourcePort: 40001, sequence: 1, payload: fixture.subarray(100) })
  ]));
  assert.equal(result.verdict, 'FAIL');
});

test('a missing or empty capture, or one without lane packets, blocks', () => {
  assert.equal(run(null).verdict, 'BLOCKED');
  assert.equal(run(Buffer.alloc(0)).verdict, 'BLOCKED');
  assert.equal(run(pcap([])).verdict, 'BLOCKED');
  assert.equal(run(pcap([packet({ destinationPort: 9999, sequence: 1, payload: fixture })])).verdict, 'BLOCKED');
  assert.equal(run(pcap([packet({ destination: 'fd10:2::a:9', sequence: 1, payload: fixture })])).verdict, 'BLOCKED');
});

test('a hole in the stream blocks, and lane traffic without payload fails', () => {
  const hole = run(pcap([
    packet({ sequence: 1000, payload: fixture.subarray(0, 100) }),
    packet({ sequence: 1150, payload: fixture.subarray(150) })
  ]));
  assert.equal(hole.verdict, 'BLOCKED');
  assert.equal(run(pcap([packet({ sequence: 1, syn: true })])).verdict, 'FAIL');
});

test('truncated, malformed and contradictory captures are invalid evidence', () => {
  assert.throws(() => run(Buffer.from('not a capture file at all, only text')), InvalidEvidence);
  assert.throws(() => run(pcap([packet({ sequence: 1, payload: fixture })], { truncateLast: true })), InvalidEvidence);
  const changed = Buffer.from(fixture); changed[5] ^= 0xff;
  assert.throws(() => run(pcap([packet({ sequence: 1, payload: fixture }), packet({ sequence: 1, payload: changed })])), InvalidEvidence);
  assert.throws(() => observe({ capture: whole, port: PORT, expectBytes: 0, expectSha256: expected.expectSha256 }), InvalidEvidence);
});

test('vary changes one payload byte in every captured copy, and the replay is rejected', () => {
  const capture = pcap([
    packet({ sequence: 1000, payload: fixture.subarray(0, 120) }),
    packet({ sequence: 1000, payload: fixture.subarray(0, 120) }),
    packet({ sequence: 1120, payload: fixture.subarray(120) })
  ]);
  assert.equal(run(capture).verdict, 'PASS');
  for (const offset of [0, 60, 119, 120, fixture.length - 1]) {
    const result = vary({ capture, port: PORT, hosts: [BRIDGE], offset });
    assert.equal(result.copiesChanged, offset < 120 ? 2 : 1);
    assert.equal(result.varied.length, capture.length);
    let differing = 0;
    for (let i = 0; i < capture.length; i++) if (capture[i] !== result.varied[i]) differing++;
    assert.equal(differing, result.copiesChanged);
    const replay = run(result.varied);
    assert.equal(replay.verdict, 'FAIL', `offset ${offset}`);
    assert.equal(replay.payload.bytes, fixture.length);
  }
  assert.throws(() => vary({ capture, port: PORT, hosts: [BRIDGE], offset: fixture.length }), InvalidEvidence);
});

test('a delivery over IPv6 from the delivery edge passes, and from another address fails', () => {
  const sources = ['fd10:2:0:0::a:4'];
  assert.equal(observe({ capture: whole, port: PORT, hosts: [BRIDGE], sources, ...expected }).verdict, 'PASS');
  const elsewhere = pcap([packet({ source: 'fd10:2::a:7', sequence: 1, payload: fixture })]);
  const result = observe({ capture: elsewhere, port: PORT, hosts: [BRIDGE], sources, ...expected });
  assert.equal(result.verdict, 'FAIL');
  assert.match(result.reason, /not an address of the delivery edge/);
});

test('a new connection on the same addresses and ports is a second delivery', () => {
  const result = run(pcap([
    packet({ sequence: 999, syn: true }), packet({ sequence: 1000, payload: fixture }),
    packet({ sequence: 999, syn: true }), packet({ sequence: 1000, payload: fixture })
  ]));
  assert.equal(result.verdict, 'PASS');
  const reused = run(pcap([
    packet({ sequence: 999, syn: true }), packet({ sequence: 1000, payload: fixture }),
    packet({ sequence: 4999, syn: true }), packet({ sequence: 5000, payload: fixture })
  ]));
  assert.equal(reused.verdict, 'FAIL');
  assert.equal(reused.deliveries, 2);
  assert.equal(reused.flows.length, 2);
});

test('large deliveries on two connections reach a verdict', () => {
  const large = Buffer.alloc(400 * 1024, 7);
  const result = observe({
    capture: pcap([40000, 40001].flatMap(sourcePort => Array.from({ length: large.length / 1024 }, (_, i) =>
      packet({ sourcePort, sequence: 1 + i * 1024, payload: large.subarray(i * 1024, (i + 1) * 1024) })))),
    port: PORT, hosts: [BRIDGE], expectBytes: large.length, expectSha256: sha256(large)
  });
  assert.equal(result.verdict, 'FAIL');
  assert.equal(result.deliveries, 2);
});

test('vary refuses a capture with a hole', () => {
  const hole = pcap([packet({ sequence: 1000, payload: fixture.subarray(0, 100) }), packet({ sequence: 1150, payload: fixture.subarray(150) })]);
  assert.throws(() => vary({ capture: hole, port: PORT, hosts: [BRIDGE], offset: 0 }), InvalidEvidence);
});

test('the command line reports verdicts with exit 0 and invalid evidence with exit 2', () => {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'isi5-observer-'));
  try {
    const capture = path.join(directory, 'lane.pcap'), payload = path.join(directory, 'payload.bin'), varied = path.join(directory, 'varied.pcap');
    fs.writeFileSync(capture, whole);
    const common = ['--port', String(PORT), '--host', BRIDGE];
    const expect = ['--expect-bytes', String(fixture.length), '--expect-sha256', expected.expectSha256];
    const pass = execFileSync('node', [SCRIPT, 'observe', '--capture', capture, ...common, ...expect, '--payload-out', payload], { encoding: 'utf8' });
    assert.match(pass, /ISI-5 V008 transaction lane: PASS: /);
    assert.equal(JSON.parse(pass.split('\n')[0]).verdict, 'PASS');
    assert.ok(fs.readFileSync(payload).equals(fixture));
    execFileSync('node', [SCRIPT, 'vary', '--capture', capture, ...common, '--offset', '116', '--out', varied]);
    const fail = spawnSync('node', [SCRIPT, 'observe', '--capture', varied, ...common, ...expect], { encoding: 'utf8' });
    assert.equal(fail.status, 0);
    assert.match(fail.stdout, /ISI-5 V008 transaction lane: FAIL: /);
    const missing = spawnSync('node', [SCRIPT, 'observe', '--capture', path.join(directory, 'absent.pcap'), ...common, ...expect], { encoding: 'utf8' });
    assert.equal(missing.status, 0);
    assert.match(missing.stdout, /ISI-5 V008 transaction lane: BLOCKED: no capture file/);
    fs.writeFileSync(path.join(directory, 'bad.pcap'), 'not a capture');
    const invalid = spawnSync('node', [SCRIPT, 'observe', '--capture', path.join(directory, 'bad.pcap'), ...common, ...expect], { encoding: 'utf8' });
    assert.equal(invalid.status, 2);
  } finally {
    fs.rmSync(directory, { recursive: true, force: true });
  }
});
