#!/usr/bin/env node
// verify-interest.mjs is the independent half of the multicast topic interest
// conformance corpus. It decodes every vector from the layouts in the BRC-223
// text alone, with no code shared with the reference implementation and only
// Node.js built-ins, recomputes the derived values (each TopicID, the set
// digest of every vector that states its held set, ScopeGen, a topic's group,
// the form a receiver sends a scope in), holds the bytes of the BRC's own
// three test vectors as constants, and requires every invalid input to be
// rejected.
//
//   node tpnil/vectors/verify-interest.mjs tpnil/vectors/multicast-interest-v1.json
//
// Copyright 2026 Lightweb Inc. Licensed under the Apache License, Version 2.0.

import fs from 'node:fs';
import { createHash } from 'node:crypto';

const fromHex = s => {
  if (!/^([0-9a-f]{2})*$/.test(s)) throw new Error('not lower-case hex of whole bytes');
  return Buffer.from(s, 'hex');
};
const toHex = b => Buffer.from(b).toString('hex');
const sha256 = b => createHash('sha256').update(b).digest();
const hex64 = v => v.toString(16).padStart(16, '0');
const hex32 = v => v.toString(16).padStart(8, '0');
const hex16 = v => v.toString(16).padStart(4, '0');

class Reject extends Error {}
const need = (ok, why) => { if (!ok) throw new Reject(why); };

// The test vectors as printed in the BRC text ("Test Vectors" 1 to 3), typed
// here from the text and not taken from the corpus.
const PRINTED = {
  'brc223.header.every-field':
    'e3e1f3e8' + '02bf' + '53' + 'a5' + '07' + '03' + '00' + '00' + '0000' + '0000' +
    '1122334455667788' + '99aabbccddeeff00' + '0102030405060708',
  'brc223.announce.one-record-with-delivery':
    'e3e1f3e8' + '02bf' + '50' + '03' + '00' + '00' + '00' + '00' + '0001' + '0000' +
    '0123456789abcdef' + 'ffc6762020336b01' + '0000000000001001' +
    'a34ce5a92186884fab55d00dc959372a' + '0d7de471c87ef6ae3571c8a61d5481ee' +
    'ffffffff' + '0019' + '01' + '0016' + '01' + '01' + '06' + '00' + '23d3' +
    '20010db8000000000000000000000010',
  'brc223.ack.address-not-honored':
    'e3e1f3e8' + '02bf' + '52' + '00' + '00' + '00' + '00' + '00' + '0001' + '0000' +
    '0123456789abcdef' + 'ffc6762020336b01' + '0000000000001001' +
    '0000000000001001' + '00000001' + '00000000' +
    'a34ce5a92186884fab55d00dc959372a' + '0d7de471c87ef6ae3571c8a61d5481ee' +
    '0000001e' + '0000012c' + '00000e10' + '0000' + '80' + '00',
  'brc223.scope.list':
    '01' + '08' + '00' + '00' + '01000000000000000000000000000000' + '0002' + '1001' + '10fe',
};
const PRINTED_SCOPE_GEN = '89b344fc';
const PRINTED_GROUP_OF_TM_EXAMPLE = '10a3';

// CRC-32C (Castagnoli), reflected, polynomial 0x82F63B78.
const CRC_TABLE = (() => {
  const t = new Uint32Array(256);
  for (let i = 0; i < 256; i++) {
    let c = i;
    for (let k = 0; k < 8; k++) c = c & 1 ? (c >>> 1) ^ 0x82f63b78 : c >>> 1;
    t[i] = c >>> 0;
  }
  return t;
})();
function crc32c(buf) {
  let c = 0xffffffff;
  for (const b of buf) c = CRC_TABLE[(c ^ b) & 0xff] ^ (c >>> 8);
  return (c ^ 0xffffffff) >>> 0;
}

