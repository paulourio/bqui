package main

import (
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// makefileFlag points the Makefile tests at another copy of the
// Makefile, for a negative control against an older revision.
var makefileFlag = flag.String("makefile", "", "Makefile to test instead of the repository's")

// testMakefile is the Makefile under test and the repository root.
func testMakefile(t *testing.T) (mk, root string) {
	t.Helper()

	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("no make")
	}

	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}

	mk = *makefileFlag
	if mk == "" {
		mk = filepath.Join(root, "Makefile")
	}

	if _, err := os.Stat(mk); err != nil {
		t.Skip("needs the repository's Makefile")
	}

	return mk, root
}

// makeFile runs make -f <Makefile under test> with args in the
// repository root, with extra environment entries and without the
// caller's VM_*, VMTEST* and MAKE* settings.
func makeFile(t *testing.T, extraEnv []string, args ...string) (string, error) {
	t.Helper()

	mk, root := testMakefile(t)
	c := exec.Command("make", append([]string{"-s", "--no-print-directory", "-f", mk}, args...)...)
	c.Dir = root
	c.Env = append(cleanMakeEnv(), extraEnv...)
	out, err := c.CombinedOutput()

	return string(out), err
}

// TestMakeVMTestRunKeepsDollar: a $ in VMTEST_RUN reaches -test.run as
// written, whether VMTEST_RUN comes from the command line, from the
// environment, or through MAKEFLAGS into the make that tools/vmtests.sh
// starts for each binary. A command-line value used to expand $| to
// nothing, so '^TestA$|^TestB$' became '^TestA^TestB$' and matched no test.
func TestMakeVMTestRunKeepsDollar(t *testing.T) {
	const re = `^TestA$|^TestB$`

	want := `-test.run '\''` + re + `'\''`

	t.Run("command line", func(t *testing.T) {
		out, err := makeFile(t, nil, "-n", "vm-test-bin", "VMTEST_BIN=x.test", "VMTEST_RUN="+re)
		if err != nil || !strings.Contains(out, want) {
			t.Errorf("want %s in the remote command: %v\n%s", want, err, out)
		}
	})

	t.Run("environment", func(t *testing.T) {
		out, err := makeFile(t, []string{"VMTEST_RUN=" + re}, "-n", "vm-test-bin", "VMTEST_BIN=x.test")
		if err != nil || !strings.Contains(out, want) {
			t.Errorf("want %s in the remote command: %v\n%s", want, err, out)
		}
	})

	// The doubled form people type out of habit stays a valid RE2 regex.
	t.Run("doubled", func(t *testing.T) {
		out, err := makeFile(t, nil, "-n", "vm-test-bin", "VMTEST_BIN=x.test", "VMTEST_RUN=^TestA$$")
		if err != nil || !strings.Contains(out, `-test.run '\''^TestA$$'\''`) {
			t.Errorf("doubled $: %v\n%s", err, out)
		}
	})

	// vmtests.sh runs plain make (through vmslot.sh and the queue), which
	// reads the outer command-line value from MAKEFLAGS.
	t.Run("sub-make", func(t *testing.T) {
		outer := filepath.Join(t.TempDir(), "outer.mk")
		body := "sub:\n\t@sh -c 'make -s --no-print-directory -f \"$$BQUI_TEST_MAKEFILE\" -n vm-test-bin VMTEST_BIN=x.test'\n"

		if err := os.WriteFile(outer, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}

		mk, root := testMakefile(t)
		c := exec.Command("make", "-s", "--no-print-directory", "-f", outer, "sub", "VMTEST_RUN="+re)
		c.Dir = root
		c.Env = append(cleanMakeEnv(), "BQUI_TEST_MAKEFILE="+mk)

		out, err := c.CombinedOutput()
		if err != nil || !strings.Contains(string(out), want) {
			t.Errorf("want %s in the sub-make's remote command: %v\n%s", want, err, out)
		}
	})
}

