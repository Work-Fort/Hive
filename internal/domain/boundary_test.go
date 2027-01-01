// SPDX-License-Identifier: Apache-2.0
package domain_test

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const (
	hiveModule = "github.com/Work-Fort/Hive"
	protoGen   = "github.com/Work-Fort/Proto/gen/go/workfort"
)

// importRule forbids production imports that go around the ports.
type importRule struct {
	name string
	// applies reports whether the rule covers files in dir, a slash path
	// relative to the repository root.
	applies func(dir string) bool
	// forbids reports whether such a file may not import pkg.
	forbids func(pkg string) bool
}

// compositionRoots wire the adapters: the standalone daemon, the embedded
// module, and the startup steps they share.
var compositionRoots = []string{"cmd", "internal/boot", "pkg/embed"}

// importRules have no exceptions on purpose. When one gets in the way, add a
// port with domain types and translate in the adapter instead.
var importRules = []importRule{
	{
		name:    "internal/domain imports only the standard library",
		applies: func(dir string) bool { return within(dir, "internal/domain") },
		forbids: func(pkg string) bool { return !isStdlib(pkg) },
	},
	{
		name:    "only the composition roots wire the adapters in internal/infra",
		applies: outside(append([]string{"internal/infra"}, compositionRoots...)...),
		forbids: anyOf(hiveModule + "/internal/infra"),
	},
	{
		name:    "only internal/infra uses the wire types of peer services",
		applies: outside("internal/infra"),
		// Any package but these is a peer's, so that new peers are covered.
		forbids: allBut(protoGen, protoGen+"/hive", protoGen+"/common", protoGen+"/policy"),
	},
	{
		name:    "only the store adapters use the database libraries",
		applies: outside("internal/infra", "cmd"),
		forbids: anyOf("database/sql", "modernc.org/sqlite", "github.com/jackc/pgx", "github.com/pressly/goose"),
	},
	{
		name:    "only internal/auth and the adapters use the OIDC and JOSE libraries",
		applies: outside("internal/infra", "internal/auth", "cmd"),
		forbids: anyOf("github.com/coreos/go-oidc", "github.com/go-jose"),
	},
	{
		name:    "only the composition roots import internal/daemon",
		applies: outside(append([]string{"internal/daemon"}, compositionRoots...)...),
		forbids: anyOf(hiveModule + "/internal/daemon"),
	},
}

// within reports whether the slash path p is root or below it.
func within(p, root string) bool { return p == root || strings.HasPrefix(p, root+"/") }

func outside(roots ...string) func(string) bool {
	return func(dir string) bool { return !anyOf(roots...)(dir) }
}

func anyOf(roots ...string) func(string) bool {
	return func(p string) bool {
		return slices.ContainsFunc(roots, func(root string) bool { return within(p, root) })
	}
}

// allBut covers root and all below it, except the allowed roots.
func allBut(root string, allowed ...string) func(string) bool {
	return func(p string) bool { return within(p, root) && !anyOf(allowed...)(p) }
}

// isStdlib reports whether pkg is in the standard library: the first element
// of any other import path is a domain name.
func isStdlib(pkg string) bool {
	first, _, _ := strings.Cut(pkg, "/")
	return !strings.Contains(first, ".")
}

// brokenRules names the rules that an import of pkg in dir breaks.
func brokenRules(dir, pkg string) []string {
	var broken []string
	for _, r := range importRules {
		if r.applies(dir) && r.forbids(pkg) {
			broken = append(broken, r.name)
		}
	}
	return broken
}

// repoRoot is the directory of Hive's go.mod.
func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	mod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil || !strings.HasPrefix(string(mod), "module "+hiveModule+"\n") {
		t.Fatalf("%s is not the root of %s: %v", root, hiveModule, err)
	}
	return root
}

