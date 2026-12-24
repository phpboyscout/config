package config

import (
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

const printStagingPaths = "CONFIG_TEST_PRINT_STAGING_PATHS"

func TestStagingPath_IsUniqueAcrossProcesses(t *testing.T) {
	if os.Getenv(printStagingPaths) != "" {
		for range 100 {
			fmt.Println(stagingPath("dir/app.yaml"))
		}

		return
	}

	t.Parallel()

	// 26 base32 characters is what crypto/rand.Text gives for 128 random bits.
	shape := regexp.MustCompile(`(?m)^dir/app\.yaml\.[A-Z2-7]{26}\.yamldoc-tmp$`)
	seen := map[string]bool{}

	for range 2 {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+t.Name()+"$") //nolint:gosec // this test binary, running this test
		cmd.Env = append(os.Environ(), printStagingPaths+"=1")

		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}

		paths := shape.FindAllString(string(out), -1)
		if len(paths) != 100 {
			t.Fatalf("%d of 100 paths have the documented shape:\n%s", len(paths), strings.TrimSpace(string(out)))
		}

		for _, path := range paths {
			if seen[path] {
				t.Fatalf("%s was handed out twice", path)
			}

			seen[path] = true
		}
	}
}
