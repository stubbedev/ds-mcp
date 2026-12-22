//go:build parity

package parity

import (
	"errors"
	"fmt"
	"testing"
)

// mismatch is an answer that differs from the expected one, as opposed to a check that could not be carried out.
type mismatch struct{ text string }

func (m mismatch) Error() string { return m.text }

func mismatchf(format string, args ...any) error {
	return mismatch{text: fmt.Sprintf(format, args...)}
}

// setupFailure hides a mismatch, so a marked check that breaks before its point does not count as reproduced.
func setupFailure(err error) error { return errors.New("set up: " + err.Error()) }

type check struct {
	name  string
	issue int
	run   func() error
}

func (c check) forIssue(issue int) check {
	c.issue = issue
	return c
}

func runChecks(t *testing.T, checks ...check) {
	t.Helper()
	for _, c := range checks {
		name := c.name
		if c.issue != 0 {
			name = fmt.Sprintf("issue %d: %s", c.issue, c.name)
		}
		t.Run(name, func(t *testing.T) {
			answer := c.run()
			if err := c.verdict(answer); err != nil {
				t.Fatal(err)
			}
			if answer != nil {
				t.Logf("fails on the baseline as expected: %v", answer)
			}
		})
	}
}

func (c check) verdict(err error) error {
	if c.issue == 0 || !subject.baseline {
		return err
	}
	if err == nil {
		return fmt.Errorf("issue #%d does not reproduce on the baseline any more", c.issue)
	}
	if _, reproduced := errors.AsType[mismatch](err); !reproduced {
		return fmt.Errorf("issue #%d could not be tested: %w", c.issue, err)
	}
	return nil
}

func TestVerdict(t *testing.T) {
	t.Parallel()
	infrastructure := errors.New("no server")
	for _, tc := range []struct {
		name         string
		issue        int
		err          error
		onBaseline   bool
		onLaterBuild bool
	}{
		{"plain pass", 0, nil, true, true},
		{"plain mismatch", 0, mismatchf("x"), false, false},
		{"marked pass", 1, nil, false, true},
		{"marked mismatch", 1, mismatchf("x"), true, false},
		{"marked wrapped mismatch", 1, fmt.Errorf("ctx: %w", mismatchf("x")), true, false},
		{"marked infrastructure failure", 1, infrastructure, false, false},
	} {
		want := tc.onLaterBuild
		if subject.baseline {
			want = tc.onBaseline
		}
		if got := (check{issue: tc.issue}).verdict(tc.err) == nil; got != want {
			t.Errorf("%s: accepted = %t, want %t", tc.name, got, want)
		}
	}
}