// TestMakeVMTestCount: VMTEST_COUNT reaches -test.count, 1 by default,
// and anything but a positive integer is refused before a job is queued.
func TestMakeVMTestCount(t *testing.T) {
	for _, c := range []struct {
		count, want string
	}{
		{"", "-test.count=1 "},
		{"1", "-test.count=1 "},
		{"20", "-test.count=20 "},
	} {
		args := []string{"-n", "vm-test-bin", "VMTEST_BIN=x.test"}
		if c.count != "" {
			args = append(args, "VMTEST_COUNT="+c.count)
		}

		out, err := makeFile(t, nil, args...)
		if err != nil || !strings.Contains(out, c.want) {
			t.Errorf("VMTEST_COUNT=%q: want %q in the remote command: %v\n%s", c.count, c.want, err, out)
		}
	}

	for _, bad := range []string{"0", "01", "-1", "1.5", "abc", "1 2", "$x", "1'"} {
		out, err := makeFile(t, nil, "-n", "vm-test-bin", "VMTEST_BIN=x.test", "VMTEST_COUNT="+bad)
		if err == nil || !strings.Contains(out, "VMTEST_COUNT must be a positive integer") {
			t.Errorf("VMTEST_COUNT=%q: want a refusal, got err=%v\n%s", bad, err, out)
		}
	}

	// An empty value set on purpose is refused too, from the environment.
	out, err := makeFile(t, []string{"VMTEST_COUNT="}, "-n", "vm-test-bin", "VMTEST_BIN=x.test")
	if err == nil || !strings.Contains(out, "VMTEST_COUNT must be a positive integer") {
		t.Errorf("empty VMTEST_COUNT: want a refusal, got err=%v\n%s", err, out)
	}
}

// TestMakeVMObjcCheck: vm-smoke and vm-restore launch the app with
// BQUI_OBJC_CHECK_ARGS=1 by default, also beside a VM_SMOKE_ENV of one's
// own; VM_OBJC_CHECK=0 leaves it out and other values are refused.
func TestMakeVMObjcCheck(t *testing.T) {
	const check = "--env BQUI_OBJC_CHECK_ARGS=1"

	for _, c := range []struct {
		args []string
		want int
	}{
		{[]string{"vm-smoke-locked"}, 1},
		{[]string{"vm-smoke-locked", "VM_SMOKE_ENV=NSZombieEnabled=YES"}, 1},
		{[]string{"vm-smoke-locked", "VM_OBJC_CHECK=0"}, 0},
		{[]string{"vm-restore-locked"}, 1},
		{[]string{"vm-restore-locked", "VM_OBJC_CHECK=0"}, 0},
	} {
		out, err := makeFile(t, nil, append([]string{"-n"}, c.args...)...)
		if err != nil || strings.Count(out, check) != c.want {
			t.Errorf("make %s: %d × %q, want %d: %v\n%s", strings.Join(c.args, " "), strings.Count(out, check), check, c.want, err, out)
		}

		if strings.Contains(strings.Join(c.args, " "), "NSZombieEnabled") && !strings.Contains(out, "--env NSZombieEnabled=YES") {
			t.Errorf("make %s: VM_SMOKE_ENV dropped\n%s", strings.Join(c.args, " "), out)
		}
	}

	for _, bad := range []string{"yes", "1 0", "0 1", "1 1", "", "01", "$x"} {
		out, err := makeFile(t, nil, "-n", "vm-smoke-locked", "VM_OBJC_CHECK="+bad)
		if err == nil || !strings.Contains(out, "VM_OBJC_CHECK must be 0 or 1") {
			t.Errorf("VM_OBJC_CHECK=%q: want a refusal, got err=%v\n%s", bad, err, out)
		}
	}
}

