package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Enabled []string `json:"enabled"`
	Host    string   `json:"host"`
}
type Result struct {
	Agent  string `json:"agent"`
	Code   int    `json:"exit_code"`
	State  string `json:"state"`
	Bytes  int64  `json:"bytes"`
	Errors bool   `json:"diagnostics"`
}
type Run struct {
	Assistants []string          `json:"assistants,omitempty"`
	ID         string            `json:"id"`
	Created    time.Time         `json:"created"`
	Question   string            `json:"question"`
	Mode       string            `json:"mode"`
	Host       string            `json:"host"`
	Workspace  string            `json:"workspace"`
	Timeout    int               `json:"timeout_seconds"`
	Results    map[string]Result `json:"results"`
	Dir        string            `json:"-"`
}

func baseDir() string {
	if s := os.Getenv("CHORUS_DIR"); s != "" {
		return s
	}
	if s := os.Getenv("MULTI_CONSULT_DIR"); s != "" {
		return s
	}
	home, _ := os.UserHomeDir()
	// Continue discovering the existing Bash script's runs on this machine.
	old := filepath.Join(home, ".cache", "multi-consult")
	if st, err := os.Stat(old); err == nil && st.IsDir() {
		return old
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return filepath.Join(home, ".chorus", "runs")
	}
	return filepath.Join(cache, "chorus", "runs")
}
func configFile() string {
	d := os.Getenv("CHORUS_CONFIG_DIR")
	if d == "" {
		d, _ = os.UserConfigDir()
		d = filepath.Join(d, "chorus")
	}
	return filepath.Join(d, "config.json")
}

// Only a first run or a legacy host-only preference implies all assistants.
func readConfig() (Config, error) {
	b, err := os.ReadFile(configFile())
	if os.IsNotExist(err) {
		return Config{Host: "agy", Enabled: names}, nil
	}
	invalid := fmt.Errorf("cannot read valid assistant settings at %s. Run chorus setup to choose assistants again", configFile())
	if err != nil {
		return Config{}, invalid
	}
	var fields map[string]json.RawMessage
	var c Config
	if json.Unmarshal(b, &fields) != nil || json.Unmarshal(b, &c) != nil {
		return Config{}, invalid
	}
	if _, ok := fields["enabled"]; !ok {
		if len(fields) != 1 || fields["host"] == nil || !validAgent(c.Host) {
			return Config{}, invalid
		}
		c.Enabled = names
	}
	if len(c.Enabled) == 0 || len(selected(c.Enabled)) != len(c.Enabled) {
		return Config{}, invalid
	}
	if !slices.Contains(c.Enabled, c.Host) {
		c.Host = c.Enabled[0]
	}
	return c, nil
}

// A saved discussion can only go to original recipients still enabled today.
func (r *Run) eligible(enabled []string) []string {
	var allowed []string
	for _, n := range selected(r.Assistants) {
		if slices.Contains(enabled, n) {
			allowed = append(allowed, n)
		}
	}
	return allowed
}

