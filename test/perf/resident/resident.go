// Package resident reads how much memory a running process holds.
package resident

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

// KiB is the unit the kernel counts memory in.
type KiB int

func (k KiB) String() string { return fmt.Sprintf("%.1f MiB", float64(k)/(1<<10)) }

type Memory struct {
	Total KiB
	// Anonymous excludes the pages of the binary, which the kernel can drop and all its processes share.
	Anonymous KiB
}

func (m Memory) FileBacked() KiB { return m.Total - m.Anonymous }

const (
	totalField     = "Rss:"
	anonymousField = "Anonymous:"
	unit           = " kB"
)

func Of(pid int) (Memory, error) {
	path := fmt.Sprintf("/proc/%d/smaps_rollup", pid)
	file, err := os.Open(path) //nolint:gosec // the path holds nothing but a number
	if err != nil {
		return Memory{}, fmt.Errorf("read the memory of a process: %w", err)
	}
	defer file.Close()
	found, err := parse(file)
	if err != nil {
		return Memory{}, fmt.Errorf("read %s: %w", path, err)
	}
	return found, nil
}

func parse(rollup io.Reader) (Memory, error) {
	var found Memory
	wanted := map[string]*KiB{totalField: &found.Total, anonymousField: &found.Anonymous}
	lines := bufio.NewScanner(rollup)
	for lines.Scan() {
		name, value, _ := strings.Cut(lines.Text(), " ")
		target, ok := wanted[name]
		if !ok {
			continue
		}
		size, err := strconv.Atoi(strings.TrimSpace(strings.TrimSuffix(value, unit)))
		if err != nil {
			return Memory{}, fmt.Errorf("parse %q: %w", lines.Text(), err)
		}
		*target = KiB(size)
		delete(wanted, name)
	}
	if err := lines.Err(); err != nil {
		return Memory{}, err
	}
	if len(wanted) > 0 {
		return Memory{}, errors.New("the resident or the anonymous size is missing")
	}
	return found, nil
}
