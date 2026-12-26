package agent

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"unicode/utf8"
)

type nativeProfile struct {
	skills      string
	instruction string
}

// Workspace-local layouts only. External HOME configuration is never touched.
var nativeProfiles = map[string]nativeProfile{
	"codex":     {skills: ".agents/skills", instruction: "AGENTS.md"},
	"claude":    {skills: ".claude/skills", instruction: "CLAUDE.md"},
	"qodercli":  {skills: ".qoder/skills", instruction: "AGENTS.md"},
	"codebuddy": {skills: ".codebuddy/skills", instruction: "CODEBUDDY.md"},
	"agy":       {skills: ".agents/skills", instruction: ".agents/rules/baton.md"},
}

// installNative writes native instructions and skill bundles into a fresh
// prepared session directory. Existing project AGENTS.md is preserved by
// appending brief; existing skills and symlinks are never overwritten.
func installNative(dir, provider, brief string, bundles map[string]map[string]string) (string, error) {
	profile, ok := nativeProfiles[provider]
	if !ok {
		return "", fmt.Errorf("unknown provider %q", provider)
	}
	if dir == "" {
		return "", errors.New("missing session directory")
	}
	if !utf8.ValidString(brief) {
		return "", errors.New("brief must be valid UTF-8")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("session path must be a regular directory")
	}

	names := make([]string, 0, len(bundles))
	for name := range bundles {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if err := validSkillName(name); err != nil {
			return "", err
		}
		if err := validateBundle(bundles[name]); err != nil {
			return "", fmt.Errorf("skill %q: %w", name, err)
		}
	}
	if _, ok := bundles["baton"]; !ok {
		return "", errors.New("missing built-in baton skill")
	}
	if _, ok := bundles["baton"]["SKILL.md"]; !ok {
		return "", errors.New("baton skill missing SKILL.md")
	}

	targets := map[string]map[string]string{}
	add := func(skillsDir, name string) {
		rel := skillsDir + "/" + name
		if _, exists := targets[rel]; !exists {
			targets[rel] = bundles[name]
		}
	}
	// Compatibility locations always carry the built-in Baton skill.
	for _, skillsDir := range []string{".agents/skills", ".claude/skills"} {
		add(skillsDir, "baton")
	}
	// The provider's own workspace location carries all bound skills.
	for _, name := range names {
		add(profile.skills, name)
	}
	roots := make([]string, 0, len(targets))
	for rel := range targets {
		roots = append(roots, rel)
	}
	sort.Strings(roots)

	// Preflight every path before making any changes.
	if err := checkExistingPlainFile(abs, "AGENTS.md"); err != nil {
		return "", err
	}
	existingInstruction, instructionExists, err := inspectInstruction(abs, profile.instruction)
	if err != nil {
		return "", err
	}
	for _, rel := range roots {
		if err := checkDirChain(abs, path.Dir(rel)); err != nil {
			return "", err
		}
		full := filepath.Join(abs, filepath.FromSlash(rel))
		_, err := os.Lstat(full)
		if err == nil {
			return "", fmt.Errorf("refusing to overwrite existing skill %q", rel)
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}

	if brief != "" {
		content := appendBrief(existingInstruction, brief)
		if err := writeInstruction(abs, profile.instruction, content, instructionExists); err != nil {
			return "", err
		}
	}

	for _, relRoot := range roots {
		if err := writeSkill(abs, relRoot, targets[relRoot]); err != nil {
			return "", err
		}
	}

	return filepath.Join(abs, filepath.FromSlash(profile.skills), "baton", "SKILL.md"), nil
}

func validSkillName(name string) error {
	if name == "" || name == "." || name == ".." || name[0] == '.' {
		return fmt.Errorf("invalid skill name %q", name)
	}
	if !utf8.ValidString(name) || strings.ContainsAny(name, "/\\\x00") {
		return fmt.Errorf("invalid skill name %q", name)
	}
	return nil
}

func validateBundle(files map[string]string) error {
	for rel, content := range files {
		if err := validateBundlePath(rel); err != nil {
			return err
		}
		if !utf8.ValidString(content) || strings.ContainsRune(content, 0) {
			return fmt.Errorf("file %q must be valid UTF-8 text", rel)
		}
	}
	// A file path cannot also be a parent directory of another file.
	for rel := range files {
		parts := strings.Split(rel, "/")
		for i := 1; i < len(parts); i++ {
			if _, ok := files[strings.Join(parts[:i], "/")]; ok {
				return fmt.Errorf("path conflict at %q", rel)
			}
		}
	}
	return nil
}

func validateBundlePath(rel string) error {
	if rel == "" || !utf8.ValidString(rel) || strings.ContainsAny(rel, "\\\x00") {
		return fmt.Errorf("invalid relative path %q", rel)
	}
	if strings.HasPrefix(rel, "/") || path.IsAbs(rel) || path.Clean(rel) != rel {
		return fmt.Errorf("invalid relative path %q", rel)
	}
	for _, part := range strings.Split(rel, "/") {
		if part == "" || part == "." || part == ".." {
			return fmt.Errorf("invalid relative path %q", rel)
		}
	}
	return nil
}

func appendBrief(existing, brief string) string {
	if brief == "" {
		return existing
	}
	if existing == "" {
		return brief
	}
	sep := "\n\n"
	if strings.HasSuffix(existing, "\n\n") {
		sep = ""
	} else if strings.HasSuffix(existing, "\n") {
		sep = "\n"
	}
	return existing + sep + brief
}

func checkExistingPlainFile(root, rel string) error {
	full := filepath.Join(root, filepath.FromSlash(rel))
	info, err := os.Lstat(full)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("symbolic link not allowed: %q", rel)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("not a regular file: %q", rel)
	}
	return nil
}

