#!/usr/bin/env node
// Transaction-lane observer for TPNIL ISI-5 V008.
//
// A second oracle, written independently of TPNIL's own verifier
// (infra/isi5/v008/verify.py in p2ppsr/interop, Python and TShark): this one
// parses the capture file itself and needs only Node.js.
//
// Reads a passive packet capture taken between the delivery edge and the
// processor bridge, reassembles what the transaction lane's TCP connections
// carried toward the bridge, and compares it with the frozen fixture by byte
// count and SHA-256. It reads nothing from the system under observation: its
// inputs are the capture file and the expected count and digest from the plan.
//
//   node tpnil/observer/tx-lane.mjs observe --capture FILE --port N
//     --expect-bytes N --expect-sha256 HEX [--host ADDR]... [--source ADDR]...
//     [--payload-out FILE]
//   node tpnil/observer/tx-lane.mjs vary --capture FILE --port N
//     [--host ADDR]... --offset N --out FILE
//
// `observe` prints one JSON observation and one summary line, and exits 0 for
// a completed PASS, FAIL or BLOCKED evaluation and 2 for invalid evidence.
// `vary` writes a copy of the capture with one lane payload byte changed, for
// the offline replay that must make `observe` reject.
//
// Verdicts:
//   PASS     exactly one delivery, equal to the fixture in count and digest
//   FAIL     a changed byte, a different transaction, a second delivery,
//            lane traffic that carried no payload, or (with --source) a
//            delivery from an address other than the delivery edge's
//   BLOCKED  no capture, an empty capture, no lane packets in it, or a stream
//            with a hole, so the delivery was not observed whole
//
// Limits, all of which fail safe or are outside what a capture can show:
//   - Bytes captured twice at the same sequence numbers of one connection are
//     a retransmission, counted once. A capture point that itself duplicates
//     packets is therefore not seen as a second delivery; a new connection
//     (a SYN) on the same addresses and ports is.
//   - A one-byte keepalive probe below the first captured payload byte reads
//     as payload and fails the run. Linux probes carry no payload.
//   - Encrypted (ESP) and fragmented packets are not read; fragments are
//     invalid evidence.
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import { pathToFileURL } from 'node:url';

export const SCHEMA = 'lightweb-isi5-tx-lane-observation@0.1.0';

export class InvalidEvidence extends Error {}

const sha256 = bytes => createHash('sha256').update(bytes).digest('hex');

// Classic pcap, either byte order, microsecond or nanosecond timestamps.
function readPcap(bytes) {
  if (bytes.length < 24) throw new InvalidEvidence('capture is shorter than a pcap header');
  const magic = bytes.readUInt32LE(0);
  let le;
  if (magic === 0xa1b2c3d4 || magic === 0xa1b23c4d) le = true;
  else if (magic === 0xd4c3b2a1 || magic === 0x4d3cb2a1) le = false;
  else throw new InvalidEvidence('capture is not a classic pcap file');
  const u32 = at => (le ? bytes.readUInt32LE(at) : bytes.readUInt32BE(at));
  const linkType = u32(20) & 0x0fffffff;
  const packets = [];
  let at = 24;
  while (at < bytes.length) {
    if (at + 16 > bytes.length) throw new InvalidEvidence('capture ends inside a packet header');
    const captured = u32(at + 8), original = u32(at + 12);
    if (captured !== original) throw new InvalidEvidence(`packet ${packets.length + 1} is truncated (${captured} of ${original} bytes)`);
    if (at + 16 + captured > bytes.length) throw new InvalidEvidence('capture ends inside a packet');
    packets.push({ offset: at + 16, length: captured });
    at += 16 + captured;
  }
  return { linkType, packets };
}

function address(bytes) {
  if (bytes.length === 4) return [...bytes].join('.');
  const groups = [];
  for (let i = 0; i < 16; i += 2) groups.push(bytes.readUInt16BE(i).toString(16));
  return groups.join(':');
}