// TestMakeRefusesUnsafeDeletePaths: the folders that recipes delete with
// rm -rf (XTEST, VMTEST) refuse ., .., absolute values and folders outside
// dist/; VM_DIR refuses other spellings of a folder (./, a trailing /, a
// $); and vm-clean-locked refuses the folder that holds the user's own
// builds on the Mini. (vm-clean itself is not run: make runs its $(MAKE) line even
// under -n, which would queue a real job.)
func TestMakeRefusesUnsafeDeletePaths(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"-n", "test-build", "XTEST=."}, "XTEST must be a plain relative path"},
		{[]string{"-n", "test-build", "XTEST=/tmp/x"}, "XTEST must be a plain relative path"},
		{[]string{"-n", "vm-test", "VMTEST=.."}, "VMTEST must be a plain relative path"},
		{[]string{"-n", "vm-test", "VMTEST=a/../.."}, "VMTEST must be a plain relative path"},
		// Outside DIST: deleting it would take a source folder.
		{[]string{"-n", "test-build", "XTEST=internal"}, "XTEST must be a folder under dist/"},
		{[]string{"-n", "vm-test", "VMTEST=tools"}, "VMTEST must be a folder under dist/"},
		{[]string{"-n", "vm-test", "VMTEST=dist/"}, "VMTEST must be a plain relative path"},
		{[]string{"-n", "test-build", "XTEST=dist/x'y"}, "XTEST must be a plain relative path"},
		{[]string{"-n", "vm-clean-locked", "VM_DIR=bqui-dev", "VM_SLOTS=none"}, "VM_DIR=bqui-dev"},
		// The Mini's file system ignores case.
		{[]string{"-n", "vm-clean-locked", "VM_DIR=BQUI-DEV", "VM_SLOTS=none"}, "vm-clean refuses VM_DIR=BQUI-DEV"},
		{[]string{"-n", "vm-clean-locked", "VM_DIR=Bqui-dev", "VM_SLOTS=none"}, "vm-clean refuses VM_DIR=Bqui-dev"},
		// Other spellings of the user's folder.
		{[]string{"-n", "vm-clean-locked", "VM_DIR=./bqui-dev", "VM_SLOTS=none"}, "VM_DIR must be a plain relative path"},
		{[]string{"-n", "vm-clean-locked", "VM_DIR=bqui-dev/", "VM_SLOTS=none"}, "VM_DIR must be a plain relative path"},
		{[]string{"-n", "vm-clean-locked", "VM_DIR=bqui-dev//", "VM_SLOTS=none"}, "VM_DIR must be a plain relative path"},
		{[]string{"-n", "vm-clean-locked", "VM_DIR=bqui-dev/.", "VM_SLOTS=none"}, "VM_DIR must be a plain relative path"},
		{[]string{"-n", "vm-clean-locked", "VM_DIR=$$HOME/bqui-dev", "VM_SLOTS=none"}, "VM_DIR must be a plain relative path"},
		{[]string{"-n", "vm-clean-locked", "VM_DIR=x/../bqui-dev", "VM_SLOTS=none"}, "VM_DIR must be a plain relative path"},
	}

	for _, c := range cases {
		out, err := makeFile(t, nil, c.args...)
		if err == nil || !strings.Contains(out, c.want) {
			t.Errorf("make %s: want a refusal naming %q, got err=%v\n%s", strings.Join(c.args, " "), c.want, err, out)
		}
	}

	// Controls just inside the bound: the default folders and another
	// worktree's VM_DIR pass the checks.
	for _, args := range [][]string{
		{"-n", "vm-clean-locked", "VM_DIR=bqui-dev-wt1", "VM_SLOTS=none"},
		{"-n", "vm-test-bin", "VMTEST_BIN=x.test", "VMTEST=dist/vmtest2"},
		{"-n", "test-build", "XTEST=dist/xtest2"},
		{"-n", "vm-clean-locked", "VM_DIR=bqui-dev-x/sub", "VM_SLOTS=none"},
	} {
		if out, err := makeFile(t, nil, args...); err != nil {
			t.Errorf("make %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
}

// cleanMakeEnv is the environment without the caller's VM_*, VMTEST* and
// MAKE* settings.
func cleanMakeEnv() []string {
	env := []string{"MAKEFLAGS=", "MAKELEVEL="}

	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "VM_") && !strings.HasPrefix(kv, "VMTEST") && !strings.HasPrefix(kv, "MAKE") {
			env = append(env, kv)
		}
	}

	return env
}
