package main

import (
	"go/parser"
	"go/token"
	"strings"
	"testing"

	"github.com/stubbedev/ds-mcp/test/perf/resident"
)

func TestReportSubtractsTheOtherPrograms(t *testing.T) {
	t.Parallel()
	size := func(binary, total, anonymous int) cost {
		return cost{size: int64(binary) << 20, memory: resident.Memory{Total: resident.KiB(total << 10), Anonymous: resident.KiB(anonymous << 10)}}
	}
	measured := costs{
		empty: size(1, 2, 1),
		full:  size(30, 20, 5),
		dependencies: []dependencyCost{
			{module: &module{Path: "example.com/small", Version: "v1.0.0"}, alone: size(2, 3, 1), without: size(30, 20, 5)},
			{module: &module{Path: "example.com/large", Version: "v2.0.0"}, alone: size(11, 9, 3), without: size(22, 15, 4)},
		},
	}
	var report strings.Builder
	if err := measured.writeMarkdown(&report); err != nil {
		t.Fatal(err)
	}
	const rows = "| example.com/large | v2.0.0 | 10.0 | 2.0 | 7.0 | 8.0 | 5.0 |\n" +
		"| example.com/small | v1.0.0 | 1.0 | 0.0 | 1.0 | 0.0 | 0.0 |\n"
	if !strings.HasSuffix(report.String(), rows) {
		t.Errorf("report = %s, want it to end in %s", &report, rows)
	}
}

func TestProgramKeepsWhatIsUsed(t *testing.T) {
	t.Parallel()
	source := program([]*module{{
		imports: map[string]bool{"example.com/a-b/v2": true, "example.com/driver": true},
		uses:    map[string]bool{importName("example.com/a-b/v2") + ".Open": true},
	}})
	if _, err := parser.ParseFile(token.NewFileSet(), "main.go", source, parser.AllErrors); err != nil {
		t.Fatalf("the program does not parse: %v\n%s", err, source)
	}
	for _, want := range []string{
		"p_example_com_a_b_v2 \"example.com/a-b/v2\"\n", "\tp_example_com_a_b_v2.Open,\n", "_ \"example.com/driver\"\n",
	} {
		if !strings.Contains(source, want) {
			t.Errorf("the program lacks %q:\n%s", want, source)
		}
	}
}
