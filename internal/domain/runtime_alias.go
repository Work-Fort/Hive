// SPDX-License-Identifier: Apache-2.0
package domain

import "strings"

// runtimePairs pairs the runtime names of Adjutant's OpenAI-compatible
// runtime, which Adjutant v0.57.0 also accepts as "native".
var runtimePairs = map[string]string{
	"adjutant-openai": "adjutant-native",
	"adjutant-native": "adjutant-openai",
	"openai":          "native",
	"native":          "openai",
}

// PairedRuntime returns the alias of runtime (case-insensitive, returned in
// lower case): adjutant-openai <-> adjutant-native and openai <-> native.
func PairedRuntime(runtime string) (string, bool) {
	alias, ok := runtimePairs[strings.ToLower(strings.TrimSpace(runtime))]
	return alias, ok
}

// RuntimesEquivalent reports whether a and b name the same runtime: equal
// apart from case, or both one of adjutant-openai, adjutant-native, openai
// and native.
func RuntimesEquivalent(a, b string) bool {
	if strings.EqualFold(a, b) {
		return true
	}
	_, okA := PairedRuntime(a)
	_, okB := PairedRuntime(b)
	return okA && okB
}

// ExpandRuntimeAliases returns runtimes followed by the paired alias of each
// one that has one and is not listed already.
func ExpandRuntimeAliases(runtimes ...string) []string {
	out := append([]string(nil), runtimes...)
	for _, r := range runtimes {
		alias, ok := PairedRuntime(r)
		if !ok {
			continue
		}
		listed := false
		for _, o := range out {
			if strings.EqualFold(o, alias) {
				listed = true
				break
			}
		}
		if !listed {
			out = append(out, alias)
		}
	}
	return out
}
