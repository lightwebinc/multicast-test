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
// For the wire version 1 corpus it holds the text's test vectors 3 and 4 as
// constants, and also reads PROOF, the terms value, the
// proof extension and the signature extension, verifies every BRC-77
// signature from scratch (BRC-42 key derivation and ECDSA over secp256k1, in
// BigInt arithmetic written here), rebuilds the sheet from its PROOF pieces,
// and reads the carrier transaction.
//
//   node tpnil/vectors/verify-interest.mjs tpnil/vectors/multicast-interest-v1.json
//   node tpnil/vectors/verify-interest.mjs tpnil/vectors/multicast-interest-v2.json
//
// Copyright 2026 Lightweb Inc. Licensed under the Apache License, Version 2.0.

import fs from 'node:fs';
import { createHash, createHmac } from 'node:crypto';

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
// Wire version 1: the text's test vectors 3 and 4, typed from the text.
const PRINTED_V1 = {
  'brc223.v1.digest.signed-probe-asking-terms':
    'e3e1f3e8' + '02bf' + '51' + '07' + '01' + '00' + '00' + '00' + '0000' + '0000' +
    '0123456789abcdef' + 'ffc6762020336b01' + '0000000000002001' +
    '0000000000000000' + '00000000' + '00000000' +
    '0000000000000000000000000000000000000000000000000000000000000000' +
    '87' + '008c' + '42423301' +
    '0324653eac434488002cc06bbfb7f10fe18991e35f9fe4302dbea6d2353dc0ab1c' + '00' +
    '6412215726245c2f82b2d2465e102445e3ea7d7c0d47dab01f1b3f11c70278bf' +
    '304402202877f7fbd4db572ffa0af772a1b45886e01591b7240986e980d72b9f2bb5cfe0' +
    '02205437918410c97c1cf26f5383ee320596d0da64beb5d31a0621b242ba26f90605',
  'brc223.v1.ack.terms':
    'e3e1f3e8' + '02bf' + '52' + '00' + '01' + '00' + '00' + '00' + '0000' + '0000' +
    '0123456789abcdef' + 'ffc6762020336b01' + '0000000000002001' +
    '0000000000002001' + '00000000' + '00000000' +
    '0000000000000000000000000000000000000000000000000000000000000000' +
    '0000001e' + '0000012c' + '00000e10' + '06' + '003b' + '01' +
    '027f31ebc5462c1fdce1b737ecff52d37d75dea43ce11c74d25aa297165faa2007' +
    '07' + '02' + '01' + '00000000000003e8' + '00000e10' + '000003f0' + '00010000' + '0000',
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

// The wire version the corpus is for: 0 for multicast-interest-v1.json, 1 for
// multicast-interest-v2.json. Version 1 adds MsgType 0x54 (PROOF).
let WIRE = 0;

// "Header": 40 bytes.
function header(buf) {
  need(buf.length >= 40, 'shorter than the 40-byte header');
  need(buf.length <= 1232, 'longer than 1,232 bytes');
  need(buf.readUInt32BE(0) === 0xe3e1f3e8, 'network magic is not 0xE3E1F3E8');
  need(buf.readUInt16BE(4) === 0x02bf, 'ProtoVer is not 0x02BF');
  const type = buf[6];
  need(type >= 0x50 && type <= (WIRE >= 1 ? 0x54 : 0x53), 'MsgType is not an interest message');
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
    const rec = {
      topicId: toHex(buf.subarray(o, o + 32)), lifetime: buf.readUInt32BE(o + 32),
      extensions: extensions(buf.subarray(o + 38, o + 38 + extLen)),
    };
    // "Proof": type 0x88, a kind byte, then the value; kind 1 is a raw carrier.
    const p = WIRE >= 1 && (rec.extensions || []).find(e => e.type === 0x88 && e.valueHex.length > 0);
    if (p) {
      const v = fromHex(p.valueHex);
      rec.proof = v[0] === 1 ? { kind: 1, carrierTxid: txidOf(v.subarray(1)) } : { kind: v[0] };
    }
    records.push(rec);
    o += 38 + extLen;
  }
  return withSignature({ ...fields(h), records, extensions: extensions(buf.subarray(o)) }, buf, o);
}

function digest(buf) {
  const h = header(buf);
  need(h.type === 0x51, 'not a DIGEST');
  need(buf.length >= 88, 'a DIGEST shorter than 88 bytes');
  const f = { ...fields(h), since: hex64(buf.readBigUInt64BE(40)), setCount: buf.readUInt32BE(48), setDigest: toHex(buf.subarray(56, 88)) };
  if (WIRE < 1) return f;
  // Version 1: a DIGEST has a message extension area after its body.
  return withSignature({ ...f, extensions: extensions(buf.subarray(88)) }, buf, 88);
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
    ...ackTerms(buf.subarray(100 + 4 * h.count)),
  };
}

