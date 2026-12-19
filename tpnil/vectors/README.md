# Multicast frame conformance vectors

[`multicast-frames-v1.json`](multicast-frames-v1.json) is a conformance corpus
for the wire formats of the multicast delivery fabric, pinned to BRCs commit
`99ee33ea5980313a5c2b01a02a1e42569d981fd6`:

| Vectors | Standards | Covers |
| --- | --- | --- |
| `brc124.frame.example`, `brc124.legacy-frame.example` | BRC-124, BRC-12 | The transaction frame and the legacy frame of the BRC-124 examples, header bytes as printed |
| `brc128.ef-payload` | BRC-128, BRC-30 | An Extended Format payload in an unchanged `0x02` frame, and its detection |
| `brc129.group-index`, `brc124.hashkey` | BRC-129, BRC-124 | Group index and address at four shard widths; the HashKey flow identifier |
| `brc130.two-fragments` | BRC-130 | The two-fragment example, reassembly and the reassembly hash |
| `brc135.header-frame` | BRC-135 | The header-lane frame of a real 80-byte header |
| `brc149.record-frame-delivery.*`, `brc148.plane-group` | BRC-148, BRC-149 | Submission record, BEEF object frame and delivery record for a real Atomic BEEF object, with and without a label topic; the BEEF plane group at zero and four bits |
| `invalid` | BRC-124, BRC-149 | Seven inputs every decoder must reject |

Two oracles check it, and they share no code:

- **Reference**: `go run ./tpnil/cmd/vectors-check tpnil/vectors/multicast-frames-v1.json`
  decodes every vector with the released shard-common decoders. For a
  submission record it applies the grammar and then the object-marker gate,
  which shard-common leaves to its caller and the ingress applies.
- **Independent**: `node tpnil/vectors/verify.mjs tpnil/vectors/multicast-frames-v1.json`
  decodes the same bytes from the BRC layouts alone, with Node.js built-ins
  only, and recomputes every derived value: SHA-256, SHA-256d, XXH64, group
  indices and RFC 5952 addresses.

`go run ./tpnil/cmd/vectors-gen` regenerates the corpus from the reference
encoders and the inputs under [`inputs/`](inputs/): an Extended Format
transaction, an Atomic BEEF object and a block header from the laboratory's
regtest chain. It asserts the header bytes the BRC examples print before it
writes anything.

## Multicast topic interest vectors

[`multicast-interest-v1.json`](multicast-interest-v1.json) is a conformance
corpus for the Multicast Topic Interest Protocol, the control protocol a host
uses to tell the next hop which topics it wants: BRC-223 at wire version 0,
merged as BRCs pull request 391 (commit `8c1a7f4d`).

| Vectors | Clause | Covers |
| --- | --- | --- |
| `brc223.header.every-field` | Header | Every header field at its offset: the text's test vector 1 |
| `brc223.announce.*` | ANNOUNCE, Extensions | One record with a delivery address (test vector 2), an empty ANNOUNCE, a withdrawal with a set and a message extension, a default address in the message area, a record whose extension area does not parse |
| `brc223.digest.*` | DIGEST | First contact, a refresh over three topics, the end of a replay, a probe |
| `brc223.ack.*` | ACK, Statuses | The answer of test vector 2, the token and version answers (header alone), a mismatch, an answer carrying a scope and two statuses |
| `brc223.resync.every-sender` | RESYNC | The header alone |
| `brc223.scope.*` | Delivered Scope | The list of test vector 3 with its ScopeGen and a topic's group, a bitmap, every group, zero shard bits, an empty list, a list a sender must accept where a receiver would send a bitmap |
| `brc223.delivery.*` | Delivery Addresses | Unicast IPv6 and IPv4, a multicast group, a source-specific group |
| `invalid` | Transport, Header, messages, Delivered Scope, Delivery Addresses | 31 inputs every decoder must reject: 10 datagrams, 12 scope values, 9 delivery addresses. Each breaks one rule |

The same two-oracle rule applies:

- **Reference**: `cd tpnil/interest-vectors && go run . check ../vectors/multicast-interest-v1.json`
  decodes every input with shard-common v0.31.2 and compares each field with
  the corpus. It encodes each ANNOUNCE, DIGEST, ACK, RESYNC and delivery
  address again and requires the same bytes, and builds each scope again to
  say whether it is in the form a receiver sends. `go run . gen` regenerates
  the corpus. It is its own Go module because the rest of this repository pins
  an earlier shard-common. The bytes are unchanged since shard-common v0.29.0.
