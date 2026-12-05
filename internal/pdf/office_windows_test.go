//go:build windows

package pdf

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/seiortech/mtools-sdk/pluginapi"
)

func TestEnsureMSOfficeProfileDirs(t *testing.T) {
	profile := t.TempDir()
	t.Setenv("USERPROFILE", profile)

	if err := ensureMSOfficeProfileDirs(); err != nil {
		t.Fatalf("ensureMSOfficeProfileDirs: %v", err)
	}

	for _, rel := range []string{
		"Desktop",
		"Documents",
		filepath.Join("AppData", "Local"),
		filepath.Join("AppData", "Roaming"),
	} {
		info, err := os.Stat(filepath.Join(profile, rel))
		if err != nil || !info.IsDir() {
			t.Fatalf("expected profile dir %s to exist (err=%v)", rel, err)
		}
	}
}

func TestWithMSOfficeUserProfileEnvRestoresAndCleansUp(t *testing.T) {
	origFn := windowsUserProfileDirFn
	t.Cleanup(func() { windowsUserProfileDirFn = origFn })

	fakeDir := t.TempDir()
	realDir := t.TempDir()
	t.Setenv("USERPROFILE", fakeDir)
	windowsUserProfileDirFn = func() (string, error) { return realDir, nil }

	restore := withMSOfficeUserProfileEnv(pluginapi.DefaultLogger())
	if got := os.Getenv("USERPROFILE"); got != realDir {
		restore()
		t.Fatalf("USERPROFILE during COM = %q, want %q", got, realDir)
	}
	for _, rel := range []string{
		"Desktop",
		"Documents",
		filepath.Join("AppData", "Local"),
		filepath.Join("AppData", "Roaming"),
	} {
		if info, err := os.Stat(filepath.Join(realDir, rel)); err != nil || !info.IsDir() {
			restore()
			t.Fatalf("expected %s inside %s (err=%v)", rel, realDir, err)
		}
	}
	restore()

	if got := os.Getenv("USERPROFILE"); got != fakeDir {
		t.Fatalf("USERPROFILE after restore = %q, want %q", got, fakeDir)
	}
}