// "Header": 40 bytes.
function header(buf) {
  need(buf.length >= 40, 'shorter than the 40-byte header');
  need(buf.length <= 1232, 'longer than 1,232 bytes');
  need(buf.readUInt32BE(0) === 0xe3e1f3e8, 'network magic is not 0xE3E1F3E8');
  need(buf.readUInt16BE(4) === 0x02bf, 'ProtoVer is not 0x02BF');
  const type = buf[6];
  need(type >= 0x50 && type <= 0x53, 'MsgType is not an interest message');
  return {
    type, flags: buf[7], version: buf[8], hops: buf[9], result: buf[10], count: buf.readUInt16BE(12),
    senderId: hex64(buf.readBigUInt64BE(16)), token: hex64(buf.readBigUInt64BE(24)), seq: hex64(buf.readBigUInt64BE(32)),
  };
}

// "Extensions": Type 1, Length 2, Value; the run ends exactly at the end. An
// area that does not parse is null and the datagram stands: a receiver refuses
// the records it applies to (status 0x05), and a sender ignores it in an ACK.
function extensions(area) {
  const out = [];
  let o = 0;
  while (o < area.length) {
    if (area.length - o < 3) return null;
    const len = area.readUInt16BE(o + 1);
    if (area.length - o - 3 < len) return null;
    out.push({ type: area[o], valueHex: toHex(area.subarray(o + 3, o + 3 + len)) });
    o += 3 + len;
  }
  return out;
}

const fields = h => { const { type, ...rest } = h; return rest; };

function announce(buf) {
  const h = header(buf);
  need(h.type === 0x50, 'not an ANNOUNCE');
  need(h.count * 38 <= buf.length - 40, 'Count records do not fit the datagram');
  const records = [];
  let o = 40;
  for (let i = 0; i < h.count; i++) {
    need(buf.length - o >= 38, 'a record runs past the datagram');
    const extLen = buf.readUInt16BE(o + 36);
    need(buf.length - o - 38 >= extLen, 'ExtLen runs past the datagram');
    records.push({
      topicId: toHex(buf.subarray(o, o + 32)), lifetime: buf.readUInt32BE(o + 32),
      extensions: extensions(buf.subarray(o + 38, o + 38 + extLen)),
    });
    o += 38 + extLen;
  }
  return { ...fields(h), records, extensions: extensions(buf.subarray(o)) };
}

function digest(buf) {
  const h = header(buf);
  need(h.type === 0x51, 'not a DIGEST');
  need(buf.length >= 88, 'a DIGEST shorter than 88 bytes');
  return { ...fields(h), since: hex64(buf.readBigUInt64BE(40)), setCount: buf.readUInt32BE(48), setDigest: toHex(buf.subarray(56, 88)) };
}

function ack(buf) {
  const h = header(buf);
  need(h.type === 0x52, 'not an ACK');
  const body = !(h.result === 1 || h.result === 5); // token and version answers are the header alone
  if (!body) return { ...fields(h), body };
  need(buf.length >= 100, 'the ACK body is not whole');
  need(h.count * 4 <= buf.length - 100, 'Count statuses do not fit the datagram');
  const statuses = [];
  for (let i = 0; i < h.count; i++) {
    const o = 100 + 4 * i;
    statuses.push({ index: buf.readUInt16BE(o), status: buf[o + 2] });
  }
  return {
    ...fields(h), body,
    lastSeq: hex64(buf.readBigUInt64BE(40)), setCount: buf.readUInt32BE(48), scopeGen: hex32(buf.readUInt32BE(52)),
    setDigest: toHex(buf.subarray(56, 88)),
    lifetimeMin: buf.readUInt32BE(88), lifetimeDefault: buf.readUInt32BE(92), lifetimeMax: buf.readUInt32BE(96),
    statuses, extensions: extensions(buf.subarray(100 + 4 * h.count)),
  };
}

function resync(buf) {
  const h = header(buf);
  need(h.type === 0x53, 'not a RESYNC');
  need(buf.length === 40, 'a RESYNC is the header alone');
  return fields(h);
}