- **Independent**: `node tpnil/vectors/verify-interest.mjs tpnil/vectors/multicast-interest-v1.json`
  decodes from the layouts in the text alone. It recomputes each TopicID
  (SHA-256 of the name), the set digest of every vector that states its held
  set (XOR of the TopicIDs), ScopeGen (CRC-32C of the scope value), a topic's
  group and the form a receiver sends a scope in. It holds the bytes of the
  text's three test vectors (four byte strings) as constants and requires the
  corpus to carry exactly those.

Limits, stated so the corpus is not read for more than it shows:

- The field values of the vectors the text does not print come from the
  reference encoders. The independent oracle shows that the text's layouts
  decode those bytes to the same values; only the text's own vectors are
  anchored to bytes printed outside both oracles.
- It covers what a decoder accepts and rejects. What a receiver does with a
  well-formed message (a zero SenderID, Hops in an ACK, the order of the
  lifetimes, an IPv4-mapped address, trailing bytes after a token answer) and
  all session behavior (replay, expiry, relays) are tested in shard-common's
  `interest` package.
- An extension area that does not parse does not make its datagram invalid:
  the text refuses the records the area applies to. The corpus records such
  an area as `null`.
- ScopeGen is recorded only for a scope in the form a receiver sends. A
  sender takes it from the ACK and never computes it.

### Wire version 1

[`multicast-interest-v2.json`](multicast-interest-v2.json) covers wire version
1 in two parts. The `brc223.v1` vectors are signed mode, as the BRC-223
amendment for wire version 1 offers it (not yet merged). The `postage` vectors
are this implementation's admission by proof: the terms a hop offers, the
proof extension, the PROOF message and their statuses. They are not part of
BRC-223, which only reserves their code points. Version 1 changes no version 0
message, so an implementation passes both corpora.

| Vectors | Clause | Covers |
| --- | --- | --- |
| `brc223.v1.digest.*` | DIGEST, Signed Mode | A signed probe: the amendment's test vector 3. A signed refresh |
| `brc223.v1.announce.signed` | ANNOUNCE, Signed Mode | A signed ANNOUNCE |
| `brc223.v1.ack.*` | ACK, Signed Mode | The answer to the probe, a matching digest, result 7 |
| `postage.v1.*`, `postage.v0.*` | this implementation, not BRC-223 | A probe asking for terms (flag 0x04), the terms (0x06), a record with a proof (0x88, kind 1: a postage carrier), a sheet of stamps in two signed PROOF pieces, statuses 0x07 to 0x09 and note 0x83, unsupported (0x05) at a hop that takes no proof objects, and what a version 0 peer is told when it meets them |
| `invalid` | Header, Signed Mode; postage | 11 inputs: a message type, 5 signatures a hop does not take (not last, empty, trailing bytes after the DER, made to a recipient, over other bytes); postage: 3 PROOF datagrams and 2 terms values |

`objects` holds the proof objects: the sheet and the carrier of the topic
interest case of bcommon's Internet Postage vectors
(`bcommon/testdata/vectors/postage-v1.json`, cases `interest sheet` and
`interest: pass on a held sheet`), copied byte for byte, with the file's
SHA-256. Those vectors test the postage check itself; this corpus tests how
the wire carries it.

- **Reference**: `cd tpnil/interest-vectors && go run . check2 ../vectors/multicast-interest-v2.json`
  decodes and encodes every input with shard-common v0.31.2, verifies every
  signature with bcommon's `interestsig` (the check a hop runs), parses the
  terms with bcommon's `door`, and checks `objects` against the postage
  vectors of bcommon v0.58.1. It then replays the scenario through a real
  `interest.Receiver` and requires its answers to be the corpus ACKs, token
  aside. `go run . gen2` regenerates the corpus, with the same bytes each time.
- **Independent**: the same `verify-interest.mjs`, given this file, holds the
  bytes of the amendment's test vector 3 as a constant, verifies each BRC-77
  signature from scratch (BRC-42 key derivation and ECDSA over secp256k1 in
  BigInt arithmetic, Node.js built-ins only), and for the postage vectors
  reads PROOF, terms and the proof extension, rebuilds the sheet from its
  pieces, and reads the carrier: it spends the stamp, pays no fee, and cannot
  be mined (sequence 0, lock time 4102444800).

Limits:

- A sender's BRC-77 key id is random. The corpus fixes one per vector so it
  is reproducible; the signatures verify either way.
- The authorizer in the receiver replay is the smallest the scenario needs:
  it verifies signatures, asks for a proof for every topic past a quota of 0,
  and takes any proof and any object. Whether a carrier and a sheet pass the
  postage check is bcommon's to show, in its own vectors.
- Proof kinds 2 (channel) and 3 (contract), and object kinds 2 to 4, have no
  vectors: nothing takes them yet.

Copyright 2026 Lightweb Inc. (https://lightweb.net). Licensed under the Apache
License, Version 2.0.