func write(path, text string) error { return os.WriteFile(path, []byte(text), 0600) }
func saveJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".chorus-save-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err = f.Write(append(b, '\n')); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
func saveRun(r *Run) error { return saveJSON(filepath.Join(r.Dir, "run.json"), r) }
func size(path string) int64 {
	st, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return st.Size()
}
func read(path string) string { b, _ := os.ReadFile(path); return string(b) }
func loadRun(dir string) (*Run, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	r := &Run{Dir: abs, Results: map[string]Result{}}
	metadata := filepath.Join(abs, "run.json")
	b, err := os.ReadFile(metadata)
	if err == nil {
		if err = json.Unmarshal(b, r); err != nil {
			return nil, fmt.Errorf("cannot read saved discussion: %w", err)
		}
		if r.Mode != "general" && r.Mode != "project" {
			return nil, fmt.Errorf("invalid mode in saved discussion")
		}
		if len(r.Assistants) == 0 || len(selected(r.Assistants)) != len(r.Assistants) {
			return nil, fmt.Errorf("cannot verify original assistants in %s. Restore the saved assistant list before retrying or resuming", metadata)
		}
		if r.Results == nil {
			r.Results = map[string]Result{}
		}
		return r, nil
	}
	if !os.IsNotExist(err) {
		return nil, err
	}
	// Only Bash runs have a replay script. Never execute it or assume that
	// a missing metadata file authorizes sending a question to every assistant.
	if st, e := os.Lstat(filepath.Join(abs, "resume.sh")); e != nil || !st.Mode().IsRegular() {
		return nil, fmt.Errorf("missing discussion metadata in %s", abs)
	}
	b, err = os.ReadFile(filepath.Join(abs, "query.txt"))
	if err != nil {
		return nil, fmt.Errorf("not a saved Chorus discussion: %s", abs)
	}
	r.ID = filepath.Base(abs)
	r.Question = strings.TrimSpace(string(b))
	r.Host = "agy"
	r.Mode = strings.TrimSpace(read(filepath.Join(abs, "mode.txt")))
	if r.Mode != "general" && r.Mode != "project" {
		r.Mode = "general"
	}
	r.Workspace = strings.TrimSpace(read(filepath.Join(abs, "workspace.txt")))
	st, _ := os.Stat(abs)
	r.Created = st.ModTime()
	for _, n := range names {
		code, err := strconv.Atoi(strings.TrimSpace(read(filepath.Join(abs, n+".status"))))
		if err != nil || code < 0 || code > 255 {
			continue
		}
		r.Assistants = append(r.Assistants, n)
		r.Results[n] = resultFor(abs, n, code)
	}
	if len(r.Assistants) == 0 {
		return nil, fmt.Errorf("cannot verify original assistants in %s", abs)
	}
	return r, nil
}
func listRuns(base string) ([]*Run, error) {
	entries, err := os.ReadDir(base)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var runs []*Run
	for _, e := range entries {
		if e.IsDir() {
			dir := filepath.Join(base, e.Name())
			r, err := loadRun(dir)
			if err != nil {
				// Keep damaged entries in date order so "latest" cannot silently
				// select an older question. Explicit IDs still work for healthy runs.
				_, qerr := os.Lstat(filepath.Join(dir, "query.txt"))
				_, merr := os.Lstat(filepath.Join(dir, "run.json"))
				if os.IsNotExist(qerr) && os.IsNotExist(merr) {
					continue
				}
				info, err := e.Info()
				if err != nil {
					return nil, err
				}
				r = &Run{Dir: dir, ID: e.Name(), Created: info.ModTime(), Question: "[Unavailable — check saved discussion files]"}
			}
			runs = append(runs, r)
		}
	}
	sort.Slice(runs, func(i, j int) bool { return runs[i].Created.After(runs[j].Created) })
	return runs, nil
}
func findRun(base, id string) (*Run, error) {
	if id != "" && id != "latest" {
		if filepath.IsAbs(id) || strings.ContainsAny(id, "/\\") {
			return loadRun(id)
		}
		return loadRun(filepath.Join(base, id))
	}
	runs, err := listRuns(base)
	if err != nil {
		return nil, err
	}
	if len(runs) == 0 {
		return nil, fmt.Errorf("no saved discussions yet")
	}
	return loadRun(runs[0].Dir)
}
func workspace(r *Run) error {
	if r.Mode == "project" {
		st, err := os.Stat(r.Workspace)
		if err != nil || !st.IsDir() {
			return fmt.Errorf("project folder no longer exists: %s", r.Workspace)
		}
		return nil
	}
	// A neutral workspace lives outside any user-selected repository/base folder.
	if r.Workspace != "" {
		if st, err := os.Stat(r.Workspace); err == nil && st.IsDir() {
			return nil
		}
	}
	d, err := os.MkdirTemp("", "chorus-general-")
	if err != nil {
		return err
	}
	r.Workspace = d
	return nil
}

// Normalize known assistants without expanding an empty selection.
func selected(list []string) []string {
	var result []string
	for _, n := range names {
		if slices.Contains(list, n) {
			result = append(result, n)
		}
	}
	return result
}