// "Delivered Scope".
const groupOf = (domain, bits, topicId) =>
  (domain << 12) + (bits === 0 ? 0 : fromHex(topicId).readUInt32BE(0) >>> (32 - bits));

function scope(buf, topics) {
  need(buf.length >= 22, 'shorter than the fixed part');
  const domain = buf[0], bits = buf[1], all = (buf[2] & 0x01) !== 0, bitmap = (buf[2] & 0x02) !== 0;
  need(domain <= 0x0e, 'domain above 0x0E');
  need(bits <= (domain === 0 ? 12 : 15), 'ShardBits outside the plane');
  const base = domain << 12, width = 2 ** bits;
  need(base + width <= 0xf800, 'the plane runs past 0xF800');
  const n = buf.readUInt16BE(20);
  const groups = [];
  if (all) {
    need(n === 0 && buf.length === 22, 'All carries nothing');
  } else if (bitmap) {
    need(n === Math.ceil(width / 8) && buf.length === 22 + n, 'the bitmap is not the width of the plane');
    for (let i = 0; i < n * 8; i++) {
      if (!(buf[22 + (i >> 3)] & (1 << (i & 7)))) continue;
      need(i < width, 'a bit past the width of the plane is set');
      groups.push(base + i);
    }
  } else {
    need(buf.length === 22 + 2 * n, 'the list is not 2N bytes');
    for (let i = 0; i < n; i++) {
      const g = buf.readUInt16BE(22 + 2 * i);
      need(g >= base && g < base + width, 'a group outside the plane');
      need(i === 0 || g > groups[i - 1], 'the list is not strictly ascending');
      groups.push(g);
    }
  }
  const example = groupOf(domain, bits, topics.tm_example);
  // "A receiver sends the list when its 2N bytes are no more than the bitmap's length, the bitmap otherwise."
  const receiverForm = all ? !bitmap : (2 * groups.length <= Math.ceil(width / 8)) !== bitmap;
  return {
    domain, shardBits: bits, all, generationId: toHex(buf.subarray(4, 20)), groups: groups.map(hex16),
    // ScopeGen is the checksum of the value a receiver sends; a sender takes it from the ACK.
    scopeGen: receiverForm ? hex32(crc32c(buf) || 1) : '',
    groupOfTmExample: hex16(example), containsTmExample: all || groups.includes(example), receiverForm,
  };
}

// "Delivery Addresses".
function ipv6Text(b) {
  const words = [];
  for (let i = 0; i < 16; i += 2) words.push(b.readUInt16BE(i));
  let best = -1, bestLen = 0;
  for (let i = 0; i < 8; i++) {
    let j = i;
    while (j < 8 && words[j] === 0) j++;
    if (j - i > bestLen && j - i >= 2) { best = i; bestLen = j - i; }
  }
  const part = w => w.map(x => x.toString(16)).join(':');
  return best < 0 ? part(words) : `${part(words.slice(0, best))}::${part(words.slice(best + bestLen))}`;
}

const multicast = a => a.length === 4 ? (a[0] & 0xf0) === 0xe0 : a[0] === 0xff;
const addressText = a => a.length === 4 ? [...a].join('.') : ipv6Text(a);

function delivery(buf) {
  need(buf.length >= 6, 'shorter than the fixed part');
  const kind = buf[0], family = buf[2];
  need(kind >= 1 && kind <= 3, 'unknown kind');
  need(family === 4 || family === 6, 'unknown family');
  const size = family === 4 ? 4 : 16;
  need(buf.length === 6 + size * (kind === 3 ? 2 : 1), 'the value does not end where its fields do');
  const addr = buf.subarray(6, 6 + size);
  need(kind === 1 ? !multicast(addr) && addr.some(x => x !== 0) : multicast(addr), 'the address does not suit the kind');
  let source = '';
  if (kind === 3) {
    const src = buf.subarray(6 + size);
    need(!multicast(src), 'the Source is a multicast address');
    source = addressText(src);
  }
  return { kind, encoding: buf[1], address: addressText(addr), port: buf.readUInt16BE(4), source };
}

