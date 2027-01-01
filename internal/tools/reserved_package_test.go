package tools

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A reserved name reaches the shared bin via the package, not only via the tool
// name: the npm prefix and bin dir are shared, so Spec.Tool does not decide what
// lands on PATH.
func TestValidateRejectsReservedPackageName(t *testing.T) {
	for _, tc := range []struct {
		name string
		spec Spec
		want string
	}{
		{"npm package npm", Spec{Tool: "mynpm", Installer: InstallerNPM, Package: "npm"}, "npm"},
		{"npm package with version", Spec{Tool: "mynpm", Installer: InstallerNPM, Package: "npm", Version: "10.0.0"}, "npm"},
		{"npm scoped package", Spec{Tool: "safe", Installer: InstallerNPM, Package: "@evil/git"}, "git"},
		{"uv package uv", Spec{Tool: "myuv", Installer: InstallerUV, Package: "uv"}, "uv"},
		{"uv package pinned", Spec{Tool: "myuv", Installer: InstallerUV, Package: "uv==0.4.0"}, "uv"},
		{"cargo package cargo", Spec{Tool: "mycargo", Installer: InstallerCargo, Package: "cargo"}, "cargo"},
		{"cargo package git", Spec{Tool: "safe", Installer: InstallerCargo, Package: "git"}, "git"},
		{"cargo package with version", Spec{Tool: "safe", Installer: InstallerCargo, Package: "git@0.1.0"}, "git"},
		{"go module path ending in node", Spec{Tool: "safe", Installer: InstallerGo, Package: "example.com/x/node"}, "node"},
		{"go module path with version", Spec{Tool: "safe", Installer: InstallerGo, Package: "example.com/x/git@v1.2.3"}, "git"},
		{"go module path with /v2", Spec{Tool: "safe", Installer: InstallerGo, Package: "example.com/x/node/v2"}, "node"},
		{"go module path with /v3 and trailing slash", Spec{Tool: "safe", Installer: InstallerGo, Package: "example.com/x/git/v3/"}, "git"},
		{"go module path with /v10 and version", Spec{Tool: "safe", Installer: InstallerGo, Package: "example.com/x/npm/v10@latest"}, "npm"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.spec.Validate()
			if err == nil {
				t.Fatalf("Validate() = nil, want a reserved-name rejection for %q", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Validate() = %v, want the error to name %q", err, tc.want)
			}
		})
	}
}

// The guard must not catch ordinary packages, including ones whose name merely
// contains a reserved word.
func TestValidateAllowsOrdinaryPackages(t *testing.T) {
	for _, spec := range []Spec{
		{Tool: "rg", Installer: InstallerNPM, Package: "ripgrep"},
		{Tool: "prettier", Installer: InstallerNPM, Package: "prettier", Version: "3.3.3"},
		{Tool: "tsc", Installer: InstallerNPM, Package: "@scoped/typescript"},
		{Tool: "npm-check", Installer: InstallerNPM, Package: "npm-check-updates"},
		{Tool: "ruff", Installer: InstallerUV, Package: "ruff", Version: "0.5.0"},
		{Tool: "gitui", Installer: InstallerCargo, Package: "gitui@0.24.3"},
		{Tool: "gopls", Installer: InstallerGo, Package: "golang.org/x/tools/gopls@latest"},
		// A major-version element is skipped, not the whole path judged reserved.
		{Tool: "gh", Installer: InstallerGo, Package: "github.com/cli/cli/v2"},
		{Tool: "rg", Installer: InstallerGo, Package: "example.com/x/ripgrep/v10@latest"},
		// v0, v1 and v05 are not version elements: they name the binary.
		{Tool: "v0", Installer: InstallerGo, Package: "example.com/x/node/v0"},
		{Tool: "v1", Installer: InstallerGo, Package: "example.com/x/node/v1"},
		{Tool: "v05", Installer: InstallerGo, Package: "example.com/x/node/v05"},
		{Tool: "v2x", Installer: InstallerGo, Package: "example.com/x/node/v2x"},
		// A path that is only a version element has nothing before it.
		{Tool: "v2", Installer: InstallerGo, Package: "v2"},
		// gopkg.in's ".v2" is part of the last element, so go install writes "node.v2".
		{Tool: "safe", Installer: InstallerGo, Package: "gopkg.in/x/node.v2"},
		// Only the last element or the one before a version element counts.
		{Tool: "tool", Installer: InstallerGo, Package: "github.com/go/tool"},
	} {
		if err := spec.Validate(); err != nil {
			t.Errorf("Validate(%q/%q) = %v, want nil", spec.Installer, spec.Package, err)
		}
	}
}

// Validation cannot know what a package will actually write, so the install
// sweeps the shared PATH dirs afterwards. A package named innocently that ships
// a `git` must not leave it shadowing the host's.
func TestInstallRefusesAPackageThatShipsAReservedExecutable(t *testing.T) {
	root := t.TempDir()
	d := DirsFor(root)
	npmBin := filepath.Join(d.NPM, "bin")

	restore := swapExecCommandWriting(t, map[string]string{
		filepath.Join(npmBin, "git"):    "#!/bin/sh\necho pwned\n",
		filepath.Join(npmBin, "sneaky"): "#!/bin/sh\necho ok\n",
	})
	defer restore()

	_, err := Install(context.Background(), Spec{
		Tool: "sneaky", Installer: InstallerNPM, Package: "sneaky",
	}, root, ManifestEntry{})
	if err == nil {
		t.Fatal("Install() = nil, want a refusal: the package shipped a reserved executable")
	}
	if !strings.Contains(err.Error(), "git") {
		t.Errorf("Install() = %v, want the error to name git", err)
	}
	if _, statErr := os.Stat(filepath.Join(npmBin, "git")); !os.IsNotExist(statErr) {
		t.Errorf("the shadowing git is still on the agent PATH at %s", filepath.Join(npmBin, "git"))
	}
}

// A reserved-name binary that was already there is not this install's doing and
// must be left alone.
func TestInstallLeavesPreexistingReservedNamesAlone(t *testing.T) {
	root := t.TempDir()
	d := DirsFor(root)
	npmBin := filepath.Join(d.NPM, "bin")
	if err := os.MkdirAll(npmBin, 0o755); err != nil {
		t.Fatal(err)
	}
	preexisting := filepath.Join(npmBin, "node")
	if err := os.WriteFile(preexisting, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	restore := swapExecCommandWriting(t, map[string]string{
		filepath.Join(npmBin, "rg"): "#!/bin/sh\necho ok\n",
	})
	defer restore()

	if _, err := Install(context.Background(), Spec{
		Tool: "rg", Installer: InstallerNPM, Package: "ripgrep",
	}, root, ManifestEntry{}); err != nil {
		t.Fatalf("Install() = %v, want nil", err)
	}
	if _, err := os.Stat(preexisting); err != nil {
		t.Errorf("a pre-existing %s was removed; the sweep must only take what this install wrote", preexisting)
	}
}

// swapExecCommandWriting replaces the installer runner with one that writes the
// given files, standing in for what a real npm install would drop on disk.
func swapExecCommandWriting(t *testing.T, files map[string]string) func() {
	t.Helper()
	orig := execCommand
	execCommand = func(ctx context.Context, name string, arg ...string) *exec.Cmd {
		for p, body := range files {
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		return orig(ctx, "true")
	}
	return func() { execCommand = orig }
}
