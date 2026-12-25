//go:build darwin

package app

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDarwinHelperEnvStripsBundleID(t *testing.T) {
	got := darwinHelperEnv([]string{"PATH=/usr/bin", "__CFBundleIdentifier=me.cyberkiller1999.astra.desk", "HOME=/tmp"})
	if slices.Contains(got, "__CFBundleIdentifier=me.cyberkiller1999.astra.desk") {
		t.Fatalf("bundle id survived: %v", got)
	}
	if !slices.Contains(got, "PATH=/usr/bin") || !slices.Contains(got, "HOME=/tmp") {
		t.Fatalf("other vars lost: %v", got)
	}

	t.Setenv("__CFBundleIdentifier", "me.cyberkiller1999.astra.desk")
	out, ok := hbRun(3*time.Second, "/bin/sh", "-c", "printf '%s' \"${__CFBundleIdentifier:-unset}\"")
	if !ok {
		t.Fatal("hbRun failed")
	}
	if strings.TrimSpace(string(out)) != "unset" {
		t.Fatalf("hbRun inherited __CFBundleIdentifier=%q", string(out))
	}
}
