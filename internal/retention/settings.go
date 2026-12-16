package retention

import (
	"fmt"
	"strconv"
	"time"

	"github.com/kodbrew/openoutbox/internal/env"
	"github.com/kodbrew/openoutbox/internal/store"
)

// Runtime settings. Each has an environment variable (its default) and may be overridden in the settings table
// through the admin API; the job reads the effective values at every run.
const (
	KeyMode            = "retention.mode"
	KeyContentDays     = "retention.content_days"
	KeyHashDays        = "retention.hash_days"
	KeyRowsDays        = "retention.rows_days"
	KeySuppressionDays = "retention.suppression_days"
)

// Bound is a period setting: its environment variable suffix, built-in default and allowed range, in days.
type Bound struct {
	Key, Env          string
	Default, Min, Max int
}

// Bounds of the period settings: content 7 days (1–30), addresses hashed after 30 days (1–90), message rows kept
// 13 months (396 days; 30–730, at most 24 months), suppressions kept 3 years (1096 days; 1–10 years).
var Bounds = []Bound{
	{KeyContentDays, "RETENTION_CONTENT_DAYS", 7, 1, 30},
	{KeyHashDays, "RETENTION_HASH_DAYS", 30, 1, 90},
	{KeyRowsDays, "RETENTION_ROWS_DAYS", 396, 30, 730},
	{KeySuppressionDays, "RETENTION_SUPPRESSION_DAYS", 1096, 365, 3650},
}

// Config is one set of retention settings.
type Config struct {
	Mode            Mode
	ContentDays     int
	HashDays        int
	RowsDays        int
	SuppressionDays int
}

func days(n int) time.Duration { return time.Duration(n) * 24 * time.Hour }

// Windows are the store's periods for this configuration.
func (c Config) Windows() store.RetentionWindows {
	return store.RetentionWindows{Content: days(c.ContentDays), Address: days(c.HashDays), Message: days(c.RowsDays),
		Suppression: days(c.SuppressionDays)}
}

func (c *Config) field(key string) *int {
	switch key {
	case KeyContentDays:
		return &c.ContentDays
	case KeyHashDays:
		return &c.HashDays
	case KeyRowsDays:
		return &c.RowsDays
	case KeySuppressionDays:
		return &c.SuppressionDays
	}
	return nil
}

// Value is a setting's value as text (the settings table's form).
func (c Config) Value(key string) string {
	if key == KeyMode {
		return string(c.Mode)
	}
	if f := c.field(key); f != nil {
		return strconv.Itoa(*f)
	}
	return ""
}

// Keys lists every retention setting.
func Keys() []string {
	out := []string{KeyMode}
	for _, b := range Bounds {
		out = append(out, b.Key)
	}
	return out
}

// Validate checks a value for key and returns it in its stored form.
func Validate(key, value string) (string, error) {
	if key == KeyMode {
		m, err := ParseMode(value)
		if err != nil || value == "" {
			return "", fmt.Errorf("%s must be off, dry-run or on", key)
		}
		return string(m), nil
	}
	for _, b := range Bounds {
		if b.Key != key {
			continue
		}
		n, err := strconv.Atoi(value)
		if err != nil || n < b.Min || n > b.Max {
			return "", fmt.Errorf("%s must be a whole number of days from %d to %d", key, b.Min, b.Max)
		}
		return strconv.Itoa(n), nil
	}
	return "", fmt.Errorf("unknown setting %q", key)
}

// FromEnv reads the settings' environment values (OPENOUTBOX_RETENTION and OPENOUTBOX_RETENTION_*_DAYS); unset ones
// take the built-in defaults. A value out of bounds is an error.
func FromEnv() (Config, error) {
	m, err := ParseMode(env.Get("RETENTION"))
	if err != nil {
		return Config{}, err
	}
	c := Config{Mode: m}
	for _, b := range Bounds {
		*c.field(b.Key) = b.Default
		if v := env.Get(b.Env); v != "" {
			n, err := Validate(b.Key, v)
			if err != nil {
				return Config{}, fmt.Errorf("%s: %w", env.Name(b.Env), err)
			}
			*c.field(b.Key), _ = strconv.Atoi(n)
		}
	}
	return c, nil
}

// Setting sources.
const (
	SourceDB  = "db"  // the settings table (admin API)
	SourceEnv = "env" // the environment variable, or the built-in default when it is unset
)

// Effective applies the stored settings over the environment's. It returns the result and, per key, where the value
// came from. A stored value that no longer validates is ignored (the environment's applies).
func Effective(stored map[string]store.Setting, envCfg Config) (Config, map[string]string) {
	c := envCfg
	src := map[string]string{}
	for _, k := range Keys() {
		src[k] = SourceEnv
		st, ok := stored[k]
		if !ok {
			continue
		}
		v, err := Validate(k, st.Value)
		if err != nil {
			continue
		}
		if k == KeyMode {
			c.Mode = Mode(v)
		} else {
			*c.field(k), _ = strconv.Atoi(v)
		}
		src[k] = SourceDB
	}
	return c, src
}
