package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func nativeFixture(t *testing.T) (string, map[string]map[string]string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("# Project\n\nExisting rules."), 0600); err != nil {
		t.Fatal(err)
	}
	return dir, map[string]map[string]string{
		"baton": {
			"SKILL.md":                 "# Baton skill\n",
			"references/guide.md":      "guide\n",
			"references/deep/notes.md": "nested notes\n",
		},
		"review": {
			"SKILL.md":            "# Review skill\n",
			"references/check.md": "checklist\n",
		},
	}
}

func assertMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != want {
		t.Errorf("%s mode = %o, want %o", path, info.Mode().Perm(), want)
	}
}

func assertFile(t *testing.T, path, want string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != want {
		t.Errorf("%s = %q, want %q", path, data, want)
	}
	assertMode(t, path, 0600)
}

func TestInstallNativeAllProviders(t *testing.T) {
	const original = "# Project\n\nExisting rules."
	for _, tc := range []struct {
		provider   string
		nativeDir  string
		nativeFile string
		appends    bool // native instruction file is AGENTS.md itself
	}{
		{"codex", ".agents/skills", "AGENTS.md", true},
		{"claude", ".claude/skills", "CLAUDE.md", false},
		{"qodercli", ".qoder/skills", "AGENTS.md", true},
		{"codebuddy", ".codebuddy/skills", "CODEBUDDY.md", false},
		{"agy", ".agents/skills", ".agents/rules/baton.md", false},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			dir, bundles := nativeFixture(t)
			const brief = "# Baton instructions\n\nUse the skill.\n"
			got, err := installNative(dir, tc.provider, brief, bundles)
			if err != nil {
				t.Fatal(err)
			}
			wantPath := filepath.Join(dir, filepath.FromSlash(tc.nativeDir), "baton", "SKILL.md")
			if got != wantPath || !filepath.IsAbs(got) {
				t.Fatalf("path = %q, want %q", got, wantPath)
			}
			assertFile(t, got, bundles["baton"]["SKILL.md"])

			// Compatibility copies always contain baton and its nested resources.
			for _, compat := range []string{".agents/skills", ".claude/skills"} {
				root := filepath.Join(dir, filepath.FromSlash(compat), "baton")
				assertMode(t, filepath.Join(dir, filepath.FromSlash(compat)), 0700)
				assertMode(t, root, 0700)
				assertFile(t, filepath.Join(root, "SKILL.md"), bundles["baton"]["SKILL.md"])
				assertFile(t, filepath.Join(root, "references/guide.md"), bundles["baton"]["references/guide.md"])
				assertFile(t, filepath.Join(root, "references/deep/notes.md"), bundles["baton"]["references/deep/notes.md"])
				assertMode(t, filepath.Join(root, "references"), 0700)
				assertMode(t, filepath.Join(root, "references/deep"), 0700)
			}

			// Every bound skill is installed in the provider's native location.
			native := filepath.Join(dir, filepath.FromSlash(tc.nativeDir))
			assertFile(t, filepath.Join(native, "review", "SKILL.md"), bundles["review"]["SKILL.md"])
			assertFile(t, filepath.Join(native, "review", "references/check.md"), bundles["review"]["references/check.md"])
			assertFile(t, filepath.Join(native, "baton", "references/deep/notes.md"), bundles["baton"]["references/deep/notes.md"])
			if tc.nativeDir != ".agents/skills" {
				if _, err := os.Lstat(filepath.Join(dir, ".agents/skills/review")); !os.IsNotExist(err) {
					t.Fatal("non-native skill leaked into compatibility directory")
				}
			}
			if tc.nativeDir != ".claude/skills" {
				if _, err := os.Lstat(filepath.Join(dir, ".claude/skills/review")); !os.IsNotExist(err) {
					t.Fatal("non-native skill leaked into compatibility directory")
				}
			}

			instr := filepath.Join(dir, filepath.FromSlash(tc.nativeFile))
			data, err := os.ReadFile(instr)
			if err != nil {
				t.Fatal(err)
			}
			if tc.appends {
				if !strings.HasPrefix(string(data), original) || strings.Count(string(data), brief) != 1 || strings.Count(string(data), original) != 1 {
					t.Fatalf("instruction file did not preserve AGENTS.md and append brief: %q", data)
				}
				assertMode(t, instr, 0600)
			} else {
				if string(data) != brief {
					t.Fatalf("instruction = %q, want exact brief", data)
				}
				assertFile(t, filepath.Join(dir, "AGENTS.md"), original)
			}
			if tc.provider != "codex" && tc.provider != "qodercli" {
				assertFile(t, filepath.Join(dir, "AGENTS.md"), original)
			}
		})
	}
}

