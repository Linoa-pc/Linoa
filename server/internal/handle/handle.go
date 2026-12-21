// Package handle validates and normalizes Linoa handles and localparts.
package handle

import (
	"errors"
	"regexp"
	"strings"
)

var localpartRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)

var reservedUsers = map[string]bool{
	"me": true, "system": true, "everyone": true, "here": true, "linoa": true,
	"admin": true, "administrator": true, "api": true, "federation": true,
	"gateway": true, "well-known": true, "communities": true, "channels": true, "users": true,
}

var reservedCommunities = map[string]bool{
	"me": true, "system": true, "everyone": true, "linoa": true,
	"api": true, "federation": true, "gateway": true, "well-known": true,
}

// NormalizeLocalpart lowercases and trims a localpart before validation.
func NormalizeLocalpart(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// ValidateUserLocalpart checks the localpart rules for users.
func ValidateUserLocalpart(s string) error {
	if !localpartRe.MatchString(s) {
		return errors.New("handle: invalid localpart")
	}
	if reservedUsers[s] {
		return errors.New("handle: reserved localpart")
	}
	return nil
}

// ValidateCommunityLocalpart checks the localpart rules for communities.
func ValidateCommunityLocalpart(s string) error {
	if !localpartRe.MatchString(s) {
		return errors.New("handle: invalid localpart")
	}
	if reservedCommunities[s] {
		return errors.New("handle: reserved localpart")
	}
	return nil
}

// Split splits "localpart@server" into its parts.
func Split(h string) (localpart, server string, ok bool) {
	localpart, server, ok = strings.Cut(h, "@")
	if !ok || localpart == "" || server == "" {
		return "", "", false
	}
	return localpart, server, true
}

// Format returns "localpart@server".
func Format(localpart, server string) string {
	return localpart + "@" + server
}
