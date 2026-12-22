//go:build blackbox

package blackbox

import "testing"

type check struct {
	name string
	run  func() error
}

func runChecks(t *testing.T, checks ...check) {
	t.Helper()
	for _, c := range checks {
		t.Run(c.name, func(t *testing.T) {
			if err := c.run(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
