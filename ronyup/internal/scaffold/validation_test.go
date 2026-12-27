package scaffold

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateFeatureName(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"billing", "my_feature", "feature2"} {
		if err := ValidateFeatureName(name); err != nil {
			t.Errorf("ValidateFeatureName(%q): %v", name, err)
		}
	}

	for _, name := range []string{"", "..", "../billing", "billing/admin", `billing\\admin`, "billing-api", "func"} {
		if err := ValidateFeatureName(name); err == nil {
			t.Errorf("ValidateFeatureName(%q) should fail", name)
		}
	}
}

func TestSetupFeatureRejectsTraversalBeforeWriting(t *testing.T) {
	t.Parallel()

	parent := t.TempDir()
	root := filepath.Join(parent, "workspace")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}

	err := SetupFeature(context.Background(), FeatureRequest{
		StartDir:    root,
		FeatureDir:  "../outside",
		FeatureName: "outside",
	}, DiscardLogger{})
	if err == nil {
		t.Fatal("expected traversal to be rejected")
	}
	if _, err := os.Lstat(filepath.Join(parent, "outside")); !os.IsNotExist(err) {
		t.Fatalf("feature escaped workspace: %v", err)
	}
}

func TestLoadBundlesConfigRejectsUnsafeBundleName(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	manifest := []byte("bundles:\n  ../outside:\n    services: [\"*\"]\n")
	if err := os.WriteFile(filepath.Join(root, BundlesManifestName), manifest, 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := LoadBundlesConfig(root); err == nil {
		t.Fatal("expected unsafe bundle name to be rejected")
	}
}

func TestPrepareWorkspaceDirRefusesFilesystemRoot(t *testing.T) {
	t.Parallel()

	root := filepath.VolumeName(string(filepath.Separator)) + string(filepath.Separator)
	if err := prepareWorkspaceDir(root, true); err == nil {
		t.Fatal("expected forced root replacement to be rejected")
	}
}

func TestNormalizeFeatureRequest(t *testing.T) {
	t.Parallel()

	req := FeatureRequest{FeatureDir: "feature/billing"}
	if err := normalizeFeatureRequest(&req); err != nil {
		t.Fatal(err)
	}
	if req.FeatureDir != "billing" || req.FeaturePrefix != "feature" || req.FeatureName != "billing" {
		t.Fatalf("unexpected normalized request: %+v", req)
	}
}

func TestValidateModulePaths(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		path          string
		wantNew       bool
		wantWorkspace bool
	}{
		{name: "with dot", path: "github.com/example/repo", wantNew: true, wantWorkspace: true},
		{name: "without dot", path: "environments/backend", wantWorkspace: true},
		{name: "single element without dot", path: "backend", wantWorkspace: true},
		{name: "empty", path: ""},
		{name: "parent directory", path: "../outside"},
		{name: "inner parent directory", path: "example/../outside"},
		{name: "absolute", path: "/example/backend"},
		{name: "leading dash", path: "-modfile/backend"},
		{name: "backslash", path: `example\backend`},
		{name: "space", path: "example/back end"},
		{name: "quote", path: `example/"backend`},
		{name: "newline", path: "example/backend\nimport"},
		{name: "version query", path: "example/backend@latest"},
		{name: "replacement", path: "example/backend=../outside"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if err := validateNewModulePath(tt.path); (err == nil) != tt.wantNew {
				t.Errorf("validateNewModulePath(%q) = %v, want valid %t", tt.path, err, tt.wantNew)
			}

			if err := validateWorkspaceModulePath(tt.path); (err == nil) != tt.wantWorkspace {
				t.Errorf("validateWorkspaceModulePath(%q) = %v, want valid %t", tt.path, err, tt.wantWorkspace)
			}
		})
	}
}

func TestRegenerateBundleFeaturesModulePaths(t *testing.T) {
	t.Parallel()

	for _, module := range []string{"github.com/example/repo", "environments/backend"} {
		t.Run(module, func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			featureImport := module + "/feature/billing"

			for name, content := range map[string]string{
				"go.work":                    "go 1.25\n\nuse ./cmd/all-in-one\n",
				"cmd/all-in-one/go.mod":      "module " + module + "/cmd/all-in-one\n\ngo 1.25\n",
				"cmd/all-in-one/features.go": "package main\n\nimport (\n\t_ \"" + featureImport + "\"\n)\n",
				BundlesManifestName:          "bundles:\n  server:\n    services: [feature/billing]\n",
			} {
				file := filepath.Join(root, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
					t.Fatal(err)
				}

				if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}

			if err := os.MkdirAll(filepath.Join(root, "cmd", "server"), 0o755); err != nil {
				t.Fatal(err)
			}

			err := RegenerateBundleFeatures(context.Background(), RegenerateBundlesRequest{StartDir: root}, nil)
			if err != nil {
				t.Fatal(err)
			}

			got, err := os.ReadFile(filepath.Join(root, "cmd", "server", "features.go"))
			if err != nil {
				t.Fatal(err)
			}

			if !strings.Contains(string(got), `"`+featureImport+`"`) {
				t.Fatalf("features.go does not import %q:\n%s", featureImport, got)
			}
		})
	}
}
