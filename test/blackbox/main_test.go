//go:build blackbox

// Package blackbox drives a ds-mcp binary from the outside.
package blackbox

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

const binaryVar = envPrefix + "BLACKBOX_BINARY"

var subject string

func TestMain(m *testing.M) {
	binary, err := binaryUnderTest()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	subject = binary
	os.Exit(m.Run())
}

func binaryUnderTest() (string, error) {
	path := os.Getenv(binaryVar)
	if path == "" {
		return "", fmt.Errorf("%s must name the ds-mcp binary to test", binaryVar)
	}
	binary, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve %s=%q: %w", binaryVar, path, err)
	}
	if _, err := os.Stat(binary); err != nil {
		return "", fmt.Errorf("find the binary named by %s: %w", binaryVar, err)
	}
	return binary, nil
}
