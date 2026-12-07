# Transaction-lane observer

`tx-lane.mjs` reads a passive packet capture taken between the delivery edge
and the processor bridge, reassembles what the transaction lane's TCP
connections carried toward the bridge, and compares it with a fixture by byte
count and SHA-256. It needs only Node.js, and reads nothing from the system
under observation.

It is a second oracle for [TPNIL](https://github.com/p2ppsr/interop) ISI-5
V008. TPNIL's own verifier, `infra/isi5/v008/verify.py` in that repository,
uses Python and TShark; the two share no code.

| Verdict | Meaning |
| --- | --- |
| PASS | Exactly one delivery, equal to the fixture in byte count and SHA-256 |
| FAIL | A changed byte, a different transaction, a second delivery, lane traffic without payload, or (with `--source`) a delivery from another address than the delivery edge's |
| BLOCKED | No capture, an empty capture, no lane packets in it, or a stream with a hole |

`observe` exits 0 for a completed PASS, FAIL or BLOCKED evaluation and 2 for
invalid evidence. `vary` writes a copy of a capture with one lane payload byte
changed, for the replay that `observe` must reject.

```sh
node tpnil/observer/tx-lane.mjs observe --capture lane.pcap --port 8725 \
  --host <bridge address> --expect-bytes <n> --expect-sha256 <hex>
node --test tpnil/observer/tx-lane.test.mjs
```

| File | Purpose |
| --- | --- |
| `tx-lane.mjs` | The observer. Its header lists what a capture cannot show |
| `tx-lane.test.mjs` | Sixteen tests over synthetic captures: every one-byte variation, a different transaction, second deliveries, retransmissions, holes, missing captures |
| `cross-check.sh` | Runs the observer over one V008 evidence directory that TPNIL's run retained and compares the two verdicts |

The 2026-12-02 runs TPNIL retained and this repository's own runs of
2026-11-24 agree under both oracles.
