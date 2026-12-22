package main

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

type module struct {
	Path     string
	Version  string
	Main     bool
	Indirect bool

	imports map[string]bool
	uses    map[string]bool
}

type goPackage struct {
	ImportPath string
	Dir        string
	Export     string
	GoFiles    []string
	Imports    []string
	Module     *module
}

func (p goPackage) ours() bool { return p.Module != nil && p.Module.Main }

type packages map[string]goPackage

func goCommand(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "go", args...) //nolint:gosec // the arguments are ours
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go %s: %w: %s", strings.Join(args, " "), err, &stderr)
	}
	return out, nil
}

func decodeAll[V any](stream []byte) ([]V, error) {
	dec := jsontext.NewDecoder(bytes.NewReader(stream))
	var values []V
	for {
		var value V
		err := json.UnmarshalDecode(dec, &value)
		if errors.Is(err, io.EOF) {
			return values, nil
		}
		if err != nil {
			return nil, fmt.Errorf("decode the output of go list: %w", err)
		}
		values = append(values, value)
	}
}

// listPackages finds everything linked into the binary of the module in the working directory.
func listPackages(ctx context.Context) (packages, error) {
	out, err := goCommand(ctx, "list", "-deps", "-export", "-json=ImportPath,Dir,Export,GoFiles,Imports,Module", ".")
	if err != nil {
		return nil, err
	}
	listed, err := decodeAll[goPackage](out)
	if err != nil {
		return nil, err
	}
	found := make(packages, len(listed))
	for _, p := range listed {
		found[p.ImportPath] = p
	}
	return found, nil
}

func directModules(ctx context.Context) (map[string]*module, error) {
	out, err := goCommand(ctx, "list", "-m", "-json=Path,Version,Main,Indirect", "all")
	if err != nil {
		return nil, err
	}
	listed, err := decodeAll[*module](out)
	if err != nil {
		return nil, err
	}
	direct := map[string]*module{}
	for _, m := range listed {
		if !m.Main && !m.Indirect {
			m.imports, m.uses = map[string]bool{}, map[string]bool{}
			direct[m.Path] = m
		}
	}
	return direct, nil
}

// collectUses records which packages, functions, methods and types of each module our code names.
func (p packages) collectUses(modules map[string]*module) error {
	files := token.NewFileSet()
	exports := importer.ForCompiler(files, "gc", func(path string) (io.ReadCloser, error) {
		return os.Open(p[path].Export)
	})
	for _, path := range slices.Sorted(maps.Keys(p)) {
		ours := p[path]
		if !ours.ours() {
			continue
		}
		for _, imported := range ours.Imports {
			if m := p.direct(imported, modules); m != nil {
				m.imports[imported] = true
			}
		}
		syntax := make([]*ast.File, len(ours.GoFiles))
		for i, name := range ours.GoFiles {
			file, err := parser.ParseFile(files, filepath.Join(ours.Dir, name), nil, parser.SkipObjectResolution)
			if err != nil {
				return fmt.Errorf("parse %s: %w", path, err)
			}
			syntax[i] = file
		}
		info := &types.Info{Uses: map[*ast.Ident]types.Object{}}
		checker := types.Config{Importer: exports}
		if _, err := checker.Check(path, files, syntax, info); err != nil {
			return fmt.Errorf("type-check %s: %w", path, err)
		}
		for _, object := range info.Uses {
			if object.Pkg() == nil {
				continue
			}
			from := object.Pkg().Path()
			m := p.direct(from, modules)
			if m == nil || isInternal(from) {
				continue
			}
			if reference := referenceTo(object); reference != "" {
				m.imports[from] = true
				m.uses[reference] = true
			}
		}
	}
	return nil
}

func (p packages) direct(path string, modules map[string]*module) *module {
	owner := p[path].Module
	if owner == nil {
		return nil
	}
	return modules[owner.Path]
}

func isInternal(path string) bool { return strings.Contains(path+"/", "/internal/") }

// referenceTo is an expression that makes the linker keep the object, or "" for what costs nothing.
func referenceTo(object types.Object) string {
	if !object.Exported() {
		return ""
	}
	name := importName(object.Pkg().Path()) + "." + object.Name()
	switch object := object.(type) {
	case *types.TypeName:
		if isGeneric(object.Type()) {
			return ""
		}
		return "new(" + name + ")"
	case *types.Var:
		if object.IsField() {
			return ""
		}
		return "&" + name
	case *types.Func:
		signature := object.Signature()
		if signature.Recv() != nil {
			return methodReference(object, signature.Recv().Type())
		}
		if signature.TypeParams().Len() > 0 {
			return ""
		}
		return name
	default:
		return ""
	}
}

func methodReference(method *types.Func, receiver types.Type) string {
	if pointer, ok := receiver.(*types.Pointer); ok {
		receiver = pointer.Elem()
	}
	named, ok := receiver.(*types.Named)
	if !ok || !named.Obj().Exported() || isGeneric(named) || types.IsInterface(named) {
		return ""
	}
	return fmt.Sprintf("(*%s.%s).%s", importName(method.Pkg().Path()), named.Obj().Name(), method.Name())
}

func isGeneric(t types.Type) bool {
	switch t := t.(type) {
	case *types.Named:
		return t.TypeParams().Len() > 0
	case *types.Alias:
		return t.TypeParams().Len() > 0
	default:
		return false
	}
}