// Canonical text of an address argument, so `fd10:2::a:5` matches the capture.
export function canonicalAddress(text) {
  if (/^\d+\.\d+\.\d+\.\d+$/.test(text)) {
    const parts = text.split('.').map(Number);
    if (parts.some(n => n > 255)) throw new InvalidEvidence(`invalid address ${text}`);
    return parts.join('.');
  }
  const halves = text.toLowerCase().split('::');
  if (halves.length > 2) throw new InvalidEvidence(`invalid address ${text}`);
  const head = halves[0] === '' ? [] : halves[0].split(':');
  const tail = halves.length === 2 && halves[1] !== '' ? halves[1].split(':') : [];
  const fill = halves.length === 2 ? 8 - head.length - tail.length : 0;
  const groups = [...head, ...Array(Math.max(fill, 0)).fill('0'), ...tail];
  if (groups.length !== 8 || groups.some(g => !/^[0-9a-f]{1,4}$/.test(g))) throw new InvalidEvidence(`invalid address ${text}`);
  return groups.map(g => parseInt(g, 16).toString(16)).join(':');
}

// The TCP segment of one packet, or null when the packet is not TCP over IP.
// `payloadOffset` is the payload's position in the capture file.
function tcpSegment(file, linkType, packet) {
  const end = packet.offset + packet.length;
  let at = packet.offset, etherType;
  if (linkType === 1) {
    if (packet.length < 14) return null;
    etherType = file.readUInt16BE(at + 12); at += 14;
    while (etherType === 0x8100 || etherType === 0x88a8) {
      if (at + 4 > end) return null;
      etherType = file.readUInt16BE(at + 2); at += 4;
    }
  } else if (linkType === 113) {
    if (packet.length < 16) return null;
    etherType = file.readUInt16BE(at + 14); at += 16;
  } else if (linkType === 276) {
    if (packet.length < 20) return null;
    etherType = file.readUInt16BE(at); at += 20;
  } else if (linkType === 101) {
    etherType = (file[at] >> 4) === 6 ? 0x86dd : 0x0800;
  } else throw new InvalidEvidence(`unsupported capture link type ${linkType}`);

  let source, destination, segmentEnd;
  if (etherType === 0x0800) {
    if (at + 20 > end) return null;
    const headerLength = (file[at] & 0x0f) * 4;
    if ((file.readUInt16BE(at + 6) & 0x3fff) !== 0) throw new InvalidEvidence('capture holds a fragmented IPv4 packet');
    if (file[at + 9] !== 6) return null;
    segmentEnd = at + file.readUInt16BE(at + 2);
    source = address(file.subarray(at + 12, at + 16));
    destination = address(file.subarray(at + 16, at + 20));
    at += headerLength;
  } else if (etherType === 0x86dd) {
    if (at + 40 > end) return null;
    let next = file[at + 6];
    segmentEnd = at + 40 + file.readUInt16BE(at + 4);
    source = address(file.subarray(at + 8, at + 24));
    destination = address(file.subarray(at + 24, at + 40));
    at += 40;
    while (next === 0 || next === 43 || next === 60 || next === 51) {
      if (at + 8 > end) return null;
      // The Authentication Header counts its length in 4-byte words, less two.
      const length = next === 51 ? (file[at + 1] + 2) * 4 : (file[at + 1] + 1) * 8;
      next = file[at]; at += length;
    }
    if (next === 44) throw new InvalidEvidence('capture holds a fragmented IPv6 packet');
    if (next !== 6) return null;
  } else return null;

  if (segmentEnd > end || at + 20 > segmentEnd) throw new InvalidEvidence('capture holds a malformed TCP segment');
  const dataOffset = (file[at + 12] >> 4) * 4;
  if (dataOffset < 20 || at + dataOffset > segmentEnd) throw new InvalidEvidence('capture holds a malformed TCP header');
  const flags = file[at + 13];
  return {
    source, destination,
    sourcePort: file.readUInt16BE(at), destinationPort: file.readUInt16BE(at + 2),
    sequence: file.readUInt32BE(at + 4),
    syn: (flags & 0x02) !== 0,
    payloadOffset: at + dataOffset,
    payloadLength: segmentEnd - at - dataOffset
  };
}