function ackTerms(area) {
  if (WIRE < 1) return {};
  const t = (extensions(area) || []).find(e => e.type === 0x06);
  return t ? { terms: terms(fromHex(t.valueHex)) } : {};
}

// "Terms": the value of extension 0x06, version 1, 59 bytes; a reader
// ignores what follows.
function terms(buf) {
  need(buf.length >= 59, 'a terms value shorter than 59 bytes');
  need(buf[0] >= 1, 'terms version 0');
  return {
    version: buf[0], door: toHex(buf.subarray(1, 34)), accepts: buf[34], requires: buf[35], flags: buf[36],
    floor: Number(buf.readBigUInt64BE(37)), period: buf.readUInt32BE(45), maxAge: buf.readUInt32BE(49),
    maxObject: buf.readUInt32BE(53), lanePort: buf.readUInt16BE(57),
  };
}

// "PROOF": Kind 1, reserved 3, Total 4, Offset 4, Hash 32, PieceLen 2, the
// piece, then the message extension area.
function proof(buf) {
  const h = header(buf);
  need(h.type === 0x54, 'not a PROOF');
  need(buf.length >= 86, 'a PROOF shorter than 86 bytes');
  const total = buf.readUInt32BE(44), offset = buf.readUInt32BE(48), pieceLen = buf.readUInt16BE(84);
  need(86 + pieceLen <= buf.length, 'the piece runs past the datagram');
  need(offset + pieceLen <= total, 'the piece runs past its object');
  return withSignature({
    ...fields(h), kind: buf[40], total, offset, hash: toHex(buf.subarray(52, 84)), pieceLen,
    extensions: extensions(buf.subarray(86 + pieceLen)),
  }, buf, 86 + pieceLen);
}

// "Signed Mode": extension 0x87, the last of the message's own area, over
// every byte before it. split returns the signed bytes and the value, null
// for an unsigned message; a signature not last, or empty, is refused.
function split(buf, areaStart) {
  const area = extensions(buf.subarray(areaStart));
  need(area !== null, 'the message extension area does not parse');
  const i = area.findIndex(e => e.type === 0x87);
  if (i < 0) return null;
  need(i === area.length - 1, 'the signature is not the last extension');
  const sig = fromHex(area[i].valueHex);
  need(sig.length > 0, 'the signature is empty');
  return { signed: buf.subarray(0, buf.length - 3 - sig.length), sig };
}

// A BRC-77 signature made to anyone: version 0x42423301, the signer's
// compressed key (33), 0x00, the key id (32), then a DER signature that ends
// exactly where its declared length says.
function sigShape(sig) {
  need(sig.length >= 78 && sig.length <= 142, 'not the length of a signature to anyone');
  need(toHex(sig.subarray(0, 4)) === '42423301', 'not BRC-77 version 0x42423301');
  need(sig[4] === 2 || sig[4] === 3, 'the signer key is not a compressed key');
  need(sig[37] === 0, 'made to a recipient, not to anyone');
  const der = sig.subarray(70);
  need(der[0] === 0x30 && der[1] + 2 === der.length, 'the DER signature does not end where its length says');
  return { signerKey: toHex(sig.subarray(4, 37)), keyId: toHex(sig.subarray(38, 70)), derHex: toHex(der) };
}

function withSignature(f, buf, areaStart) {
  if (WIRE < 1) return f;
  let s;
  try { s = split(buf, areaStart); } catch (e) { if (e instanceof Reject) return f; throw e; }
  if (!s) return f;
  try { return { ...f, signature: { signedLength: s.signed.length, ...sigShape(s.sig) } }; } catch (e) { if (e instanceof Reject) return f; throw e; }
}