// TestNothingGoesAroundThePorts checks the imports of every production Go file
// in the repository, whatever its build tags.
func TestNothingGoesAroundThePorts(t *testing.T) {
	root := repoRoot(t)
	seen := map[string]bool{}
	err := filepath.WalkDir(root, func(file string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			// Hidden directories may hold other checkouts of the repository.
			if file != root && (strings.HasPrefix(name, ".") || name == "node_modules" || name == "testdata" || name == "vendor") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(root, file)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		dir := path.Dir(rel)
		seen[dir] = true
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, file, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, imp := range f.Imports {
			pkg, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				return err
			}
			for _, rule := range brokenRules(dir, pkg) {
				t.Errorf("%s:%d imports %s: %s", rel, fset.Position(imp.Pos()).Line, pkg, rule)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// A walk that misses the code would pass.
	for _, dir := range []string{"cmd/daemon", "internal/auth", "internal/daemon", "internal/domain", "internal/infra/nexus", "internal/replace", "pkg/embed"} {
		if !seen[dir] {
			t.Errorf("no production Go files checked in %s", dir)
		}
	}
}

func TestImportRules(t *testing.T) {
	for _, c := range []struct {
		dir, pkg string
		broken   int
	}{
		{"internal/domain", "net/http", 0},
		{"internal/domain", "gopkg.in/yaml.v3", 1},
		{"internal/domain", hiveModule + "/internal/id", 1},
		{"internal/domain", protoGen + "/hive/v1", 1},
		{"internal/replace", hiveModule + "/internal/domain", 0},
		{"internal/replace", hiveModule + "/internal/infra/nexus", 1},
		{"internal/transfer", hiveModule + "/internal/infra", 1},
		{".", hiveModule + "/internal/infra", 1},
		{"cmd/daemon", hiveModule + "/internal/infra/nexus", 0},
		{"internal/infra", hiveModule + "/internal/infra/sqlite", 0},
		{"internal/daemon", protoGen + "/hive/v1", 0},
		{"internal/daemon", protoGen + "/common/v1", 0},
		{"internal/daemon", protoGen + "/policy/v1", 0},
		{"cmd/daemon", protoGen + "/hive/v1", 0},
		{"internal/daemon", protoGen + "/nexus/v1", 1},
		{"internal/daemon", protoGen + "/uplink/v1", 1},
		{"internal/daemon", protoGen + "/combine/v1", 1},
		{"cmd/daemon", protoGen + "/sharkfin/v1", 1},
		{"internal/daemon", protoGen + "/notyetknown/v1", 1},
		{"internal/daemon", protoGen + "/hivemind/v1", 1},
		{"internal/daemon", protoGen, 1},
		{"internal/rollout", protoGen + "/flow/v1", 1},
		{"cmd/daemon", protoGen + "/adjutant/v1", 1},
		{"internal/infra/nexus", protoGen + "/adjutant/v1", 0},
		{"internal/infra/nexus", protoGen + "/uplink/v1", 0},
		{"internal/policy", "database/sql", 1},
		{"internal/auth", "database/sql/driver", 1},
		{"internal/daemon", "modernc.org/sqlite", 1},
		{"internal/daemon", "github.com/jackc/pgx/v5/pgxpool", 1},
		{"internal/daemon", "github.com/pressly/goose/v3", 1},
		{"internal/infra/postgres", "github.com/jackc/pgx/v5", 0},
		{"internal/daemon", "github.com/coreos/go-oidc/v3/oidc", 1},
		{"internal/daemon", "github.com/go-jose/go-jose/v4/jwt", 1},
		{"internal/auth", "github.com/go-jose/go-jose/v4", 0},
		{"internal/localseed", hiveModule + "/internal/daemon", 1},
		{"cmd/policy", hiveModule + "/internal/daemon", 0},
		{"pkg/embed", hiveModule + "/internal/daemon", 0},
		{"pkg/embed", hiveModule + "/internal/infra", 0},
		{"pkg/embed", "database/sql", 1},
		{"pkg/other", hiveModule + "/internal/daemon", 1},
		{"internal/boot", hiveModule + "/internal/infra/flowruntime", 0},
	} {
		if got := brokenRules(c.dir, c.pkg); len(got) != c.broken {
			t.Errorf("%s importing %s breaks %q, want %d", c.dir, c.pkg, got, c.broken)
		}
	}
}