// Every TCP connection that sent toward `port` (and one of `hosts`, when
// given), with its reassembled payload. Retransmitted bytes are counted once.
function laneFlows(file, { port, hosts = [] }) {
  const wanted = hosts.map(canonicalAddress);
  const { linkType, packets } = readPcap(file);
  const flows = new Map(), generations = new Map();
  let lanePackets = 0;
  for (const packet of packets) {
    const segment = tcpSegment(file, linkType, packet);
    if (segment === null || segment.destinationPort !== port) continue;
    if (wanted.length > 0 && !wanted.includes(segment.destination)) continue;
    lanePackets++;
    const tuple = `[${segment.source}]:${segment.sourcePort} -> [${segment.destination}]:${segment.destinationPort}`;
    // A SYN after payload on the same addresses and ports opens a new
    // connection: its bytes are a delivery of their own, not a retransmission.
    let generation = generations.get(tuple) ?? 1;
    const current = flows.get(`${tuple}#${generation}`);
    if (segment.syn && current !== undefined && current.segments.length > 0 && current.syn !== segment.sequence) generation++;
    generations.set(tuple, generation);
    const id = `${tuple}#${generation}`;
    let flow = flows.get(id);
    if (flow === undefined) {
      flow = { key: generation === 1 ? tuple : `${tuple} (connection ${generation})`, source: segment.source, segments: [], syn: null };
      flows.set(id, flow);
    }
    if (segment.syn) flow.syn = segment.sequence;
    // A SYN occupies one sequence number before the first payload byte.
    const first = (segment.sequence + (segment.syn ? 1 : 0)) >>> 0;
    if (segment.payloadLength > 0) flow.segments.push({ first, offset: segment.payloadOffset, length: segment.payloadLength });
  }
  const result = [];
  for (const flow of flows.values()) {
    if (flow.segments.length === 0) {
      result.push({ flow: flow.key, source: flow.source, segments: 0, retransmittedBytes: 0, hole: false, payload: Buffer.alloc(0), positions: [], copies: new Map(), first: Infinity });
      continue;
    }
    // Positions relative to the first segment seen, as a signed 32-bit
    // distance, so a sequence number that wraps still orders correctly.
    const base = flow.segments[0].first;
    const placed = flow.segments.map(s => ({ ...s, start: (s.first - base) | 0 }));
    let origin = Infinity, last = -Infinity, first = Infinity;
    for (const s of placed) {
      origin = Math.min(origin, s.start); last = Math.max(last, s.start + s.length); first = Math.min(first, s.offset);
    }
    const length = last - origin;
    if (length > 64 * 1024 * 1024) throw new InvalidEvidence(`flow ${flow.key} spans more than 64 MiB`);
    const payload = Buffer.alloc(length), seen = Buffer.alloc(length), positions = new Array(length);
    const copies = new Map();
    let retransmitted = 0;
    for (const s of placed) {
      for (let i = 0; i < s.length; i++) {
        const at = s.start - origin + i, byte = file[s.offset + i];
        if (seen[at] === 1) {
          if (payload[at] !== byte) throw new InvalidEvidence(`flow ${flow.key} holds two different bytes at stream offset ${at}`);
          retransmitted++;
          // Where else the capture holds this stream byte, for `vary`.
          if (!copies.has(at)) copies.set(at, []);
          copies.get(at).push(s.offset + i);
        } else { payload[at] = byte; seen[at] = 1; positions[at] = s.offset + i; }
      }
    }
    result.push({ flow: flow.key, source: flow.source, segments: placed.length, retransmittedBytes: retransmitted, hole: seen.includes(0), payload, positions, copies, first });
  }
  // In the order each connection's payload first appears in the capture.
  result.sort((a, b) => (a.first === b.first ? 0 : a.first < b.first ? -1 : 1));
  return { linkType, packets: packets.length, lanePackets, flows: result };
}

