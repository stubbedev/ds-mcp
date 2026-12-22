package main

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/stubbedev/ds-mcp/test/perf/resident"
)

const (
	runsPerProgram = 9
	generatedDir   = "generated"
	emptyProgram   = "empty"
	fullProgram    = "full"
	aloneProgram   = "alone"
	withoutProgram = "without"
	sourceMode     = 0o600
)

type cost struct {
	size   int64
	memory resident.Memory
}

type dependencyCost struct {
	*module
	alone, without cost
}

type costs struct {
	empty, full  cost
	dependencies []dependencyCost
}

func importName(path string) string {
	return "p_" + strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' {
			return r
		}
		return '_'
	}, path)
}

// program names what ds-mcp uses of the modules, reports that it runs, and waits until its input ends.
func program(modules []*module) string {
	var imports, uses []string
	for _, m := range modules {
		uses = slices.AppendSeq(uses, maps.Keys(m.uses))
		for path := range m.imports {
			name := importName(path)
			if !slices.ContainsFunc(slices.Collect(maps.Keys(m.uses)), func(use string) bool { return strings.Contains(use, name+".") }) {
				name = "_"
			}
			imports = append(imports, name+" "+strconv.Quote(path))
		}
	}
	slices.Sort(imports)
	slices.Sort(uses)
	uses = append(uses, "nil")
	return "package main\n\nimport (\n\t\"os\"\n\t\"runtime\"\n\n\t" + strings.Join(imports, "\n\t") + "\n)\n\n" +
		"var uses = []any{\n\t" + strings.Join(uses, ",\n\t") + ",\n}\n\n" +
		"func main() {\n\tos.Stdout.WriteString(\"\\n\")\n\tos.Stdin.Read(make([]byte, 1))\n\truntime.KeepAlive(uses)\n}\n"
}

func measure(ctx context.Context, modules map[string]*module) (found costs, err error) {
	linked := slices.SortedFunc(maps.Values(modules), func(a, b *module) int { return cmp.Compare(a.Path, b.Path) })
	linked = slices.DeleteFunc(linked, func(m *module) bool { return len(m.imports) == 0 })
	programs := map[string]string{emptyProgram: program(nil), fullProgram: program(linked)}
	for i, m := range linked {
		rest := slices.Delete(slices.Clone(linked), i, i+1)
		programs[aloneProgram+strconv.Itoa(i)] = program([]*module{m})
		programs[withoutProgram+strconv.Itoa(i)] = program(rest)
	}

	dir, err := os.MkdirTemp("", "ds-mcp-dependencies-")
	if err != nil {
		return costs{}, fmt.Errorf("prepare the build: %w", err)
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	if err := build(ctx, dir, programs); err != nil {
		return costs{}, err
	}
	of := func(name string) (measured cost) {
		if err == nil {
			measured, err = measureProgram(ctx, filepath.Join(dir, name))
		}
		return measured
	}
	found = costs{empty: of(emptyProgram), full: of(fullProgram)}
	for i, m := range linked {
		found.dependencies = append(found.dependencies, dependencyCost{
			module:  m,
			alone:   of(aloneProgram + strconv.Itoa(i)),
			without: of(withoutProgram + strconv.Itoa(i)),
		})
	}
	return found, err
}

// build overlays the sources on the module, so they resolve its go.mod without being written into it.
func build(ctx context.Context, dir string, programs map[string]string) error {
	root, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("find the module: %w", err)
	}
	overlay := struct{ Replace map[string]string }{map[string]string{}}
	args := []string{"build", "-trimpath", "-ldflags=-s -w", "-overlay=" + filepath.Join(dir, "overlay.json"), "-o", dir}
	for _, name := range slices.Sorted(maps.Keys(programs)) {
		source := filepath.Join(dir, name+".go")
		if err := os.WriteFile(source, []byte(programs[name]), sourceMode); err != nil {
			return fmt.Errorf("write a program: %w", err)
		}
		overlay.Replace[filepath.Join(root, generatedDir, name, "main.go")] = source
		args = append(args, "./"+generatedDir+"/"+name)
	}
	text, err := json.Marshal(overlay)
	if err != nil {
		return fmt.Errorf("encode the overlay: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "overlay.json"), text, sourceMode); err != nil {
		return fmt.Errorf("write the overlay: %w", err)
	}
	_, err = goCommand(ctx, args...)
	return err
}

func measureProgram(ctx context.Context, path string) (cost, error) {
	file, err := os.Stat(path)
	if err != nil {
		return cost{}, fmt.Errorf("measure a program: %w", err)
	}
	runs := make([]resident.Memory, runsPerProgram)
	for i := range runs {
		if runs[i], err = idleMemory(ctx, path); err != nil {
			return cost{}, err
		}
	}
	slices.SortFunc(runs, func(a, b resident.Memory) int { return cmp.Compare(a.Total, b.Total) })
	return cost{size: file.Size(), memory: runs[len(runs)/2]}, nil
}

func idleMemory(ctx context.Context, path string) (held resident.Memory, err error) {
	cmd := exec.CommandContext(ctx, path)
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return resident.Memory{}, fmt.Errorf("run %s: %w", path, err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return resident.Memory{}, fmt.Errorf("run %s: %w", path, err)
	}
	if err := cmd.Start(); err != nil {
		return resident.Memory{}, fmt.Errorf("run %s: %w", path, err)
	}
	defer func() {
		if stopped := errors.Join(stdin.Close(), cmd.Wait()); err == nil && stopped != nil {
			err = fmt.Errorf("stop %s: %w", path, stopped)
		}
	}()
	if _, err := io.ReadFull(stdout, make([]byte, 1)); err != nil {
		return resident.Memory{}, fmt.Errorf("wait for %s: %w", path, err)
	}
	return resident.Of(cmd.Process.Pid)
}
