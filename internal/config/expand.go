package config

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

type variables struct {
	env    Environment
	dotenv map[string]string
}

func (v variables) lookup(name string) (string, bool) {
	if value, ok := v.env.Lookup(name); ok {
		return value, true
	}
	value, ok := v.dotenv[name]
	return value, ok
}

type field struct {
	name  string
	value *string
}

func (s *Source) secretFields() []field {
	fields := []field{{FieldPassword, &s.Password}, {FieldDSN, &s.DSN}, {FieldAPIKey, &s.APIKey}}
	if s.SSH != nil {
		fields = append(fields, field{sshField(FieldPassword), &s.SSH.Password}, field{sshField(FieldPassphrase), &s.SSH.Passphrase})
	}
	return fields
}

func (s *Source) pathFields() []field {
	fields := []field{{FieldPath, &s.Path}}
	if s.SSH != nil {
		fields = append(fields,
			field{sshField(FieldIdentityFile), &s.SSH.IdentityFile},
			field{sshField(FieldKnownHostsFile), &s.SSH.KnownHostsFile})
	}
	return fields
}

func (s *Source) expand(vars variables) error {
	for _, f := range s.secretFields() {
		expanded, err := vars.expand(*f.value)
		if err != nil {
			return fmt.Errorf("%s: %w", f.name, err)
		}
		*f.value = expanded
	}
	for _, f := range s.pathFields() {
		expanded, err := vars.env.expandTilde(*f.value)
		if err != nil {
			return fmt.Errorf("%s: %w", f.name, err)
		}
		*f.value = expanded
	}
	return nil
}

func (s *Source) resolvePaths(dir string) {
	for _, f := range s.pathFields() {
		if *f.value != "" && !filepath.IsAbs(*f.value) {
			*f.value = filepath.Join(dir, *f.value)
		}
	}
}

var variableName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.]*$`)

func (v variables) expand(s string) (string, error) {
	var out strings.Builder
	for {
		before, after, found := strings.Cut(s, "${")
		out.WriteString(before)
		if !found {
			return out.String(), nil
		}
		name, rest, closed := strings.Cut(after, "}")
		if !closed {
			return "", errors.New("unterminated ${")
		}
		value, ok := v.lookup(name)
		if !ok {
			if !variableName.MatchString(name) {
				return "", errors.New("the text inside ${...} is not a variable name")
			}
			return "", fmt.Errorf("environment variable %s not set (and not in %s)", name, DotenvFileName)
		}
		out.WriteString(value)
		s = rest
	}
}

func (e Environment) expandTilde(path string) (string, error) {
	rest, ok := strings.CutPrefix(path, "~/")
	if !ok {
		return path, nil
	}
	home, err := e.HomeDir()
	if err != nil {
		return "", fmt.Errorf("expand ~: %w", err)
	}
	return filepath.Join(home, rest), nil
}
