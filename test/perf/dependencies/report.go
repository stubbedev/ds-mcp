package main

import (
	"cmp"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
)

type mebibytes float64

const (
	decimals = 10
	mebibyte = 1 << 20
	kibi     = 1 << 10
)

// String adds zero so that a rounded -0 loses its sign.
func (m mebibytes) String() string {
	return fmt.Sprintf("%.1f", math.Round(float64(m)*decimals)/decimals+0)
}

func (c cost) binary() mebibytes  { return mebibytes(c.size) / mebibyte }
func (c cost) private() mebibytes { return mebibytes(c.memory.Anonymous) / kibi }
func (c cost) total() mebibytes   { return mebibytes(c.memory.Total) / kibi }

func (d dependencyCost) saved(full cost) int64 { return full.size - d.without.size }

func (c costs) writeMarkdown(out io.Writer) error {
	slices.SortFunc(c.dependencies, func(a, b dependencyCost) int { return cmp.Compare(b.saved(c.full), a.saved(c.full)) })
	var text strings.Builder
	fmt.Fprintf(&text, "## Cost of each direct dependency\n\n"+
		"MiB. *Alone* is what the parts that ds-mcp uses add to an empty program (binary %s, resident %s). "+
		"*Removing it* is what a program with every dependency (binary %s, resident %s) loses without this one; "+
		"code that others need as well does not count.\n\n"+
		"| Dependency | Version | Binary, alone | Private memory, alone | Resident, alone | Binary, removing it | Resident, removing it |\n"+
		"| --- | --- | ---: | ---: | ---: | ---: | ---: |\n",
		c.empty.binary(), c.empty.total(), c.full.binary(), c.full.total())
	for _, d := range c.dependencies {
		fmt.Fprintf(&text, "| %s | %s | %s | %s | %s | %s | %s |\n", d.Path, d.Version,
			d.alone.binary()-c.empty.binary(), d.alone.private()-c.empty.private(), d.alone.total()-c.empty.total(),
			c.full.binary()-d.without.binary(), c.full.total()-d.without.total())
	}
	if _, err := io.WriteString(out, text.String()); err != nil {
		return fmt.Errorf("write the report: %w", err)
	}
	return nil
}
