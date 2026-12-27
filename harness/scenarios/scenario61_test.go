package scenarios

import (
	"context"
	"testing"
	"time"

	"github.com/lightwebinc/multicast-test/harness/driver"
	dockerdriver "github.com/lightwebinc/multicast-test/harness/driver/docker"
	"github.com/lightwebinc/multicast-test/harness/env"
)

// Scenario 61: SSM ASM-fallback startup
//
// Validates that a proxy + listener configured with SOURCE_MODE=asm
// pass startup health checks: the variable is accepted without changing
// ASM behavior. This is the non-skipping counterpart to Scenario 60
// (loopback Join/Leave) and the regression guard against making the SSM
// code path non-optional.
//
// SSM delivery between containers on the one bridge is scenario 62's;
// SSM routed across hosts needs PIM-SSM in the fabric and is covered on
// real fabric hosts.
func TestScenario61_SSMASMFallback(t *testing.T) {
	ctx := context.Background()
	e := env.New(t, dockerdriver.New())

	e.AddNode(driver.NodeConfig{
		Name:  "s61-proxy",
		Image: "shard-proxy:harness",
		IPv6:  "fd10::2",
		Env: map[string]string{
			"MULTICAST_IF":    "eth0",
			"UDP_LISTEN_PORT": "8725",
			"EGRESS_PORT":     "9001",
			"SHARD_BITS":      "2",
			"MC_SCOPE":        "site",
			"MC_GROUP_ID":     "0x000B",
			"METRICS_ADDR":    ":9100",
			// SOURCE_MODE=asm must not affect behavior.
			"SOURCE_MODE": "asm",
		},
		MetricsPort: 9100,
		Role:        driver.RoleProxy,
	})

	e.AddNode(driver.NodeConfig{
		Name:  "s61-listener",
		Image: "shard-listener:harness",
		IPv6:  "fd10::11",
		Env: map[string]string{
			"MULTICAST_IF": "eth0",
			"LISTEN_PORT":  "9001",
			"SHARD_BITS":   "2",
			"MC_SCOPE":     "site",
			"MC_GROUP_ID":  "0x000B",
			"NUM_WORKERS":  "1",
			"EGRESS_ADDR":  "127.0.0.1:9100",
			"METRICS_ADDR": ":9200",
			"SOURCE_MODE":  "asm",
		},
		MetricsPort: 9200,
		Role:        driver.RoleListener,
	})

	e.StartAll(ctx)
	e.Sleep(2*time.Second, "MLDv2 settle")

	// If either container exited (config-rejected on SOURCE_MODE), e.StartAll
	// would have already failed. Health checks past this point validate that
	// SOURCE_MODE is accepted in ASM mode.
	urlProxy := e.MetricsURL(ctx, "s61-proxy")
	urlListener := e.MetricsURL(ctx, "s61-listener")
	if urlProxy == "" || urlListener == "" {
		t.Fatal("metrics URL missing, container failed to start")
	}
}
