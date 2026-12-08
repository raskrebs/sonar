package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSkillContentIsAValidSkill(t *testing.T) {
	c := SkillContent()
	if !strings.HasPrefix(c, "---\n") {
		t.Fatal("SKILL.md must start with YAML frontmatter on line 1")
	}
	end := strings.Index(c[4:], "\n---\n")
	if end < 0 {
		t.Fatal("SKILL.md frontmatter is not closed")
	}
	fm := c[4 : 4+end]
	if !strings.Contains(fm, "name: "+SkillName) {
		t.Errorf("frontmatter missing name: %s, got:\n%s", SkillName, fm)
	}
	if !strings.Contains(fm, "description:") {
		t.Errorf("frontmatter missing description, got:\n%s", fm)
	}
	if !strings.Contains(fm, "Use when") && !strings.Contains(fm, "Use whenever") {
		t.Errorf("description must carry triggers, got:\n%s", fm)
	}
	if !IsManaged(c) {
		t.Error("bundled SKILL.md must carry the managed marker")
	}
	if !strings.Contains(c, managedMarker()) {
		t.Errorf("bundled marker must match version %d", SkillVersion)
	}
	if !strings.Contains(c, "sonar start --") {
		t.Error("skill must teach `sonar start --`")
	}
}

func TestInstallSkillWritesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".claude", "skills", "sonar", "SKILL.md")
	act, err := InstallSkill(path, false)
	if err != nil {
		t.Fatal(err)
	}
	if act != ActionWrote {
		t.Errorf("action = %q, want %q", act, ActionWrote)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != SkillContent() {
		t.Error("written file does not match the bundled skill")
	}
}

func TestInstallSkillWritesTheGuideBesideIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".claude", "skills", "sonar", "SKILL.md")
	if _, err := InstallSkill(path, false); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(filepath.Dir(path), "references", "sonar-yaml.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != ReferenceContent() || !IsManaged(string(got)) {
		t.Error("written guide does not match the bundled one under the managed marker")
	}
	if !strings.Contains(SkillContent(), "references/sonar-yaml.md") {
		t.Error("SKILL.md does not link the guide it installs")
	}

	// A skill whose guide went missing is rewritten, not reported unchanged.
	if err := os.Remove(ReferencePath(path)); err != nil {
		t.Fatal(err)
	}
	act, err := InstallSkill(path, false)
	if err != nil {
		t.Fatal(err)
	}
	if act != ActionWrote {
		t.Errorf("action = %q, want %q", act, ActionWrote)
	}
}

func TestInstallSkillIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "SKILL.md")
	if _, err := InstallSkill(path, false); err != nil {
		t.Fatal(err)
	}
	act, err := InstallSkill(path, false)
	if err != nil {
		t.Fatal(err)
	}
	if act != ActionUnchanged {
		t.Errorf("second install action = %q, want %q", act, ActionUnchanged)
	}
}

func TestInstallSkillOverwritesAManagedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "SKILL.md")
	stale := "---\nname: sonar\ndescription: old\n---\n" + managedMarker() + "\n\nold body\n"
	if err := os.WriteFile(path, []byte(stale), 0o644); err != nil {
		t.Fatal(err)
	}
	act, err := InstallSkill(path, false)
	if err != nil {
		t.Fatal(err)
	}
	if act != ActionWrote {
		t.Errorf("action = %q, want %q", act, ActionWrote)
	}
	got, _ := os.ReadFile(path)
	if string(got) != SkillContent() {
		t.Error("managed file should have been overwritten")
	}
}

func TestInstallSkillRefusesAnUnmanagedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "SKILL.md")
	mine := "---\nname: sonar\ndescription: hand written\n---\n\nmy own skill\n"
	if err := os.WriteFile(path, []byte(mine), 0o644); err != nil {
		t.Fatal(err)
	}
	act, err := InstallSkill(path, false)
	if err == nil {
		t.Fatal("expected an error refusing to overwrite an unmanaged file")
	}
	if act != ActionSkipped {
		t.Errorf("action = %q, want %q", act, ActionSkipped)
	}
	got, _ := os.ReadFile(path)
	if string(got) != mine {
		t.Error("unmanaged file must be left byte-identical")
	}
}