function blocked(reason, expected, extra = {}) {
  return { schema: SCHEMA, verdict: 'BLOCKED', reason, expected, ...extra };
}

// observe({ capture: Buffer | null, port, hosts, sources, expectBytes, expectSha256 })
// `sources`, when given, are the delivery edge's addresses: a delivery from
// any other address fails.
export function observe({ capture, port, hosts = [], sources = [], expectBytes, expectSha256 }) {
  if (!Number.isInteger(port) || port < 1 || port > 65535) throw new InvalidEvidence('port must be 1 to 65535');
  if (!Number.isInteger(expectBytes) || expectBytes < 1) throw new InvalidEvidence('expected byte count must be a positive integer');
  if (!/^[0-9a-f]{64}$/.test(expectSha256)) throw new InvalidEvidence('expected SHA-256 must be 64 lowercase hex digits');
  const expected = { bytes: expectBytes, sha256: expectSha256 };
  const filter = { port, hosts: hosts.map(canonicalAddress), sources: sources.map(canonicalAddress) };
  if (capture === null) return blocked('no capture file', expected, { filter });
  const captureRecord = { bytes: capture.length, sha256: sha256(capture) };
  if (capture.length === 0) return blocked('the capture file is empty', expected, { filter, capture: captureRecord });
  const lane = laneFlows(capture, filter);
  Object.assign(captureRecord, { linkType: lane.linkType, packets: lane.packets, lanePackets: lane.lanePackets });
  const flows = lane.flows.map(f => ({
    flow: f.flow, source: f.source, segments: f.segments, retransmittedBytes: f.retransmittedBytes,
    payloadBytes: f.payload.length, payloadSha256: sha256(f.payload)
  }));
  const payload = Buffer.concat(lane.flows.map(f => f.payload));
  const base = {
    schema: SCHEMA, filter, capture: captureRecord, flows,
    payload: { bytes: payload.length, sha256: sha256(payload) }, expected
  };
  const finish = (verdict, reason, deliveries) => ({ ...base, deliveries, verdict, reason, payloadBytes: payload });
  if (lane.lanePackets === 0) return finish('BLOCKED', 'the capture holds no packet of the transaction lane', null);
  if (lane.flows.some(f => f.hole)) return finish('BLOCKED', 'a lane connection has a hole in the capture; the delivery was not observed whole', null);
  if (payload.length === 0) return finish('FAIL', 'the lane carried no payload while the capture ran', 0);
  if (payload.length === expectBytes) {
    if (lane.flows.filter(f => f.payload.length > 0).length !== 1) {
      return finish('FAIL', 'the fixture\'s byte count arrived spread over more than one connection', null);
    }
    const from = lane.flows.find(f => f.payload.length > 0).source;
    if (filter.sources.length > 0 && !filter.sources.includes(from)) {
      return finish('FAIL', `the delivery came from ${from}, which is not an address of the delivery edge`, 1);
    }
    return base.payload.sha256 === expectSha256
      ? finish('PASS', 'one delivery, equal to the fixture in byte count and SHA-256', 1)
      : finish('FAIL', 'one delivery of the fixture\'s length whose bytes differ from the fixture', 1);
  }
  if (payload.length % expectBytes === 0) {
    const copies = payload.length / expectBytes;
    let identical = true;
    for (let i = 0; i < copies; i++) {
      if (sha256(payload.subarray(i * expectBytes, (i + 1) * expectBytes)) !== expectSha256) identical = false;
    }
    if (identical) return finish('FAIL', `${copies} deliveries of the fixture; exactly one is required`, copies);
  }
  return finish('FAIL', 'the lane carried bytes that are not one copy of the fixture', null);
}

