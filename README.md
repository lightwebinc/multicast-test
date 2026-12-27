# multicast-test

> Part of the [**BSV Layered Multicast**](https://github.com/lightwebinc/bsv-multicast) open-source project; see the main repository for the full architecture, design docs, and BRC specifications.

End-to-end test suite for the Bitcoin multicast sharding pipeline. Validates
[`shard-proxy`](https://github.com/lightwebinc/shard-proxy),
[`shard-listener`](https://github.com/lightwebinc/shard-listener),
[`retry-endpoint`](https://github.com/lightwebinc/retry-endpoint),
[`subtx-generator`](https://github.com/lightwebinc/subtx-generator),
[`beef-generator`](https://github.com/lightwebinc/beef-generator),
and [`shard-manifest`](https://github.com/lightwebinc/shard-manifest)
working together over an IPv6 multicast fabric.

The suite is a Go Docker harness (`harness/`): scenario tests driven by
`go test`, with the components in containers on `fd10::/64`. Host-level
deployment testing is outside this suite.

![A Go test harness builds and runs the pipeline in containers on an isolated IPv6 bridge, disturbs the network and asserts on the metrics](docs/figures/harness.svg)

```
 source ──► proxy (ingress) ──► multicast fabric ──► listener1 / listener2 / listener3
                                      │                 │       │  NACK (escalating)    sink
                                      ▼          mc-egress      │  ① retry1 (T0/P128) → MISS
                                    retry1              │       │  ② retry2 (T0/P64)  → MISS
                                    retry2              │       │  ③ retry3 (T1/P128) → ACK
                                    retry3 ◄────────────│───────┘
                                      └──► multicast fabric (retransmit → listeners)
                                    listener4 ◄─────────┘  (link-local subscriber, scenario 05)
```

## Quickstart: Go Docker harness

### Prerequisites

Docker, Go 1.26.2 or later, the host tools `ip`, `tc`, `nsenter`, `ip6tables`
and `nft`, and root (the harness sets the bridge's multicast options and
applies loss and firewall rules to the containers' interfaces and network
namespaces). The harness compiles component binaries from **sibling
checkouts**; clone the component repos side by side under one parent
directory:

```
<parent>/
├── multicast-test      (this repo)
├── shard-common
├── shard-proxy
├── shard-listener
├── retry-endpoint
├── subtx-generator
├── beef-generator      (BEEF scenarios 92–98, 100)
└── shard-manifest      (scenarios 64, 72b, 73)
```

Every run builds the `shard-proxy`, `shard-listener`, `retry-endpoint`,
`subtx-generator` and `beef-generator` images before the first scenario (an
existing image is reused), so those checkouts are needed whichever scenarios
run. The `shard-manifest` image is built by the scenarios that run an
announcer (64, 72b), its binary by scenario 73.

If the parent directory has a `go.work` listing the repos, the builder uses
it; otherwise it injects a temporary `replace` directive pointing at the
sibling `shard-common` checkout.

### Running

```bash
make test          # all harness scenarios (over an hour; 90 min timeout)
make test-quick    # tier-1 filter scenarios (~60s)
make test-retransmit  # NACK/retransmit scenarios
make test-subtree-announce  # BRC-127 subtree announce scenarios
make test-frag     # fragmentation scenarios
make test-block    # BRC-131/132/134/135 block / subtree / anchor / header scenarios
make test-bgp      # BGP ingress / anycast scenarios (all skip: deferred)
make test-dedup    # dedup scenarios (TxID, egress, retransmit)
make test-ssm      # SSM scenarios (RFC 4607)
make test-manifest # BRC-139 manifest / auto-shard-config scenarios
make test-coalesce # BRC-142 coalescing / bundle-frame scenarios
make test-beef     # BRC-148 BEEF object plane scenarios
make test-misc     # baseline scenarios outside a themed group
make test-one T=TestScenario36_AnchorDelivery  # a single test, by its full function name
make help          # show all targets
```

Individual scenarios:

```bash
sudo go test ./harness/scenarios/... -v -run TestScenario01
```

## Scenarios

[`SCENARIOS.md`](SCENARIOS.md) is the canonical per-scenario index (titles,
test names, make-target filters). Highlights:

- **60–65: SSM (RFC 4607)** (`make test-ssm`): `netjoin` source-group
  join/leave sanity, ASM-fallback startup, block broadcast and subtree data
  joined for the publishers, the manifest consumer beside the workers on the
  stock port, and auto-join following the BRC-139 pilots; see the
  [Source-Specific Multicast design](https://github.com/lightwebinc/bsv-multicast/blob/main/DESIGN.md#source-specific-multicast-ssm).
- **70–75: BRC-139 manifest, unified logging, NACK proxying**:
  `make test-manifest` (filter `Scenario7[0-5]`) runs 70–72 (wire pipeline,
  live-reshard signal, adoption safety gates), 72b (the listener's manifest
  consumer against its running config), 73 (the `shard-manifest`
  [unified logging](https://github.com/lightwebinc/shard-common/blob/main/docs/logging.md)
  emit contract; the scenario itself uses no containers), and 74–75
  (cross-domain NACK proxying, 74b with the downstream retry's Redis stopped,
  inter-fabric RTT repair); any one runs alone
  via `make test-one T=TestScenario73_UnifiedLoggingContract`.
- **92–98, 100: BRC-148 BEEF object plane** (`make test-beef`): submission-record
  ingress (open port + dedicated lane), topic/version filtered delivery,
  fragmentation, NACK recovery, per-domain manifest coordination,
  concurrent-plane independence, and multi-topic records on the open path.
- **89–91: BRC-142 coalescing** (`make test-coalesce`): origin-proxy bundle
  packing, listener edge-decoalescing, and bundle-unit NACK recovery; see the
  [BRC-142 spec](https://github.com/lightwebinc/bsv-multicast/blob/main/docs/brc-142-coalescing-frame.md).

## Layout

| Path | Purpose |
|------|---------|
| `Makefile` | `make test` targets for the Go Docker harness |
| `SCENARIOS.md` | Canonical scenario index (per-scenario descriptions) |
| `harness/scenarios/` | Go test files, one per scenario |
| `harness/build/` | Docker image builder (compiles binaries, creates minimal images) |
| `harness/driver/` | Docker driver (container lifecycle, network) |
| `harness/env/` | Scenario environment (node start, readiness) and the network emulation (`tc netem`), burst loss (`nft`) and firewall (`ip6tables`) helpers |
| `harness/metrics/` | Prometheus scraper and assertion helpers |
| `tpnil/` | [TPNIL](https://github.com/p2ppsr/interop) component qualification: the pinned component closure and the command a qualification plan runs, the joined configuration (`joined/`) and the frame and topic interest conformance vectors (`vectors/`) |

## Releases

Releases and release notes live on [GitHub Releases](https://github.com/lightwebinc/multicast-test/releases); there is no CHANGELOG.

## License

Apache 2.0; see [LICENSE](LICENSE).
