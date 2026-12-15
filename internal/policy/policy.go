// Package policy implements the fork's command and outbound request restrictions.
package policy

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"unicode"
)

var (
	ErrScope    = errors.New("account scope forbids this request: target differs or cannot be verified")
	ErrReadOnly = errors.New("read-only build forbids this operation")
	ErrKey      = errors.New("invalid scoped key: expected <positive account ID>:<key>")
)

// Enforce terminates before a denied operation can be retried or converted to
// exit 1 by an SDK retry loop or one of the CLI's many log.Fatal call sites.
// Only policy errors (never keys, request bodies or parser errors) go here.
func Enforce(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
}

// ParseKey leaves legacy keys alone. A colon commits the caller to scoped mode;
// malformed prefixes must never fall back to an unrestricted credential.
func ParseKey(raw string) (key string, account int, err error) {
	prefix, secret, scoped := strings.Cut(raw, ":")
	if !scoped {
		return raw, 0, nil
	}
	id, err := strconv.ParseUint(prefix, 10, 31) // NerdGraph Int
	if err != nil || id == 0 || secret == "" || strings.Contains(secret, ":") || strings.IndexFunc(secret, unicode.IsSpace) >= 0 {
		return "", 0, ErrKey
	}
	return secret, int(id), nil
}

// ParseKeys applies the stricter scope to the whole request, including ingest.
// A license key and a user key must not specify different accounts. In the
// read-only build, a broker can pin an account separately from an opaque key.
func ParseKeys(api, license string) (string, string, int, error) {
	api, a, err := ParseKey(api)
	if err != nil {
		return "", "", 0, err
	}
	license, b, err := ParseKey(license)
	if err != nil {
		return "", "", 0, err
	}
	if a != 0 && b != 0 && a != b {
		return "", "", 0, ErrScope
	}
	scope := max(a, b)
	if ReadOnly {
		// Use the raw setting, not the effective account (which can come from a
		// flag or a profile). A present but invalid pin must never mean unscoped.
		if raw, set := os.LookupEnv("NEW_RELIC_ACCOUNT_ID"); set {
			id, err := strconv.ParseUint(raw, 10, 31)
			if err != nil || id == 0 || (scope != 0 && scope != int(id)) {
				return "", "", 0, ErrScope
			}
			scope = int(id)
		}
	}
	return api, license, scope, nil
}

// CheckAccount checks explicit inputs even if another input would override
// them. An absent account defaults to the key's account, never to all accounts.
func CheckAccount(scope, flag, effective int) error {
	if scope == 0 {
		return nil
	}
	if (flag != 0 && flag != scope) || (effective != 0 && effective != scope) {
		return ErrScope
	}
	if raw, set := os.LookupEnv("NEW_RELIC_ACCOUNT_ID"); set {
		id, err := strconv.Atoi(raw)
		if err != nil || id != scope {
			return ErrScope
		}
	}
	return nil
}

// Command paths are canonical Cobra names, not aliases or user-supplied text.
// Keep this a positive list: new upstream commands, installers, shell-outs,
// configuration writes and commands which disclose credentials are not reads.
func AllowCommand(path string, scoped, readOnly bool) error {
	if !scoped && !readOnly {
		return nil
	}
	switch path {
	case "help", "version", "completion", "config get", "config list", "decode entity", "decode url",
		"nrql query", "nrql droprules", "nerdgraph query", "aimonitoring events", "aimonitoring dataset records", "edge trace-observer list",
		"entity search", "apm application search", "synthetics monitor search", "workload list",
		"nerdstorage document get", "nerdstorage collection get":
		return nil
	}
	if scoped {
		if !readOnly {
			switch path {
			case "profile add", "profile default", "profile delete", "profile list", "config set", "config reset",
				"events post", "events postFile", "nerdstorage document write", "nerdstorage document delete", "nerdstorage collection delete":
				return nil
			}
		}
		return ErrScope
	}
	switch path {
	case "nrql history", "nrql macros get", "nrql macros list", "entity tags get", "workload get",
		"apm application get", "apm deployment list", "synthetics monitor list", "synthetics monitor get",
		"aimonitoring application search", "aimonitoring dataset search", "aimonitoring dataset-version list",
		"accessmanagement roles get", "accessmanagement permissions get", "accessmanagement grants get",
		"usermanagement users get", "usermanagement groups get", "usermanagement auth-domains get":
		return nil
	}
	return ErrReadOnly
}
