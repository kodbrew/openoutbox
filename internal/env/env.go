// Package env reads the service's configuration from the environment. Every variable is named by its suffix
// ("DATABASE_URL") and read as OPENOUTBOX_<suffix> first, then as KBMAIL_<suffix>, the prefix of earlier releases,
// which stays accepted for compatibility. A value may also come from a file named by <name>_FILE (Docker secrets).
//
// Order for one suffix: OPENOUTBOX_X_FILE, OPENOUTBOX_X, KBMAIL_X_FILE, KBMAIL_X. An empty value counts as unset.
package env

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

const (
	// Prefix is the current prefix of every variable.
	Prefix = "OPENOUTBOX_"
	// LegacyPrefix is accepted after Prefix, so existing deployments keep working unchanged.
	LegacyPrefix = "KBMAIL_"
)

// Prefixes in lookup order.
var Prefixes = []string{Prefix, LegacyPrefix}

// Name is the documented (current) name of a variable, for messages: Name("DATABASE_URL") = "OPENOUTBOX_DATABASE_URL".
func Name(suffix string) string { return Prefix + suffix }

// Lookup returns the first non-empty value of suffix (see the package order), the variable it came from, and whether
// one was set. A _FILE variable that names an unreadable file is an error, not a fall-through.
func Lookup(suffix string) (value, from string, ok bool, err error) {
	for _, p := range Prefixes {
		name := p + suffix
		if f := os.Getenv(name + "_FILE"); f != "" {
			b, err := os.ReadFile(f)
			if err != nil {
				return "", name + "_FILE", false, fmt.Errorf("read %s_FILE: %w", name, err)
			}
			return strings.TrimSpace(string(b)), name + "_FILE", true, nil
		}
		if v := os.Getenv(name); v != "" {
			return v, name, true, nil
		}
	}
	return "", "", false, nil
}

// String returns the value of suffix (with the _FILE form), or def when it is unset.
func String(suffix, def string) (string, error) {
	v, _, ok, err := Lookup(suffix)
	if err != nil {
		return "", err
	}
	if !ok {
		return def, nil
	}
	return v, nil
}

// Get is String for a setting whose file cannot fail to matter: an unreadable _FILE reads as unset.
func Get(suffix string) string {
	v, _ := String(suffix, "")
	return v
}

// Bool returns the value of suffix as a boolean (1, true, yes, on / 0, false, no, off, any case), or def when it is
// unset. Any other value is an error naming the variable.
func Bool(suffix string, def bool) (bool, error) {
	switch v := strings.ToLower(Get(suffix)); v {
	case "":
		return def, nil
	case "1", "true", "yes", "on":
		return true, nil
	case "0", "false", "no", "off":
		return false, nil
	}
	return false, fmt.Errorf("%s must be true or false", Name(suffix))
}

// Int returns the value of suffix as an integer, or def when it is unset or not a number.
func Int(suffix string, def int) int {
	if v, err := strconv.Atoi(strings.TrimSpace(Get(suffix))); err == nil {
		return v
	}
	return def
}

// Float returns the value of suffix as a number, or def when it is unset or not a number.
func Float(suffix string, def float64) float64 {
	if v, err := strconv.ParseFloat(strings.TrimSpace(Get(suffix)), 64); err == nil {
		return v
	}
	return def
}
