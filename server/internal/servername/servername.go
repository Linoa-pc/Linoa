// Package servername normalizes and validates Linoa server names
// (host[:port], lowercase ASCII hostname or IP literal).
package servername

import (
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
)

var hostnameRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`)

// Normalize returns the canonical form of a server name:
// lowercase, trailing dot removed, default ports 80/443 removed.
func Normalize(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("server name is empty")
	}
	if strings.ContainsAny(s, "/\\@?#\t\r\n ") {
		return "", fmt.Errorf("invalid server name %q", raw)
	}
	host := s
	port := ""
	if h, p, err := net.SplitHostPort(s); err == nil {
		host, port = h, p
	} else if net.ParseIP(s) != nil {
		host = s
	} else if strings.Contains(s, ":") {
		return "", fmt.Errorf("invalid server name %q", raw)
	}
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "" || len(host) > 253 {
		return "", fmt.Errorf("invalid server name %q", raw)
	}
	if net.ParseIP(host) == nil {
		if !hostnameRe.MatchString(host) {
			return "", fmt.Errorf("invalid server name %q", raw)
		}
		for _, label := range strings.Split(host, ".") {
			if label == "" || len(label) > 63 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
				return "", fmt.Errorf("invalid server name %q", raw)
			}
		}
	}
	if port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return "", fmt.Errorf("invalid port in server name %q", raw)
		}
		if n == 80 || n == 443 {
			port = ""
		} else {
			port = strconv.Itoa(n)
		}
	}
	if port != "" {
		return net.JoinHostPort(host, port), nil
	}
	if strings.Contains(host, ":") {
		return "[" + host + "]", nil
	}
	return host, nil
}