// checkDirChain verifies that every existing component of relDir below root
// is a real directory, never a symlink or other file type. Missing components
// are allowed and will be created later.
func checkDirChain(root, relDir string) error {
	if relDir == "" || relDir == "." {
		return nil
	}
	cur := root
	for _, part := range strings.Split(relDir, "/") {
		if part == "" || part == "." || part == ".." {
			return fmt.Errorf("invalid directory %q", relDir)
		}
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("symbolic link not allowed: %q", relDir)
		}
		if !info.IsDir() {
			return fmt.Errorf("not a directory: %q", relDir)
		}
	}
	return nil
}

func ensureDir(root, relDir string) error {
	if relDir == "" || relDir == "." {
		return nil
	}
	cur := root
	for _, part := range strings.Split(relDir, "/") {
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("symbolic link not allowed: %q", relDir)
			}
			if !info.IsDir() {
				return fmt.Errorf("not a directory: %q", relDir)
			}
			continue
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := os.Mkdir(cur, 0700); err != nil {
			return err
		}
		if err := os.Chmod(cur, 0700); err != nil {
			return err
		}
	}
	return nil
}

func inspectInstruction(root, rel string) (string, bool, error) {
	if rel == "" {
		return "", false, errors.New("missing native instruction path")
	}
	if err := checkDirChain(root, path.Dir(rel)); err != nil {
		return "", false, err
	}
	full := filepath.Join(root, filepath.FromSlash(rel))
	info, err := os.Lstat(full)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", false, fmt.Errorf("instruction file cannot be a symbolic link: %q", rel)
	}
	if !info.Mode().IsRegular() {
		return "", false, fmt.Errorf("instruction path is not a regular file: %q", rel)
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Nlink > 1 {
		return "", false, fmt.Errorf("instruction file has multiple links: %q", rel)
	}
	f, err := os.OpenFile(full, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, (2<<20)+1))
	if err != nil {
		return "", false, err
	}
	if len(data) > 2<<20 || !utf8.Valid(data) {
		return "", false, fmt.Errorf("invalid existing instruction file: %q", rel)
	}
	return string(data), true, nil
}

func writeInstruction(root, rel, content string, exists bool) error {
	if err := checkDirChain(root, path.Dir(rel)); err != nil {
		return err
	}
	if err := ensureDir(root, path.Dir(rel)); err != nil {
		return err
	}
	full := filepath.Join(root, filepath.FromSlash(rel))
	flags := os.O_WRONLY | syscall.O_NOFOLLOW
	if exists {
		flags |= os.O_TRUNC
	} else {
		flags |= os.O_CREATE | os.O_EXCL
	}
	f, err := os.OpenFile(full, flags, 0600)
	if err != nil {
		return err
	}
	if _, err = f.WriteString(content); err == nil {
		err = f.Chmod(0600)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

func writeSkill(root, relRoot string, files map[string]string) error {
	if err := ensureDir(root, path.Dir(relRoot)); err != nil {
		return err
	}
	fullRoot := filepath.Join(root, filepath.FromSlash(relRoot))
	if err := os.Mkdir(fullRoot, 0700); err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("refusing to overwrite existing skill %q", relRoot)
		}
		return err
	}
	if err := os.Chmod(fullRoot, 0700); err != nil {
		return err
	}
	paths := make([]string, 0, len(files))
	for rel := range files {
		paths = append(paths, rel)
	}
	sort.Strings(paths)
	for _, rel := range paths {
		parent := path.Join(relRoot, path.Dir(rel))
		if err := ensureDir(root, parent); err != nil {
			return err
		}
		full := filepath.Join(fullRoot, filepath.FromSlash(rel))
		f, err := os.OpenFile(full, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0600)
		if err != nil {
			return err
		}
		_, err = f.WriteString(files[rel])
		if err == nil {
			err = f.Chmod(0600)
		}
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return err
		}
	}
	return nil
}