func TestInstallSkillForceOverwritesAnUnmanagedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "SKILL.md")
	if err := os.WriteFile(path, []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	act, err := InstallSkill(path, true)
	if err != nil {
		t.Fatal(err)
	}
	if act != ActionWrote {
		t.Errorf("action = %q, want %q", act, ActionWrote)
	}
	got, _ := os.ReadFile(path)
	if string(got) != SkillContent() {
		t.Error("--force should overwrite")
	}
}

func TestUninstallSkillRemovesOnlyManagedDirectories(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "skills", "sonar", "SKILL.md")
	if _, err := InstallSkill(path, false); err != nil {
		t.Fatal(err)
	}
	act, err := UninstallSkill(path)
	if err != nil {
		t.Fatal(err)
	}
	if act != ActionRemoved {
		t.Errorf("action = %q, want %q", act, ActionRemoved)
	}
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Error("skill directory should be gone")
	}
}

func TestInstallSkillRefusesAnUnmanagedGuide(t *testing.T) {
	path := filepath.Join(t.TempDir(), "skills", "sonar", "SKILL.md")
	ref := ReferencePath(path)
	mine := "# my own notes on sonar.yaml\n"
	if err := os.MkdirAll(filepath.Dir(ref), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ref, []byte(mine), 0o644); err != nil {
		t.Fatal(err)
	}
	act, err := InstallSkill(path, false)
	if err == nil || act != ActionSkipped {
		t.Fatalf("InstallSkill = %q, %v; want skipped with an error", act, err)
	}
	if got, _ := os.ReadFile(ref); string(got) != mine {
		t.Error("an unmanaged guide must be left byte-identical")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("SKILL.md must not be written when its guide is refused")
	}

	if act, err := InstallSkill(path, true); err != nil || act != ActionWrote {
		t.Fatalf("InstallSkill --force = %q, %v", act, err)
	}
	if !SkillCurrent(path) {
		t.Error("--force should write both files")
	}
}

// TestInstallSkillWritesTheGuideFirst: when the guide cannot be written, no
// SKILL.md is left behind linking to it.
func TestInstallSkillWritesTheGuideFirst(t *testing.T) {
	path := filepath.Join(t.TempDir(), "skills", "sonar", "SKILL.md")
	// A file where the references directory should be makes the guide fail.
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Dir(ReferencePath(path)), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallSkill(path, true); err == nil {
		t.Fatal("expected the guide's write to fail")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("SKILL.md was written although its guide was not")
	}
}

func TestUninstallSkillOutsideASonarDirRemovesTheGuide(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "skills", "ports")
	path := filepath.Join(dir, "SKILL.md")
	if _, err := InstallSkill(path, false); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "notes.md")
	if err := os.WriteFile(other, []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	act, err := UninstallSkill(path)
	if err != nil || act != ActionRemoved {
		t.Fatalf("UninstallSkill = %q, %v", act, err)
	}
	for _, gone := range []string{path, ReferencePath(path), filepath.Dir(ReferencePath(path))} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Errorf("%s should be gone", gone)
		}
	}
	if _, err := os.Stat(other); err != nil {
		t.Error("a file sonar did not write must survive")
	}
}

func TestUninstallSkillLeavesAnUnmanagedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "SKILL.md")
	if err := os.WriteFile(path, []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	act, err := UninstallSkill(path)
	if err == nil {
		t.Fatal("expected an error refusing to remove an unmanaged file")
	}
	if act != ActionSkipped {
		t.Errorf("action = %q, want %q", act, ActionSkipped)
	}
	if _, err := os.Stat(path); err != nil {
		t.Error("unmanaged file must survive uninstall")
	}
}

func TestUninstallSkillOnMissingFile(t *testing.T) {
	act, err := UninstallSkill(filepath.Join(t.TempDir(), "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if act != ActionAbsent {
		t.Errorf("action = %q, want %q", act, ActionAbsent)
	}
}
