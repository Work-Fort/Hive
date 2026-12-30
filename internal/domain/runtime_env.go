// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
)

// ErrInvalidRuntimeEnv is returned for a runtime environment with a bad
// runtime name or a refused variable. Its messages never hold a value, nor a
// variable name that is invalid: that may be a value in the wrong place.
var ErrInvalidRuntimeEnv = errors.New("invalid runtime environment")

// RuntimeEnv is the environment variables that the VMs of one runtime get
// (workfort.hive.v1 RuntimeEnv). They are settings, never secrets. An entry
// without variables is not the same as no entry: it stops the lookup from
// using the entry of the runtime's alias (see PairedRuntime).
type RuntimeEnv struct {
	Runtime   string
	Env       map[string]string
	UpdatedBy string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// NormalizeRuntimeEnvName returns the runtime name as it is stored: trimmed
// and in lower case. Aliases are not resolved.
func NormalizeRuntimeEnvName(runtime string) (string, error) {
	runtime = strings.ToLower(strings.TrimSpace(runtime))
	switch {
	case runtime == "":
		return "", fmt.Errorf("%w: runtime is required", ErrInvalidRuntimeEnv)
	case strings.Contains(runtime, "/"):
		return "", fmt.Errorf("%w: runtime must not contain /", ErrInvalidRuntimeEnv)
	}
	return runtime, nil
}

// Normalize stores the runtime name in its canonical form and checks every
// variable.
func (e *RuntimeEnv) Normalize() error {
	runtime, err := NormalizeRuntimeEnvName(e.Runtime)
	if err != nil {
		return err
	}
	e.Runtime = runtime
	if e.Env == nil {
		e.Env = map[string]string{}
	}
	for _, k := range e.Names() {
		if err := checkRuntimeEnvName(k); err != nil {
			return fmt.Errorf("%w (runtime %q)", err, runtime)
		}
		if strings.Contains(e.Env[k], "\x00") {
			return fmt.Errorf("%w: the value of %s contains a NUL character (runtime %q)", ErrInvalidRuntimeEnv, k, runtime)
		}
	}
	return nil
}

// Names returns the names of the variables, sorted.
func (e *RuntimeEnv) Names() []string {
	return slices.Sorted(maps.Keys(e.Env))
}

// NormalizeRuntimeEnvs normalizes every entry and refuses a runtime that is
// listed twice.
func NormalizeRuntimeEnvs(envs []*RuntimeEnv) error {
	seen := map[string]bool{}
	for _, e := range envs {
		if err := e.Normalize(); err != nil {
			return err
		}
		if seen[e.Runtime] {
			return fmt.Errorf("%w: runtime %q is listed twice", ErrInvalidRuntimeEnv, e.Runtime)
		}
		seen[e.Runtime] = true
	}
	return nil
}

var runtimeEnvNameRe = regexp.MustCompile(`\A[A-Za-z_][A-Za-z0-9_]{0,127}\z`)

// secretNameParts mark a name as secret-like wherever they are in it, once
// its "_" are gone.
var secretNameParts = []string{"SECRET", "PASSWORD", "PASSWD", "PASSPHRASE", "CREDENTIAL", "APIKEY", "ACCESSKEY", "PRIVATEKEY"}

func checkRuntimeEnvName(name string) error {
	switch {
	case !runtimeEnvNameRe.MatchString(name):
		return fmt.Errorf("%w: invalid variable name", ErrInvalidRuntimeEnv)
	case slices.ContainsFunc(reservedWakeEnv, func(r string) bool { return strings.EqualFold(r, name) }):
		return fmt.Errorf("%w: %s must not be set: it identifies the agent of each VM", ErrInvalidRuntimeEnv, name)
	case secretLikeName(name):
		return fmt.Errorf("%w: %s looks like the name of a secret; these variables are not secret", ErrInvalidRuntimeEnv, name)
	}
	return nil
}

// secretLikeName applies the name rules of Proto's runtime_env.proto. It
// finds names, not values. The word AUTH alone is no sign of a secret:
// ADJUTANT_AUTH_SHARE_DIR is a path.
func secretLikeName(name string) bool {
	upper := strings.ToUpper(name)
	joined := strings.ReplaceAll(upper, "_", "")
	if slices.ContainsFunc(secretNameParts, func(p string) bool { return strings.Contains(joined, p) }) {
		return true
	}
	words := strings.FieldsFunc(upper, func(r rune) bool { return r == '_' })
	for _, w := range words {
		if w == "PAT" || strings.HasSuffix(w, "TOKEN") {
			return true
		}
	}
	return len(words) > 1 && words[len(words)-1] == "KEY"
}

// RuntimeEnvStore persists the environment variables of each runtime.
type RuntimeEnvStore interface {
	// ListRuntimeEnv returns every entry ordered by runtime.
	ListRuntimeEnv(ctx context.Context) ([]*RuntimeEnv, error)
	// PutRuntimeEnv normalizes e, then creates the entry of its runtime or
	// replaces all of its variables, and fills in the timestamps. It ends the
	// one-time import.
	PutRuntimeEnv(ctx context.Context, e *RuntimeEnv) error
	// DeleteRuntimeEnv deletes the entry of runtime, or returns ErrNotFound.
	// It ends the one-time import.
	DeleteRuntimeEnv(ctx context.Context, runtime string) error
	// RuntimeEnvImported reports whether the one-time import is over.
	RuntimeEnvImported(ctx context.Context) (bool, error)
	// ImportRuntimeEnv stores envs in one transaction and ends the one-time
	// import. When that is over it reports false and stores nothing, as it
	// does without entries, which don't end the import.
	ImportRuntimeEnv(ctx context.Context, envs []*RuntimeEnv) (bool, error)
}
