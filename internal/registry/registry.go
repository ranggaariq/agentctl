package registry

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

type SkillEntry struct {
	SourceType string   `json:"sourceType"`
	Source     string   `json:"source"`
	RepoDir    string   `json:"repoDir"`
	Commit     string   `json:"commit,omitempty"`
	IncludeAll bool     `json:"includeAll"`
	Skills     []string `json:"skills"`
	UpdatedAt  string   `json:"updatedAt"`
}

type PluginEntry struct {
	Name        string   `json:"name"`
	SourceType  string   `json:"sourceType"`
	Source      string   `json:"source"`
	GitHubRepo  string   `json:"ghRepo,omitempty"`
	RepoDir     string   `json:"repoDir"`
	Commit      string   `json:"commit,omitempty"`
	Marketplace string   `json:"marketplace,omitempty"`
	Plugins     []string `json:"plugins"`
	UpdatedAt   string   `json:"updatedAt"`
}

type MCPEntry struct {
	Name      string   `json:"name"`
	Mode      string   `json:"mode"` // stdio | http
	Command   string   `json:"command"`
	Args      []string `json:"args"`
	URL       string   `json:"url,omitempty"`
	Origin    string   `json:"origin,omitempty"`
	RepoDir   string   `json:"repoDir,omitempty"`
	Target    string   `json:"target"`
	ExtraArgs []string `json:"extraArgs,omitempty"`
	Envs      []string `json:"envs,omitempty"`
	Agents    []string `json:"agents"`
	UpdatedAt string   `json:"updatedAt"`
}

type Registry struct {
	Version int                    `json:"version"`
	Skills  map[string]SkillEntry  `json:"skills"`
	Plugins map[string]PluginEntry `json:"plugins"`
	MCPs    map[string]MCPEntry    `json:"mcps"`
}

func New() *Registry {
	return &Registry{
		Version: 1,
		Skills:  make(map[string]SkillEntry),
		Plugins: make(map[string]PluginEntry),
		MCPs:    make(map[string]MCPEntry),
	}
}

func Load(path string) (*Registry, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return New(), nil
		}
		return nil, fmt.Errorf("read registry %s: %w", path, err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return New(), nil
	}
	reg := New()
	if err := json.Unmarshal(data, reg); err != nil {
		return nil, fmt.Errorf("parse registry %s: %w", path, err)
	}
	if reg.Skills == nil {
		reg.Skills = make(map[string]SkillEntry)
	}
	if reg.Plugins == nil {
		reg.Plugins = make(map[string]PluginEntry)
	}
	if reg.MCPs == nil {
		reg.MCPs = make(map[string]MCPEntry)
	}
	return reg, nil
}

// Save writes the registry atomically using a temporary file in the same directory.
func Save(path string, reg *Registry) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("mkdir registry dir: %w", err)
	}
	data, err := json.MarshalIndent(reg, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal registry: %w", err)
	}
	data = append(data, '\n')
	return WriteFileAtomic(path, data, 0o644)
}

// WriteFileAtomic writes data to a temp file in the target directory and renames it in place.
// If the destination already exists, its file permissions are preserved.
func WriteFileAtomic(path string, data []byte, defaultMode fs.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	mode := defaultMode
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
	}

	tmp, err := os.CreateTemp(dir, ".agentctl-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func normQuery(s string) string {
	s = strings.TrimSpace(strings.TrimRight(s, "/"))
	s = strings.TrimSuffix(s, ".git")
	return strings.ToLower(s)
}

func (r *Registry) FindSkillKey(query string) string {
	if _, ok := r.Skills[query]; ok {
		return query
	}
	nq := normQuery(query)
	for k, v := range r.Skills {
		if strings.ToLower(k) == nq {
			return k
		}
		src := normQuery(v.Source)
		if src != "" && (src == nq || strings.HasSuffix(src, "/"+nq)) {
			return k
		}
		if slices.Contains(v.Skills, query) {
			return k
		}
	}
	return ""
}

func (r *Registry) FindPluginKey(query string) string {
	if _, ok := r.Plugins[query]; ok {
		return query
	}
	nq := normQuery(query)
	for k, v := range r.Plugins {
		if strings.ToLower(k) == nq || strings.ToLower(v.Name) == nq {
			return k
		}
		src := normQuery(v.Source)
		if src != "" && (src == nq || strings.HasSuffix(src, "/"+nq)) {
			return k
		}
		if slices.Contains(v.Plugins, query) {
			return k
		}
	}
	return ""
}

