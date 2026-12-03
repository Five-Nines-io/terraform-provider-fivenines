package provider_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/Five-Nines-io/terraform-provider-fivenines/internal/sweep"
)

// The acceptance suite runs against a production organisation, and the only
// cleanup for a crashed run is cmd/tf-acc-sweep, which deletes nothing whose
// name does not start with "tf-acc-" and no resource type it does not know.
// These two offline checks keep the suite inside what the sweeper can reach.

var (
	accResourceBlock = regexp.MustCompile(`resource "(fivenines_[a-z_]+)"`)
	accRandomPrefix  = regexp.MustCompile(`acctest\.RandomWithPrefix\("([^"]*)"\)`)
	// A name written as a fixed HCL string rather than through a %-verb: it
	// would collide across runs and, unless it happens to carry the prefix,
	// escape the sweeper.
	accFixedName = regexp.MustCompile(`(?m)^\s*(name|display_name)\s*=\s*"([^%"][^"]*)"`)
)

func acceptanceTestFiles(t *testing.T) map[string]string {
	t.Helper()
	paths, err := filepath.Glob("*_test.go")
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, p := range paths {
		src, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(src), "func TestAcc") {
			files[p] = string(src)
		}
	}
	if len(files) == 0 {
		t.Fatal("found no acceptance test files; has the suite moved?")
	}
	return files
}

func TestSweeperCoversEveryAcceptanceResource(t *testing.T) {
	covered := map[string]bool{}
	for _, rt := range sweep.ResourceTypes() {
		covered[rt] = true
	}
	for path, src := range acceptanceTestFiles(t) {
		for _, m := range accResourceBlock.FindAllStringSubmatch(src, -1) {
			if !covered[m[1]] {
				t.Errorf("%s creates %s, which internal/sweep does not sweep: add it to kinds there", path, m[1])
			}
		}
	}
}

func TestAcceptanceNamesCarryTheSweepPrefix(t *testing.T) {
	for path, src := range acceptanceTestFiles(t) {
		for _, m := range accRandomPrefix.FindAllStringSubmatch(src, -1) {
			if !strings.HasPrefix(m[1], sweep.Prefix) {
				t.Errorf("%s: acctest.RandomWithPrefix(%q) does not start with %q", path, m[1], sweep.Prefix)
			}
		}
		for _, m := range accFixedName.FindAllStringSubmatch(src, -1) {
			t.Errorf("%s: fixed %s = %q; name it with acctest.RandomWithPrefix(%q)", path, m[1], m[2], sweep.Prefix+"...")
		}
	}
}
