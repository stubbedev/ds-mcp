package config

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
)

type Environment struct {
	Lookup    func(name string) (string, bool)
	List      func() []string
	HomeDir   func() (string, error)
	ConfigDir func() (string, error)
}

func ProcessEnvironment() Environment {
	return Environment{
		Lookup:    os.LookupEnv,
		List:      os.Environ,
		HomeDir:   os.UserHomeDir,
		ConfigDir: os.UserConfigDir,
	}
}

const (
	envPrefix        = "DS_MCP_"
	envEngine        = "ENGINE"
	envSourceName    = "SOURCE_NAME"
	envPII           = "PII"
	envSSHPrefix     = "SSH_"
	envDockerPrefix  = "DOCKER_"
	envSources       = envPrefix + "SOURCES"
	envConfig        = envPrefix + "CONFIG"
	envReadOnly      = envPrefix + "READ_ONLY"
	envQueryTimeout  = envPrefix + "QUERY_TIMEOUT_SECONDS"
	envDefaultSource = "db"
	envEmptyList     = "[]"
)

type envMember struct {
	name  string
	parse func(variable, value string) (any, error)
}

func (m envMember) variable(prefix string) string { return prefix + strings.ToUpper(m.name) }

var (
	envSourceMembers = []envMember{
		{FieldEngine, envName},
		{FieldDescription, envText},
		{FieldDSN, envText},
		{FieldHost, envText},
		{FieldPort, envNumber},
		{FieldUser, envText},
		{FieldPassword, envText},
		{FieldAPIKey, envText},
		{FieldDatabase, envText},
		{FieldPath, envText},
		{FieldDefaultDatabase, envText},
		{FieldConnectTimeoutSeconds, envNumber},
		{FieldReadOnly, envBool},
	}
	envPIIMembers = []envMember{
		{FieldPIIColumns, envList},
		{FieldPIIValues, envList},
		{FieldPIIMode, envName},
	}
	envSSHMembers = []envMember{
		{FieldHost, envText},
		{FieldPort, envNumber},
		{FieldUser, envText},
		{FieldPassword, envText},
		{FieldIdentityFile, envText},
		{FieldPassphrase, envText},
		{FieldUseAgent, envBool},
		{FieldKnownHostsFile, envText},
		{FieldInsecureIgnoreHostKey, envBool},
	}
	envDockerMembers = []envMember{
		{FieldContainer, envText},
		{FieldPort, envNumber},
	}
)

func envText(_, value string) (any, error) { return value, nil }

func envName(_, value string) (any, error) { return strings.ToLower(value), nil }

func envNumber(variable, value string) (any, error) {
	n, err := strconv.ParseUint(value, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("%s=%q is not a number", variable, value)
	}
	return n, nil
}

func envBool(variable, value string) (any, error) { return parseEnvBool(variable, value) }

func parseEnvBool(variable, value string) (bool, error) {
	parsed, known := ParseBool(value)
	if !known {
		return false, fmt.Errorf("%s=%q is not a boolean", variable, value)
	}
	return parsed, nil
}

func ParseBool(text string) (value, known bool) {
	switch strings.ToLower(text) {
	case "1", "true", "yes", "on":
		return true, true
	case "0", "false", "no", "off":
		return false, true
	default:
		return false, false
	}
}

func envList(_, value string) (any, error) {
	items := []string{}
	if value == envEmptyList {
		return items, nil
	}
	for item := range strings.SplitSeq(value, ",") {
		if item = strings.TrimSpace(item); item != "" {
			items = append(items, item)
		}
	}
	return items, nil
}

func (e Environment) nonBlank(name string) (string, bool) {
	value, _ := e.Lookup(name)
	value = strings.TrimSpace(value)
	return value, value != ""
}

func (e Environment) readOnly() (bool, error) {
	value, ok := e.nonBlank(envReadOnly)
	if !ok {
		return false, nil
	}
	return parseEnvBool(envReadOnly, value)
}

// queryTimeoutSeconds returns nil when the variable is not set.
func (e Environment) queryTimeoutSeconds() (*uint32, error) {
	value, ok := e.nonBlank(envQueryTimeout)
	if !ok {
		return nil, nil
	}
	seconds, err := strconv.ParseUint(value, 10, 32)
	if err != nil {
		return nil, fmt.Errorf("%s=%q is not a number of seconds: %w", envQueryTimeout, value, errors.Unwrap(err))
	}
	return new(uint32(seconds)), nil
}