func (r *Registry) FindMCPKey(query string) string {
	if _, ok := r.MCPs[query]; ok {
		return query
	}
	nq := normQuery(query)
	for k, v := range r.MCPs {
		if strings.ToLower(k) == nq || strings.ToLower(v.Name) == nq {
			return k
		}
		src := normQuery(v.Target)
		if src != "" && (src == nq || strings.HasSuffix(src, "/"+nq)) {
			return k
		}
	}
	return ""
}

// Git URL helpers.
var (
	reGitHost     = regexp.MustCompile(`^https?://(github\.com|gitlab\.com|bitbucket\.org|codeberg\.org)/[^/]+/[^/]+`)
	reGitSSH      = regexp.MustCompile(`^git@[^:]+:[^/]+/.+`)
	reGHShort     = regexp.MustCompile(`^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$`)
	reGHCanonical = regexp.MustCompile(`^https?://github\.com/([^/]+)/([^/]+)/?$`)
	reSlugTail    = regexp.MustCompile(`[:/]([^/:]+)/([^/:]+)$`)
	reNonSlug     = regexp.MustCompile(`[^A-Za-z0-9._-]+`)
)

func IsGitURL(s string) bool {
	return reGitHost.MatchString(s) || reGitSSH.MatchString(s) || strings.HasSuffix(s, ".git")
}

func IsGitHubShorthand(s string) bool {
	if !reGHShort.MatchString(s) {
		return false
	}
	if st, err := os.Stat(s); err == nil && st.IsDir() {
		return false
	}
	return true
}

func NormalizeGitURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if IsGitHubShorthand(raw) {
		return "https://github.com/" + raw + ".git"
	}
	if m := reGHCanonical.FindStringSubmatch(raw); len(m) == 3 {
		repo := strings.TrimSuffix(m[2], ".git")
		return fmt.Sprintf("https://github.com/%s/%s.git", m[1], repo)
	}
	return strings.TrimRight(raw, "/")
}

func GitHubRepoFromURL(raw string) string {
	u := NormalizeGitURL(raw)
	if m := reGHCanonical.FindStringSubmatch(u); len(m) == 3 {
		return m[1] + "/" + strings.TrimSuffix(m[2], ".git")
	}
	return ""
}

func RepoSlug(rawURL string) string {
	u := strings.TrimSpace(strings.TrimRight(rawURL, "/"))
	u = strings.TrimSuffix(u, ".git")
	if m := reSlugTail.FindStringSubmatch(u); len(m) == 3 {
		return strings.ToLower(m[1] + "--" + m[2])
	}
	return strings.ToLower(strings.Trim(reNonSlug.ReplaceAllString(u, "-"), "-"))
}

// Git subprocess wrappers.
func GitClone(url, dest string) error {
	cmd := exec.Command("git", "clone", "--quiet", url, dest)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("git clone %s: %w (%s)", url, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func GitPull(repoDir string) error {
	cmd := exec.Command("git", "-C", repoDir, "pull", "--ff-only", "--quiet")
	if out, err := cmd.CombinedOutput(); err != nil {
		cmd2 := exec.Command("git", "-C", repoDir, "pull", "--quiet")
		if out2, err2 := cmd2.CombinedOutput(); err2 != nil {
			return fmt.Errorf("git pull in %s: %w (%s / %s)", repoDir, err2, strings.TrimSpace(string(out)), strings.TrimSpace(string(out2)))
		}
	}
	return nil
}

func GitHead(repoDir string) (string, error) {
	out, err := exec.Command("git", "-C", repoDir, "rev-parse", "HEAD").Output()
	if err != nil {
		return "", fmt.Errorf("git rev-parse HEAD: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

func GitFetchUpstream(repoDir string) (localHead, upstreamHead string, err error) {
	if out, err := exec.Command("git", "-C", repoDir, "fetch", "--quiet").CombinedOutput(); err != nil {
		return "", "", fmt.Errorf("git fetch: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	localHead, err = GitHead(repoDir)
	if err != nil {
		return "", "", err
	}
	out, err := exec.Command("git", "-C", repoDir, "rev-parse", "@{u}").Output()
	if err != nil {
		out, err = exec.Command("git", "-C", repoDir, "rev-parse", "FETCH_HEAD").Output()
		if err != nil {
			return "", "", fmt.Errorf("resolve upstream commit: %w", err)
		}
	}
	return localHead, strings.TrimSpace(string(out)), nil
}