const DECODERS = { announce, digest, ack, resync, scope, delivery };

// Compare by canonical JSON (sorted keys), so field order never matters.
const canon = v => Array.isArray(v) ? `[${v.map(canon).join(',')}]`
  : v && typeof v === 'object' ? `{${Object.keys(v).sort().map(k => `${JSON.stringify(k)}:${canon(v[k])}`).join(',')}}`
  : JSON.stringify(v);

const corpus = JSON.parse(fs.readFileSync(process.argv[2], 'utf8'));
let failures = 0;
const fail = (id, why) => { failures++; console.log(`FAIL ${id}: ${why}`); };

for (const [name, id] of Object.entries(corpus.topics)) {
  if (toHex(sha256(Buffer.from(name, 'ascii'))) !== id) fail(`topic ${name}`, 'the TopicID is not SHA-256 of the name');
}
const xor = names => {
  const d = Buffer.alloc(32);
  for (const n of names) fromHex(corpus.topics[n]).forEach((b, i) => { d[i] ^= b; });
  return toHex(d);
};

const seen = new Set();
for (const v of corpus.vectors) {
  try {
    const buf = fromHex(v.hex);
    if (v.printedInTheText) {
      if (PRINTED[v.id] !== v.hex) throw new Error('the bytes are not the bytes printed in the BRC text');
      seen.add(v.id);
    }
    const got = DECODERS[v.kind](buf, corpus.topics);
    if (canon(got) !== canon(v.fields)) throw new Error(`fields differ:\n  decoded ${canon(got)}\n  corpus  ${canon(v.fields)}`);
    if (Array.isArray(v.heldTopics)) {
      if (got.setCount !== v.heldTopics.length) throw new Error('SetCount is not the size of the held set');
      if (got.setDigest !== xor(v.heldTopics)) throw new Error('SetDigest is not the XOR of the held TopicIDs');
    }
    if (v.kind === 'ack' && got.body) {
      const carried = (got.extensions || []).find(e => e.type === 0x02);
      if (carried) {
        const s = scope(fromHex(carried.valueHex), corpus.topics);
        if (s.scopeGen !== got.scopeGen) throw new Error('ScopeGen is not the CRC-32C of the scope carried');
      }
    }
    if (v.kind === 'announce') {
      // Every delivery address carried, in a record's area or the message's, must parse.
      for (const area of [got.extensions, ...got.records.map(r => r.extensions)]) {
        for (const e of area || []) if (e.type === 0x01) delivery(fromHex(e.valueHex));
      }
    }
    if (v.id === 'brc223.scope.list' && (got.scopeGen !== PRINTED_SCOPE_GEN || got.groupOfTmExample !== PRINTED_GROUP_OF_TM_EXAMPLE || got.containsTmExample)) {
      throw new Error('ScopeGen or the group of tm_example is not what the BRC text prints');
    }
    console.log(`independent ${v.id} decodes to the corpus fields`);
  } catch (e) {
    fail(v.id, e.message);
  }
}
for (const id of Object.keys(PRINTED)) if (!seen.has(id)) fail(id, 'a vector printed in the BRC text is missing from the corpus');

for (const v of corpus.invalid) {
  try {
    DECODERS[v.kind](fromHex(v.hex), corpus.topics);
    fail(v.id, 'accepted');
  } catch (e) {
    if (e instanceof Reject) console.log(`independent ${v.id} rejected: ${e.message}`);
    else fail(v.id, e.message);
  }
}

if (failures) {
  console.log(`independent: ${failures} failure(s)`);
  process.exit(1);
}
console.log(`independent: ${corpus.vectors.length} vectors and ${corpus.invalid.length} rejects agree with the BRC-223 text`);