// A copy of the capture with the lane payload byte at `offset` changed by one
// bit. Offsets count the lane's reassembled payload, connections in the order
// `observe` reports them. A byte that the capture holds more than once (a
// retransmission) is changed in every copy, so the variation stays one byte.
export function vary({ capture, port, hosts = [], offset }) {
  const lane = laneFlows(capture, { port, hosts });
  if (lane.flows.some(f => f.hole)) throw new InvalidEvidence('a lane connection has a hole in the capture; nothing to vary');
  const total = lane.flows.reduce((sum, f) => sum + f.payload.length, 0);
  if (!Number.isInteger(offset) || offset < 0 || offset >= total) {
    throw new InvalidEvidence(`offset must be 0 to ${total - 1}`);
  }
  const varied = Buffer.from(capture);
  let targetFlow = null, targetAt = offset, changed = 0;
  for (const flow of lane.flows) {
    if (targetAt >= flow.payload.length) { targetAt -= flow.payload.length; continue; }
    targetFlow = flow.flow;
    for (const position of [flow.positions[targetAt], ...(flow.copies.get(targetAt) ?? [])]) { varied[position] ^= 0x01; changed++; }
    break;
  }
  return { varied, offset, streamOffset: targetAt, flow: targetFlow, copiesChanged: changed };
}

function parseArguments(argv) {
  const options = { hosts: [], sources: [] };
  for (let i = 0; i < argv.length; i += 2) {
    const name = argv[i], value = argv[i + 1];
    if (value === undefined) throw new InvalidEvidence(`missing value for ${name}`);
    if (name === '--capture') options.capture = value;
    else if (name === '--port') options.port = Number(value);
    else if (name === '--host') options.hosts.push(value);
    else if (name === '--source') options.sources.push(value);
    else if (name === '--expect-bytes') options.expectBytes = Number(value);
    else if (name === '--expect-sha256') options.expectSha256 = value;
    else if (name === '--payload-out') options.payloadOut = value;
    else if (name === '--offset') options.offset = Number(value);
    else if (name === '--out') options.out = value;
    else throw new InvalidEvidence(`unknown option ${name}`);
  }
  return options;
}

function main(argv) {
  const [command, ...rest] = argv;
  const options = parseArguments(rest);
  if (options.capture === undefined) throw new InvalidEvidence('--capture is required');
  if (command === 'observe') {
    const capture = fs.existsSync(options.capture) ? fs.readFileSync(options.capture) : null;
    const { payloadBytes, ...observation } = observe({ ...options, capture });
    if (options.payloadOut !== undefined && payloadBytes !== undefined) fs.writeFileSync(options.payloadOut, payloadBytes, { flag: 'wx' });
    console.log(JSON.stringify(observation));
    const seen = observation.payload === undefined ? 'no payload observed'
      : `observed ${observation.payload.bytes} bytes sha256 ${observation.payload.sha256}`;
    console.log(`ISI-5 V008 transaction lane: ${observation.verdict}: ${observation.reason}; ${seen}; expected ${observation.expected.bytes} bytes sha256 ${observation.expected.sha256}`);
  } else if (command === 'vary') {
    if (options.out === undefined) throw new InvalidEvidence('--out is required');
    const result = vary({ ...options, capture: fs.readFileSync(options.capture) });
    fs.writeFileSync(options.out, result.varied, { flag: 'wx' });
    console.log(`ISI-5 V008 transaction lane: varied payload byte ${result.offset} of ${result.flow} in ${result.copiesChanged} captured copy`);
  } else throw new InvalidEvidence('usage: tx-lane.mjs observe|vary --capture FILE --port N ...');
}

if (import.meta.url === pathToFileURL(process.argv[1] ?? '').href) {
  try { main(process.argv.slice(2)); }
  catch (error) {
    console.error(`tx-lane: ${error.message}`);
    process.exit(2);
  }
}