func TestInstallNativeAppendsExistingNativeInstruction(t *testing.T) {
	for _, tc := range []struct{ provider, file string }{
		{"claude", "CLAUDE.md"},
		{"codebuddy", "CODEBUDDY.md"},
		{"agy", ".agents/rules/baton.md"},
		{"qodercli", "AGENTS.md"},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			dir, bundles := nativeFixture(t)
			path := filepath.Join(dir, filepath.FromSlash(tc.file))
			const existing = "local instructions"
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(existing), 0644); err != nil {
				t.Fatal(err)
			}
			const brief = "appended brief\n"
			if _, err := installNative(dir, tc.provider, brief, bundles); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(string(data), existing) || strings.Count(string(data), existing) != 1 ||
				strings.Count(string(data), brief) != 1 || !strings.HasSuffix(string(data), brief) {
				t.Fatalf("bad appended content %q", data)
			}
			assertMode(t, path, 0600)
		})
	}
}

func TestInstallNativeRejectsExistingSkillWithoutChanges(t *testing.T) {
	for _, tc := range []struct {
		provider  string
		existing  []string
		untouched []string
	}{
		{"claude", []string{".agents/skills/baton/SKILL.md"}, []string{".claude", "CLAUDE.md"}},
		{"codebuddy", []string{".codebuddy/skills/review/references/check.md"}, []string{".agents", ".claude", "CODEBUDDY.md"}},
		{"codex", []string{".agents/skills/baton"}, []string{".claude"}},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			dir, bundles := nativeFixture(t)
			for _, rel := range tc.existing {
				path := filepath.Join(dir, filepath.FromSlash(rel))
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil && !os.IsExist(err) {
					t.Fatal(err)
				}
				if strings.HasSuffix(rel, "baton") {
					if err := os.MkdirAll(path, 0700); err != nil {
						t.Fatal(err)
					}
				} else if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := installNative(dir, tc.provider, "brief", bundles); err == nil {
				t.Fatal("expected overwrite error")
			}
			for _, rel := range tc.untouched {
				if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel))); !os.IsNotExist(err) {
					t.Errorf("%s should not be created on conflict", rel)
				}
			}
			// The existing file or directory remains.
			for _, rel := range tc.existing {
				if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestInstallNativeRejectsUnsafeInputs(t *testing.T) {
	good := map[string]map[string]string{
		"baton": {"SKILL.md": "# Baton\n"},
	}
	cases := []struct {
		name     string
		provider string
		brief    string
		bundles  map[string]map[string]string
	}{
		{"unknown provider", "unknown", "brief", good},
		{"empty provider", "", "brief", good},
		{"invalid brief", "claude", string([]byte{0xff}), good},
		{"missing baton", "claude", "brief", map[string]map[string]string{"other": {"SKILL.md": "x"}}},
		{"missing baton SKILL", "claude", "brief", map[string]map[string]string{"baton": {"references/a.md": "x"}}},
		{"tricky skill name traversal", "claude", "brief", map[string]map[string]string{"../evil": {"SKILL.md": "x"}, "baton": {"SKILL.md": "x"}}},
		{"tricky skill name slash", "claude", "brief", map[string]map[string]string{"a/b": {"SKILL.md": "x"}, "baton": {"SKILL.md": "x"}}},
		{"tricky skill name dotdot", "claude", "brief", map[string]map[string]string{"..": {"SKILL.md": "x"}, "baton": {"SKILL.md": "x"}}},
		{"tricky skill name hidden", "claude", "brief", map[string]map[string]string{".hidden": {"SKILL.md": "x"}, "baton": {"SKILL.md": "x"}}},
		{"tricky skill name slash back", "claude", "brief", map[string]map[string]string{"a\\b": {"SKILL.md": "x"}, "baton": {"SKILL.md": "x"}}},
		{"path dotdot", "claude", "brief", map[string]map[string]string{"baton": {"SKILL.md": "x", "../escape.md": "x"}}},
		{"path nested dotdot", "claude", "brief", map[string]map[string]string{"baton": {"SKILL.md": "x", "references/../../escape.md": "x"}}},
		{"path absolute", "claude", "brief", map[string]map[string]string{"baton": {"SKILL.md": "x", "/tmp/escape.md": "x"}}},
		{"path empty component", "claude", "brief", map[string]map[string]string{"baton": {"SKILL.md": "x", "a//b.md": "x"}}},
		{"path dot", "claude", "brief", map[string]map[string]string{"baton": {"SKILL.md": "x", "./SKILL.md": "x"}}},
		{"path inner dot", "claude", "brief", map[string]map[string]string{"baton": {"SKILL.md": "x", "a/./b.md": "x"}}},
		{"path backslash", "claude", "brief", map[string]map[string]string{"baton": {"SKILL.md": "x", "a\\b.md": "x"}}},
		{"path trailing slash", "claude", "brief", map[string]map[string]string{"baton": {"SKILL.md": "x", "references/": "x"}}},
		{"path prefix conflict", "claude", "brief", map[string]map[string]string{"baton": {"SKILL.md": "x", "a": "file", "a/b.md": "x"}}},
		{"invalid utf8 content", "claude", "brief", map[string]map[string]string{"baton": {"SKILL.md": string([]byte{0xff})}}},
		{"nul content", "claude", "brief", map[string]map[string]string{"baton": {"SKILL.md": "a\x00b"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir, _ := nativeFixture(t)
			if _, err := installNative(dir, tc.provider, tc.brief, tc.bundles); err == nil {
				t.Fatal("expected error")
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 || entries[0].Name() != "AGENTS.md" {
				t.Fatalf("unsafe input changed directory: %v", entries)
			}
			assertFile(t, filepath.Join(dir, "AGENTS.md"), "# Project\n\nExisting rules.")
		})
	}
}

func TestInstallNativeRejectsSymlinks(t *testing.T) {
	secretDir := t.TempDir()
	secret := filepath.Join(secretDir, "keep.txt")
	if err := os.WriteFile(secret, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}

	t.Run("session dir symlink", func(t *testing.T) {
		realDir, bundles := nativeFixture(t)
		link := filepath.Join(t.TempDir(), "link")
		if err := os.Symlink(realDir, link); err != nil {
			t.Fatal(err)
		}
		if _, err := installNative(link, "claude", "brief", bundles); err == nil {
			t.Fatal("expected symlink directory rejection")
		}
		if _, err := os.Lstat(filepath.Join(realDir, ".claude")); !os.IsNotExist(err) {
			t.Fatal("target was modified through symlink")
		}
	})

	t.Run("instruction file symlink", func(t *testing.T) {
		for _, tc := range []struct{ provider, rel string }{
			{"claude", "CLAUDE.md"},
			{"codebuddy", "CODEBUDDY.md"},
			{"agy", ".agents/rules/baton.md"},
			{"codex", "AGENTS.md"},
		} {
			dir := t.TempDir()
			path := filepath.Join(dir, filepath.FromSlash(tc.rel))
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			if tc.rel != "AGENTS.md" {
				if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("agents"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Symlink(secret, path); err != nil {
				t.Fatal(err)
			}
			bundles := map[string]map[string]string{"baton": {"SKILL.md": "# Baton\n"}}
			if _, err := installNative(dir, tc.provider, "brief", bundles); err == nil {
				t.Errorf("%s: expected symlink rejection for %s", tc.provider, tc.rel)
			}
			assertFile(t, secret, "keep")
		}
	})

	t.Run("skills parent symlink", func(t *testing.T) {
		dir, bundles := nativeFixture(t)
		outside := filepath.Join(t.TempDir(), "outside")
		if err := os.Mkdir(outside, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(dir, ".codebuddy")); err != nil {
			t.Fatal(err)
		}
		if _, err := installNative(dir, "codebuddy", "brief", bundles); err == nil {
			t.Fatal("expected symlink parent rejection")
		}
		entries, err := os.ReadDir(outside)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("outside directory modified: %v", entries)
		}
		if _, err := os.Lstat(filepath.Join(dir, "CODEBUDDY.md")); !os.IsNotExist(err) {
			t.Fatal("partial instruction written before preflight")
		}
	})

	t.Run("existing skill symlink", func(t *testing.T) {
		dir, bundles := nativeFixture(t)
		if err := os.MkdirAll(filepath.Join(dir, ".claude", "skills"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(secretDir, filepath.Join(dir, ".claude", "skills", "baton")); err != nil {
			t.Fatal(err)
		}
		if _, err := installNative(dir, "claude", "brief", bundles); err == nil {
			t.Fatal("expected existing skill rejection")
		}
		entries, err := os.ReadDir(secretDir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1 || entries[0].Name() != "keep.txt" {
			t.Fatalf("symlink target modified: %v", entries)
		}
	})
}

func TestInstallNativeEmptyBriefPreservesFiles(t *testing.T) {
	dir, bundles := nativeFixture(t)
	if _, err := installNative(dir, "codex", "", bundles); err != nil {
		t.Fatal(err)
	}
	assertFile(t, filepath.Join(dir, "AGENTS.md"), "# Project\n\nExisting rules.")
	if _, err := os.Lstat(filepath.Join(dir, ".agents/skills/review/SKILL.md")); err != nil {
		t.Fatal(err)
	}
}
