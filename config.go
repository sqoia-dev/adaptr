package main

import (
	"fmt"
	"strconv"
	"strings"
)

// proxyConfig holds the runtime settings for a single adaptr process.
// Tests construct this directly; main() fills it from flags and environment.
type proxyConfig struct {
	target              string
	externalPort        int
	rewriteHTML         bool
	basePath            string
	passthroughPaths    []string
	maxRewriteBodyBytes int64
}

func defaultProxyConfig() proxyConfig {
	return proxyConfig{
		externalPort:        8080,
		rewriteHTML:         true,
		maxRewriteBodyBytes: 10 * 1024 * 1024,
	}
}

// normalizeBasePath ensures the path starts with "/" and does not end with "/".
// An empty input stays empty.
func normalizeBasePath(bp string) (string, error) {
	if bp == "" {
		return "", nil
	}
	if !strings.HasPrefix(bp, "/") {
		bp = "/" + bp
	}
	bp = strings.TrimRight(bp, "/")
	if bp == "" {
		// BASE_PATH="/" is equivalent to serving at root.
		return "", nil
	}
	if !basePathRe.MatchString(bp) {
		return "", fmt.Errorf("BASE_PATH %q contains invalid characters (allowed: [a-zA-Z0-9/_.-])", bp)
	}
	return bp, nil
}

func parsePassthroughPaths(raw string) []string {
	if raw == "" {
		return nil
	}
	var out []string
	for _, p := range strings.Split(raw, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if !strings.HasPrefix(p, "/") {
			p = "/" + p
		}
		// Trailing slashes are insignificant for prefix matching. "/api/"
		// should still match "/api" and "/api/v1".
		if p != "/" {
			p = strings.TrimRight(p, "/")
		}
		if p == "" {
			continue
		}
		out = append(out, p)
	}
	return out
}

func parsePort(raw string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return 0, fmt.Errorf("invalid port %q: %w", raw, err)
	}
	if n < 1 || n > 65535 {
		return 0, fmt.Errorf("port %d out of range 1-65535", n)
	}
	return n, nil
}

func parsePositiveInt64(raw string) (int64, error) {
	n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid integer %q: %w", raw, err)
	}
	if n <= 0 {
		return 0, fmt.Errorf("value %d must be > 0", n)
	}
	return n, nil
}

func parseBoolish(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "false", "0", "no", "off":
		return false
	default:
		return true
	}
}

// stripBasePath removes the configured subpath prefix from an incoming request
// path so the upstream app sees the path it was built for.
func stripBasePath(path, basePath string) string {
	if basePath == "" {
		return path
	}
	if path == basePath {
		return "/"
	}
	if strings.HasPrefix(path, basePath+"/") {
		stripped := path[len(basePath):]
		if stripped == "" {
			return "/"
		}
		return stripped
	}
	return path
}

// pathMatchesPrefix reports whether reqPath is prefix or a descendant of prefix
// on a path-segment boundary. "/api" matches "/api" and "/api/v1" but not "/apiary".
func pathMatchesPrefix(reqPath, prefix string) bool {
	if prefix == "" {
		return false
	}
	if prefix != "/" {
		prefix = strings.TrimRight(prefix, "/")
	}
	if prefix == "" || prefix == "/" {
		return true
	}
	if reqPath == prefix {
		return true
	}
	return strings.HasPrefix(reqPath, prefix+"/")
}

func isPassthroughPath(reqPath string, prefixes []string) bool {
	for _, prefix := range prefixes {
		if pathMatchesPrefix(reqPath, prefix) {
			return true
		}
	}
	return false
}
