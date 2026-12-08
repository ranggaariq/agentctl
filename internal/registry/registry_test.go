package registry

import (
	"path/filepath"
	"testing"
)

func TestGitURLHelpers(t *testing.T) {
	cases := []struct {
		in   string
		norm string
		slug string
		gh   string
	}{
		{
			in:   "https://github.com/mattpocock/skills",
			norm: "https://github.com/mattpocock/skills.git",
			slug: "mattpocock--skills",
			gh:   "mattpocock/skills",
		},
		{
			in:   "mattpocock/skills",
			norm: "https://github.com/mattpocock/skills.git",
			slug: "mattpocock--skills",
			gh:   "mattpocock/skills",
		},
		{
			in:   "git@github.com:JuliusBrussee/caveman.git",
			norm: "git@github.com:JuliusBrussee/caveman.git",
			slug: "juliusbrussee--caveman",
			gh:   "",
		},
	}

	for _, tc := range cases {
		if got := NormalizeGitURL(tc.in); got != tc.norm {
			t.Errorf("NormalizeGitURL(%q) = %q, want %q", tc.in, got, tc.norm)
		}
		if got := RepoSlug(tc.norm); got != tc.slug {
			t.Errorf("RepoSlug(%q) = %q, want %q", tc.norm, got, tc.slug)
		}
		if got := GitHubRepoFromURL(tc.in); got != tc.gh {
			t.Errorf("GitHubRepoFromURL(%q) = %q, want %q", tc.in, got, tc.gh)
		}
	}
}

func TestRegistryPersistenceAndLookup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "registry.json")

	reg, err := Load(path)
	if err != nil {
		t.Fatalf("Load missing file: %v", err)
	}
	reg.Skills["mattpocock--skills"] = SkillEntry{
		SourceType: "git",
		Source:     "https://github.com/mattpocock/skills.git",
		Skills:     []string{"tdd", "grill-me"},
	}

	if err := Save(path, reg); err != nil {
		t.Fatalf("Save: %v", err)
	}

	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load saved file: %v", err)
	}

	for _, q := range []string{
		"mattpocock--skills",
		"mattpocock/skills",
		"https://github.com/mattpocock/skills",
		"tdd",
	} {
		if got := loaded.FindSkillKey(q); got != "mattpocock--skills" {
			t.Errorf("FindSkillKey(%q) = %q, want mattpocock--skills", q, got)
		}
	}
}