// secp256k1 in BigInt: affine points, null the point at infinity.
const P = 2n ** 256n - 2n ** 32n - 977n;
const N = 0xfffffffffffffffffffffffffffffffebaaedce6af48a03bbfd25e8cd0364141n;
const G = [0x79be667ef9dcbbac55a06295ce870b07029bfcdb2dce28d959f2815b16f81798n, 0x483ada7726a3c4655da4fbfc0e1108a8fd17b448a68554199c47d08ffb10d4b8n];
const mod = (a, m = P) => ((a % m) + m) % m;
const powm = (b, e, m) => { let r = 1n; b = mod(b, m); for (; e > 0n; e >>= 1n, b = b * b % m) if (e & 1n) r = r * b % m; return r; };
const inv = (a, m = P) => powm(a, m - 2n, m);
function add(a, b) {
  if (!a) return b;
  if (!b) return a;
  if (a[0] === b[0] && mod(a[1] + b[1]) === 0n) return null;
  const l = a[0] === b[0] ? mod(3n * a[0] * a[0] * inv(2n * a[1])) : mod((b[1] - a[1]) * inv(b[0] - a[0]));
  const x = mod(l * l - a[0] - b[0]);
  return [x, mod(l * (a[0] - x) - a[1])];
}
function mul(k, pt) { let r = null; for (; k > 0n; k >>= 1n, pt = add(pt, pt)) if (k & 1n) r = add(r, pt); return r; }
const big = b => BigInt('0x' + (toHex(b) || '0'));
function decompress(b) {
  need(b.length === 33 && (b[0] === 2 || b[0] === 3), 'not a compressed key');
  const x = big(b.subarray(1));
  let y = powm(mod(x * x * x + 7n), (P + 1n) / 4n, P);
  need(mod(y * y) === mod(x * x * x + 7n), 'the key is not on the curve');
  if ((y & 1n) !== BigInt(b[0] & 1)) y = P - y;
  return [x, y];
}
const compress = pt => Buffer.concat([Buffer.from([pt[1] & 1n ? 3 : 2]), Buffer.from(pt[0].toString(16).padStart(64, '0'), 'hex')]);

// BRC-77 verification by anyone: the verifier's key is 1, so the BRC-42
// shared secret is the signer's own key; the signing key is the signer's key
// plus HMAC-SHA256(shared secret, "2-message signing-" + base64(key id))
// times G; the signature is ECDSA over SHA-256 of the signed bytes.
function verify77(signed, sig) {
  sigShape(sig);
  const signer = decompress(sig.subarray(4, 37));
  const invoice = '2-message signing-' + Buffer.from(sig.subarray(38, 70)).toString('base64');
  const h = big(createHmac('sha256', compress(mul(1n, signer))).update(invoice).digest());
  const q = add(signer, mul(mod(h, N), G));
  const der = sig.subarray(70);
  need(der[2] === 2, 'DER r is not an integer');
  const rl = der[3], r = big(der.subarray(4, 4 + rl));
  need(der[4 + rl] === 2, 'DER s is not an integer');
  const sl = der[5 + rl], s = big(der.subarray(6 + rl, 6 + rl + sl));
  need(6 + rl + sl === der.length, 'DER has bytes past s');
  need(r > 0n && r < N && s > 0n && s < N, 'r or s out of range');
  const z = big(sha256(signed)), w = inv(s, N);
  const pt = add(mul(mod(z * w, N), G), mul(mod(r * w, N), q));
  need(pt !== null && mod(pt[0], N) === r, 'the signature does not verify');
}

// "signature" inputs of the invalid list: a version 1 hop takes the message
// as signed only when the signature is placed and shaped as above and verifies.
function signature(buf) {
  const h = header(buf);
  const start = h.type === 0x51 ? 88 : h.type === 0x54 ? 86 + buf.readUInt16BE(84) : null;
  let areaStart = start;
  if (h.type === 0x50) {
    areaStart = 40;
    for (let i = 0; i < h.count; i++) areaStart += 38 + buf.readUInt16BE(areaStart + 36);
  }
  need(areaStart !== null, 'this message carries no signature');
  const s = split(buf, areaStart);
  need(s !== null, 'unsigned');
  verify77(s.signed, s.sig);
  return {};
}

