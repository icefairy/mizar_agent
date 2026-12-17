package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIsHomeLikeDir(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip("no home dir")
	}
	if !isHomeLikeDir(home) {
		t.Errorf("isHomeLikeDir(%q) = false, want true", home)
	}
	if isHomeLikeDir(filepath.Join(home, "some-project")) {
		t.Errorf("subdir of home must not be home-like")
	}
	if isHomeLikeDir("") {
		t.Errorf("empty dir must not be home-like")
	}
}

func TestProjectSkillNameHomeDir(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip("no home dir")
	}
	br := NewBackgroundReview(BackgroundReviewConfig{WorkDir: home, SkillsDir: t.TempDir()})
	if got := br.projectSkillName(); got != "" {
		t.Errorf("home WorkDir should yield no project skill, got %q", got)
	}
	br2 := NewBackgroundReview(BackgroundReviewConfig{WorkDir: filepath.Join(home, "myproj"), SkillsDir: t.TempDir()})
	if got := br2.projectSkillName(); got != "project-myproj" {
		t.Errorf("project WorkDir skill = %q, want project-myproj", got)
	}
}
