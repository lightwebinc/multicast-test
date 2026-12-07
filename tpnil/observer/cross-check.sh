#!/bin/bash
# cross-check.sh: run this repository's transaction-lane observer over one
# V008 evidence directory that TPNIL's own run retained, and compare the two
# verdicts.
#
#   tpnil/observer/cross-check.sh EVIDENCE-DIR
#
# EVIDENCE-DIR is a repetition directory written by TPNIL's
# infra/isi5/v008/run.sh, for example
# journals/component-qualification/2026-12-02/isi5-v008-independent/run-<id>/attempt-1-repetition-1
# in p2ppsr/interop. It holds plan.json, fixture.ef, lane.pcap and result.json.
# Nothing is written. Exit 0 when both oracles report one delivery with the
# same SHA-256, equal to the frozen fixture's.
set -euo pipefail
HERE=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
DIR=${1:?usage: cross-check.sh EVIDENCE-DIR}
for f in plan.json fixture.ef lane.pcap result.json; do
	[ -f "$DIR/$f" ] || { echo "cross-check: no $f in $DIR" >&2; exit 2; }
done
read -r PORT BYTES SHA HOSTS < <(python3 -I -c 'import json, sys
p = json.load(open(sys.argv[1]))
print(p["port"], p["fixtureBytes"], p["fixtureSha256"], " ".join(p["receiverAddresses"]))' "$DIR/plan.json")
# The expectation comes from the retained fixture, not from the plan's copy.
[ "$(wc -c < "$DIR/fixture.ef" | tr -d ' ')" = "$BYTES" ] && [ "$(sha256sum < "$DIR/fixture.ef" | cut -d' ' -f1)" = "$SHA" ] ||
	{ echo "cross-check: fixture.ef differs from the plan" >&2; exit 2; }
HOST_ARGS=()
for h in $HOSTS; do HOST_ARGS+=(--host "$h"); done
OURS=$(node "$HERE/tx-lane.mjs" observe --capture "$DIR/lane.pcap" --port "$PORT" "${HOST_ARGS[@]}" \
	--expect-bytes "$BYTES" --expect-sha256 "$SHA" | head -1)
python3 -I -c 'import json, sys
ours, theirs = json.loads(sys.argv[1]), json.load(open(sys.argv[2]))
mine = (ours["verdict"], ours["payload"]["bytes"], ours["payload"]["sha256"])
streams = theirs["streams"]
lab = (theirs["outcome"], streams[0]["bytes"] if len(streams) == 1 else None, streams[0]["sha256"] if len(streams) == 1 else None)
print("this observer:  ", *mine)
print("TPNIL verifier: ", *lab)
agree = mine == lab and mine[0] == "PASS" and mine[2] == theirs["fixtureSha256"]
print("cross-check:", "AGREE" if agree else "DIFFER")
sys.exit(0 if agree else 1)' "$OURS" "$DIR/result.json"
