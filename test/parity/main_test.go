//go:build parity

// Package parity drives a ds-mcp binary from the outside, so one suite can hold two implementations to the same behaviour.
package parity

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

const (
	binaryVar   = envPrefix + "PARITY_BINARY"
	baselineVar = envPrefix + "PARITY_BASELINE"
)

type implementation struct {
	binary   string
	baseline bool
}

var subject implementation

func TestMain(m *testing.M) {
	found, err := implementationUnderTest()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	subject = found
	os.Exit(m.Run())
}

func implementationUnderTest() (implementation, error) {
	path := os.Getenv(binaryVar)
	if path == "" {
		return implementation{}, fmt.Errorf("%s must name the ds-mcp binary to test", binaryVar)
	}
	binary, err := filepath.Abs(path)
	if err != nil {
		return implementation{}, fmt.Errorf("resolve %s=%q: %w", binaryVar, path, err)
	}
	if _, err := os.Stat(binary); err != nil {
		return implementation{}, fmt.Errorf("find the binary named by %s: %w", binaryVar, err)
	}
	flag, set := os.LookupEnv(baselineVar)
	if !set {
		return implementation{binary: binary}, nil
	}
	baseline, err := strconv.ParseBool(flag)
	if err != nil {
		return implementation{}, fmt.Errorf("parse %s: %w", baselineVar, err)
	}
	return implementation{binary: binary, baseline: baseline}, nil
}

// perImplementation picks the golden for the few results that changed on purpose.
func perImplementation(baseline, port string) string {
	if subject.baseline {
		return baseline
	}
	return port
}