// Bitcoin transactions, for the carrier: txid and the fields the corpus
// records.
const dsha = b => sha256(sha256(b));
const txidOf = raw => toHex(Buffer.from(dsha(raw)).reverse());
function varint(b, o) {
  const f = b[o];
  if (f < 0xfd) return [f, o + 1];
  if (f === 0xfd) return [b.readUInt16LE(o + 1), o + 3];
  if (f === 0xfe) return [b.readUInt32LE(o + 1), o + 5];
  return [Number(b.readBigUInt64LE(o + 1)), o + 9];
}
function readTx(b) {
  let o = 4, n;
  [n, o] = varint(b, o);
  const inputs = [];
  for (let i = 0; i < n; i++) {
    const prev = toHex(Buffer.from(b.subarray(o, o + 32)).reverse()), vout = b.readUInt32LE(o + 32);
    let len; [len, o] = varint(b, o + 36);
    o += len;
    inputs.push({ spends: `${prev}:${vout}`, sequence: b.readUInt32LE(o) });
    o += 4;
  }
  [n, o] = varint(b, o);
  const outputs = [];
  for (let i = 0; i < n; i++) {
    const value = Number(b.readBigUInt64LE(o));
    let len; [len, o] = varint(b, o + 8);
    o += len;
    outputs.push(value);
  }
  need(o + 4 === b.length, 'the transaction does not end after its lock time');
  return { inputs, outputs, lockTime: b.readUInt32LE(o) };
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

const DECODERS = { announce, digest, ack, resync, scope, delivery, proof, terms, signature };

// Compare by canonical JSON (sorted keys), so field order never matters.
const canon = v => Array.isArray(v) ? `[${v.map(canon).join(',')}]`
  : v && typeof v === 'object' ? `{${Object.keys(v).sort().map(k => `${JSON.stringify(k)}:${canon(v[k])}`).join(',')}}`
  : JSON.stringify(v);

const corpus = JSON.parse(fs.readFileSync(process.argv[2], 'utf8'));
WIRE = corpus.wireVersion || 0;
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
const pieces = [];
if (WIRE >= 1) checkObjects();
for (const v of corpus.vectors) {
  try {
    const buf = fromHex(v.hex);
    if (v.printedInTheText) {
      if ((WIRE >= 1 ? PRINTED_V1 : PRINTED)[v.id] !== v.hex) throw new Error('the bytes are not the bytes printed in the BRC text');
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
    if (got.signature) {
      const n = got.signature.signedLength;
      verify77(buf.subarray(0, n), buf.subarray(n + 3));
      if (got.signature.signerKey !== corpus.objects.minterIdentity) throw new Error('signed by a key other than the minter');
    }
    if (v.kind === 'proof') {
      if (got.hash !== corpus.objects.sheet.sha256 || got.total * 2 !== corpus.objects.sheet.hex.length) throw new Error('the piece is not of the sheet');
      if (got.version >= 1) pieces.push({ offset: got.offset, bytes: buf.subarray(86, 86 + got.pieceLen) });
    }
    if (v.kind === 'announce') {
      for (const r of got.records) {
        const p = (r.extensions || []).find(e => e.type === 0x88);
        if (p && p.valueHex.slice(2) !== corpus.objects.carrier.hex) throw new Error('the proof is not the carrier');
      }
    }
    console.log(`independent ${v.id} decodes to the corpus fields`);
  } catch (e) {
    fail(v.id, e.message);
  }
}
for (const id of Object.keys(WIRE >= 1 ? PRINTED_V1 : PRINTED)) if (!seen.has(id)) fail(id, 'a vector printed in the BRC text is missing from the corpus');
if (WIRE >= 1) {
  // The version 1 pieces, in any order, make the sheet whole.
  const sheet = fromHex(corpus.objects.sheet.hex), made = Buffer.alloc(sheet.length);
  let covered = 0;
  for (const p of pieces) { p.bytes.copy(made, p.offset); covered += p.bytes.length; }
  if (covered !== sheet.length || !made.equals(sheet)) fail('objects.sheet', 'the PROOF pieces do not make the sheet');
  else console.log('independent: the PROOF pieces make the sheet, and its SHA-256 is their Hash');
}

// The sheet is Atomic BEEF (BRC-95): 0x01010101 and its subject's txid. The
// carrier spends the stamp, pays nothing (its one output is the stamp's
// value), and cannot be mined: sequence 0 with a lock time of 4102444800.
function checkObjects() {
  try {
    const o = corpus.objects, sheet = fromHex(o.sheet.hex), carrier = fromHex(o.carrier.hex);
    need(toHex(sha256(sheet)) === o.sheet.sha256, 'the sheet SHA-256');
    need(toHex(sheet.subarray(0, 4)) === '01010101', 'the sheet is not Atomic BEEF');
    need(toHex(Buffer.from(sheet.subarray(4, 36)).reverse()) === o.sheet.txid, 'the Atomic BEEF subject is not the sheet txid');
    const tx = readTx(carrier);
    need(txidOf(carrier) === o.carrier.txid, 'the carrier txid');
    need(tx.inputs.length === 1 && tx.outputs.length === o.carrier.outputs && tx.outputs.length === 1, 'the carrier is not one input and one output');
    need(tx.inputs[0].spends === o.carrier.spends && o.carrier.spends === `${o.sheet.txid}:0`, 'the carrier does not spend the sheet');
    need(tx.inputs[0].sequence === o.carrier.sequence && tx.lockTime === o.carrier.lockTime, 'sequence or lock time');
    need(tx.outputs[0] === o.carrier.value && o.carrier.value === o.stampValue, 'the carrier pays a fee or keeps less than the stamp');
    need(tx.inputs[0].sequence !== 0xffffffff && tx.lockTime === 4102444800, 'the carrier could be mined');
    console.log('independent: the sheet and the carrier read as the corpus says');
  } catch (e) {
    fail('objects', e.message);
  }
}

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