func (e Environment) object(prefix string, members []envMember) (map[string]any, error) {
	object := make(map[string]any, len(members))
	for _, m := range members {
		variable := m.variable(prefix)
		raw, ok := e.nonBlank(variable)
		if !ok {
			continue
		}
		value, err := m.parse(variable, raw)
		if err != nil {
			return nil, err
		}
		object[m.name] = value
	}
	return object, nil
}

func (e Environment) config() (*Config, error) {
	cfg, err := e.parseConfig()
	if err != nil {
		return nil, fmt.Errorf("%s* environment configuration: %w", envPrefix, err)
	}
	return cfg, nil
}

func (e Environment) parseConfig() (*Config, error) {
	sources, err := e.sources()
	if err != nil || len(sources) == 0 {
		return nil, err
	}
	raw, err := json.Marshal(map[string]any{FieldSources: sources})
	if err != nil {
		return nil, fmt.Errorf("encode the sources: %w", err)
	}
	return parse(raw, variables{env: e})
}

func (e Environment) sources() (map[string]any, error) {
	sources := map[string]any{}
	if raw, ok := e.nonBlank(envSources); ok {
		var inline map[string]jsontext.Value
		if err := unmarshalStrict([]byte(raw), &inline); err != nil {
			return nil, fmt.Errorf("%s must be a JSON object of name -> source: %w", envSources, err)
		}
		for name, src := range inline {
			sources[name] = src
		}
	}
	for _, slot := range e.slots() {
		src, err := e.source(slot.prefix)
		if err != nil {
			return nil, err
		}
		if src == nil {
			continue
		}
		name, ok := e.nonBlank(slot.prefix + envSourceName)
		if !ok {
			name = slot.defaultName
		}
		sources[name] = src
	}
	return sources, nil
}

type envSlot struct {
	prefix      string
	defaultName string
}

func (e Environment) slots() []envSlot {
	var numbers []uint64
	for _, entry := range e.List() {
		name, _, _ := strings.Cut(entry, "=")
		name, prefixed := strings.CutPrefix(name, envPrefix)
		digits, suffixed := strings.CutSuffix(name, "_"+envEngine)
		if !prefixed || !suffixed {
			continue
		}
		if n, err := strconv.ParseUint(digits, 10, 32); err == nil {
			numbers = append(numbers, n)
		}
	}
	slices.Sort(numbers)
	slots := []envSlot{{prefix: envPrefix, defaultName: envDefaultSource}}
	for _, n := range slices.Compact(numbers) {
		number := strconv.FormatUint(n, 10)
		slots = append(slots, envSlot{prefix: envPrefix + number + "_", defaultName: envDefaultSource + number})
	}
	return slots
}

func (e Environment) source(prefix string) (map[string]any, error) {
	if _, ok := e.nonBlank(prefix + envEngine); !ok {
		return nil, nil
	}
	src, err := e.object(prefix, envSourceMembers)
	if err != nil {
		return nil, err
	}
	if err := e.addPII(src, prefix+envPII); err != nil {
		return nil, err
	}
	ssh, err := e.object(prefix+envSSHPrefix, envSSHMembers)
	if err != nil {
		return nil, err
	}
	if ssh[FieldHost] != nil {
		if ssh[FieldUser] == nil {
			return nil, fmt.Errorf("%[1]sHOST is set but %[1]sUSER is not", prefix+envSSHPrefix)
		}
		src[FieldSSH] = ssh
	}
	docker, err := e.object(prefix+envDockerPrefix, envDockerMembers)
	if err != nil {
		return nil, err
	}
	if docker[FieldContainer] != nil {
		src[FieldDocker] = docker
	}
	return src, nil
}

func (e Environment) addPII(src map[string]any, variable string) error {
	rules, err := e.object(variable+"_", envPIIMembers)
	if err != nil {
		return err
	}
	if len(rules) > 0 {
		src[FieldPII] = rules
		return nil
	}
	raw, ok := e.nonBlank(variable)
	if !ok {
		return nil
	}
	enabled, err := parseEnvBool(variable, raw)
	if err != nil {
		return err
	}
	src[FieldPII] = enabled
	return nil
}
