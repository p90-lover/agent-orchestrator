package agy

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func canonicalTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func fixtureNativeName(base string) string {
	if runtime.GOOS == "windows" {
		return base + ".exe"
	}
	return base
}

func TestPinHeadlessExecutable(t *testing.T) {
	source, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	native, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"agy", "antigravity"} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(canonicalTempDir(t), fixtureNativeName(name))
			if err := os.WriteFile(path, native, 0o700); err != nil {
				t.Fatal(err)
			}
			pin, err := PinHeadlessExecutable(path)
			if err != nil {
				t.Fatal(err)
			}
			assertPath, err := pin.verifiedPath()
			if err != nil || assertPath != path {
				t.Fatalf("expected exact canonical path; got %q, %v", assertPath, err)
			}
		})
	}

	t.Run("rejects discovery, command wrappers, wrong file types, and noncanonical paths", func(t *testing.T) {
		dir := canonicalTempDir(t)
		agyName := fixtureNativeName("agy")
		script := filepath.Join(dir, agyName)
		if err := os.WriteFile(script, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		sub := filepath.Join(dir, "exists")
		if err := os.Mkdir(sub, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(sub, agyName), 0o700); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{
			"", agyName, filepath.Join(dir, "missing", agyName), filepath.Join(dir, "agy.cmd"),
			filepath.Join(dir, "agy.bat"), script, filepath.Join(sub, agyName),
			sub + string(filepath.Separator) + ".." + string(filepath.Separator) + agyName,
		} {
			if _, err := PinHeadlessExecutable(path); err == nil {
				t.Errorf("accepted invalid executable %q", path)
			}
		}
		if runtime.GOOS != "windows" {
			link := filepath.Join(dir, fixtureNativeName("antigravity"))
			if err := os.Symlink(source, link); err != nil {
				t.Fatal(err)
			}
			if _, err := PinHeadlessExecutable(link); err == nil {
				t.Fatal("accepted a symlink instead of a canonical executable path")
			}
			if err := os.Remove(script); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(script, native, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := PinHeadlessExecutable(script); err == nil {
				t.Fatal("accepted a file with no execute permission")
			}
		}
	})
}

func TestHeadlessPinnedExecutableFailsClosed(t *testing.T) {
	original, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	native, err := os.ReadFile(original)
	if err != nil {
		t.Fatal(err)
	}
	workspace := canonicalTempDir(t)
	for _, replace := range []bool{false, true} {
		path := filepath.Join(canonicalTempDir(t), fixtureNativeName("agy"))
		if err := os.WriteFile(path, native, 0o700); err != nil {
			t.Fatal(err)
		}
		pin, err := PinHeadlessExecutable(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(path, path+".previous"); err != nil {
			t.Fatal(err)
		}
		if replace {
			// Even another eligible native file at the same name is not the original pin.
			if err := os.WriteFile(path, native, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		runner := headlessRunner{
			resolve: func(context.Context) (string, error) {
				t.Fatal("discovery ran despite a pinned executable")
				return "", nil
			},
			command: func(context.Context, string, ...string) *exec.Cmd {
				t.Fatal("a missing or replaced executable reached process launch")
				return nil
			},
		}
		result, err := runner.run(t.Context(), HeadlessConfig{
			UseCLIPermissions: true, WorkspacePath: workspace, Prompt: "test", PinnedExecutable: pin,
		}, func(HeadlessEvent) error {
			t.Fatal("a missing or replaced executable produced a start marker")
			return nil
		})
		if !errors.Is(err, ErrHeadlessExecutableUnavailable) || result.Status != "ERROR" {
			t.Fatalf("replace=%v: result=%+v, error=%v", replace, result, err)
		}
	}
}
