//go:build unix

package bq

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fakeGcloud puts a gcloud running script first on PATH and clears the
// environment variables DefaultProject reads first.
func fakeGcloud(t *testing.T, script string) {
	t.Helper()

	t.Setenv("GOOGLE_CLOUD_PROJECT", "")
	t.Setenv("CLOUDSDK_CORE_PROJECT", "")

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gcloud"), []byte("#!/bin/sh\n"+script), 0o755); err != nil { //nolint:gosec // an executable test script
		t.Fatal(err)
	}

	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// A process gcloud leaves behind holding its output open no longer holds
// DefaultProject past its deadline: it returns the project gcloud printed
// once gcloudWaitDelay has passed. The control, a gcloud that leaves
// nothing behind, answers at once.
func TestDefaultProjectStopsWaitingForGrandchild(t *testing.T) {
	for _, tc := range []struct {
		name, script string
		max          time.Duration
	}{
		{"grandchild holds stdout", "printf 'synthetic-proj\\n'\nsleep 5 &\nexit 0\n", 150*time.Millisecond + gcloudWaitDelay + time.Second},
		{"control", "printf 'synthetic-proj\\n'\n", time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakeGcloud(t, tc.script)

			ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
			defer cancel()

			start := time.Now()
			got := DefaultProject(ctx)

			if took := time.Since(start); got != "synthetic-proj" || took > tc.max {
				t.Fatalf("DefaultProject = %q after %v, want synthetic-proj within %v", got, took, tc.max)
			}
		})
	}
}

// Only the head of gcloud's output is kept: an answer past
// gcloudMaxOutput is cut there; one just under it is whole.
func TestDefaultProjectOutputBound(t *testing.T) {
	for _, n := range []int{gcloudMaxOutput - 1, 4 * gcloudMaxOutput} {
		fakeGcloud(t, "head -c "+strconv.Itoa(n)+" /dev/zero | tr '\\0' p\n")

		if got := DefaultProject(t.Context()); len(got) != min(n, gcloudMaxOutput) || strings.Trim(got, "p") != "" {
			t.Fatalf("%d bytes printed: DefaultProject kept %d, want %d", n, len(got), min(n, gcloudMaxOutput))
		}
	}
}
