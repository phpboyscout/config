package config_test

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// sentinelPackage is a dependency that must always be present — cast backs the
// typed accessors. Its absence from the scan means the scan itself failed.
const sentinelPackage = "github.com/spf13/cast"

// selfModule is this module, which `go list -deps .` naturally includes. It is
// not a dependency and is skipped rather than allowlisted, so allowedModules
// stays a list of things consumers inherit from elsewhere.
const selfModule = "gitlab.com/phpboyscout/go/config"

// allowedModules is every third-party module this library may pull into a
// consumer's dependency graph.
//
// An allowlist rather than a denylist, which is the whole point. The list this
// replaced named Cobra, the TUI stack, OpenTelemetry and the cloud SDKs — all
// things nobody would plausibly add to a configuration library, and all
// obvious in a go.mod diff if they did. It could not catch the case that
// actually matters: a direct dependency bumping its own requirements and
// dragging something heavy in transitively, which changes nothing in this
// module's go.mod but a version number.
//
// Adding an entry here should feel like a decision, because it is one. This
// module's pitch includes having a smaller graph than what it replaced, and a
// claim like that decays silently unless something checks it.
var allowedModules = []string{
	// The estate's errors package, which replaced the standard
	// library's here so that hints, stacks and structured attributes
	// survive. It has NO dependencies of its own, so this adds one
	// module to the graph and nothing beneath it.
	"gitlab.com/phpboyscout/go/errors",

	// Type coercion, for the typed accessors.
	"github.com/spf13/cast",
	// Struct decoding, for sections and Unmarshal.
	"github.com/go-viper/mapstructure",
	// Native filesystem notification, with a polling fallback.
	"github.com/fsnotify/fsnotify",
	// Comment-preserving YAML editing. Since v0.6.0 yamldoc owns its parser.
	"gitlab.com/phpboyscout/go/yamldoc",
	// YAML values. Deliberately separate from the document parser above: the
	// two disagree about scalar types, and the boundary must not be crossed.
	"go.yaml.in/yaml",
	// Pulled by the above, not by this module directly.
	"golang.org/x/sys",
}

// TestDependencyFootprint is this module's statement of "framework-free".
//
// It inspects the *library* graph — `go list -deps .`, not `./...` — because
// that is what a consumer inherits. The previous version checked the test
// graph too and so policed testify, go-spew, difflib and objx, none of which
// reach anyone importing this package. Test dependencies are the suite's
// business; this test is about what the module costs to depend on.
//
// Historical note worth keeping: the comment here once described go/config as
// "the Viper wrapper" and exempted the Viper stack as intrinsic. That stopped
// being true when the Store replaced the container, and the comment outlived
// the fact by several commits — which is the argument for asserting a property
// rather than describing one.
func TestDependencyFootprint(t *testing.T) {
	t.Parallel()

	assertFootprint(t, ".", allowedModules)
}

// Flags are the one reason to build pflag, so only cliflags may.
func TestDependencyFootprint_CLIFlags(t *testing.T) {
	t.Parallel()

	assertFootprint(t, "./cliflags", append(slices.Clone(allowedModules), "github.com/spf13/pflag"))
}

func assertFootprint(t *testing.T, target string, allowed []string) {
	t.Helper()

	// The library graph only. Test-only dependencies never reach a consumer.
	out, err := exec.Command("go", "list", "-deps", target).Output()
	if err != nil {
		t.Fatalf("go list -deps: %v", err)
	}

	// Prove the scan actually ran. An empty or malformed result yields one empty
	// string, every check below is skipped, and the test passes green — which is
	// exactly how a broken harness has read as a clean pass here before.
	seen := false

	for pkg := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		if pkg == sentinelPackage || strings.HasPrefix(pkg, sentinelPackage+"/") {
			seen = true
		}

		if pkg == selfModule || strings.HasPrefix(pkg, selfModule+"/") {
			continue
		}

		if !thirdParty(pkg) || permitted(pkg, allowed) {
			continue
		}

		t.Errorf("undeclared dependency in the library graph: %s\n"+
			"If this is deliberate, add its module to allowedModules and say why. "+
			"If it arrived transitively from a version bump, that is exactly what "+
			"this test is for.", pkg)
	}

	if !seen {
		t.Fatalf("the dependency scan produced no recognisable output: %q is always "+
			"in this module's graph, so its absence means `go list` failed rather "+
			"than that the graph is clean", sentinelPackage)
	}
}

// thirdParty reports whether an import path is outside the standard library.
//
// The standard library has no dot in its first path segment; everything else
// is fetched from somewhere.
func thirdParty(pkg string) bool {
	first, _, _ := strings.Cut(pkg, "/")

	return strings.Contains(first, ".")
}

// permitted reports whether a package belongs to an allowed module.
//
// Prefix matching, so a module's subpackages are covered by one entry, and
// major-version suffixes do not each need listing.
func permitted(pkg string, allowed []string) bool {
	for _, module := range allowed {
		if pkg == module || strings.HasPrefix(pkg, module+"/") {
			return true
		}
	}

	return false
}

// testGraphForbidden is what the repository may not touch at all, test files
// included. It is a denylist, not the runtime allowlist, on purpose: godog,
// testify and afero are the suite's business.
var testGraphForbidden = []string{
	"gitlab.com/phpboyscout/go-tool-base",
	"github.com/spf13/viper",
	"github.com/spf13/cobra",
	// The estate's one Discord SDK belongs to comms-discord.
	"github.com/disgoorg",
}

// TestTestGraphFootprint covers what the runtime scan cannot see: a module
// imported only by a _test.go file still becomes a direct requirement in go.mod.
func TestTestGraphFootprint(t *testing.T) {
	t.Parallel()

	out, err := exec.Command("go", "list", "-deps", "-test",
		"-f", "{{.ImportPath}}\t{{if .Module}}{{.Module.Path}}{{end}}", "./...").Output()
	if err != nil {
		t.Fatalf("go list -deps -test: %v", err)
	}

	sawTestMain := false
	reported := map[string]bool{}

	for line := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		pkg, module, _ := strings.Cut(line, "\t")

		// Synthetic .test packages exist only under -test, so one proves the
		// scan walked the test graph rather than the build graph.
		if strings.HasSuffix(pkg, ".test") {
			sawTestMain = true
		}

		if !forbiddenInTests(module) || reported[module] {
			continue
		}

		reported[module] = true

		t.Errorf("forbidden module in the test graph: %s (package %s)", module, pkg)
	}

	if !sawTestMain {
		t.Fatal("the scan contains no .test package, so it did not see the test files")
	}
}

// TestTestGraphMatcherRespectsPathBoundary is the guard's self-test: a healthy
// repository matches nothing, so a matcher that stopped matching would look clean.
func TestTestGraphMatcherRespectsPathBoundary(t *testing.T) {
	t.Parallel()

	for _, module := range []string{
		"gitlab.com/phpboyscout/go-tool-base",
		"github.com/spf13/viper",
		"github.com/spf13/cobra",
		"github.com/disgoorg",
		"gitlab.com/phpboyscout/go-tool-base/pkg",
	} {
		if !forbiddenInTests(module) {
			t.Errorf("%s should be forbidden in the test graph", module)
		}
	}

	for _, module := range []string{
		"github.com/spf13/viper-fork",
		"github.com/stretchr/testify",
	} {
		if forbiddenInTests(module) {
			t.Errorf("%s should be permitted in the test graph", module)
		}
	}
}

func forbiddenInTests(module string) bool {
	for _, bad := range testGraphForbidden {
		if module == bad || strings.HasPrefix(module, bad+"/") {
			return true
		}
	}

	return false
}
