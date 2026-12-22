package registry

import (
	"net/url"
	"path/filepath"
	"strings"

	"github.com/stubbedev/ds-mcp/internal/config"
)

// ParseRootHeader reads comma-separated header values; a comma inside a path
// has to be percent-encoded in a file:// URI.
func ParseRootHeader(values []string) []string {
	var roots []string
	for _, value := range values {
		roots = append(roots, ParseRoots(strings.Split(value, ","))...)
	}
	return roots
}

// ParseRoots keeps the file:// URIs and absolute paths; other roots cannot
// hold a workspace config.
func ParseRoots(values []string) []string {
	var roots []string
	for _, value := range values {
		if path := rootPath(strings.TrimSpace(value)); filepath.IsAbs(path) {
			roots = append(roots, path)
		}
	}
	return roots
}

func rootPath(value string) string {
	if filepath.IsAbs(value) {
		return value
	}
	uri, err := url.Parse(value)
	if err != nil || uri.Scheme != "file" || (uri.Host != "" && uri.Host != config.Localhost) {
		return ""
	}
	path := uri.Path
	if drive := strings.TrimPrefix(path, "/"); filepath.VolumeName(drive) != "" {
		path = drive
	}
	return filepath.FromSlash(path)
}
