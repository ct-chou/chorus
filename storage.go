package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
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
	Title      string            `json:"title,omitempty"`
	Question   string            `json:"question"`
	Mode       string            `json:"mode"`
	Host       string            `json:"host"`
	Workspace  string            `json:"workspace"`
	Timeout    int               `json:"timeout_seconds"`
	Results    map[string]Result `json:"results"`
	Dir        string            `json:"-"`
}

const maxTitleRunes = 200

func normalizeTitle(raw string) (string, error) {
	title := strings.Join(strings.Fields(raw), " ")
	if len([]rune(title)) > maxTitleRunes {
		return "", fmt.Errorf("title must be %d characters or fewer", maxTitleRunes)
	}
	return title, nil
}

func (r *Run) displayTitle() string {
	if t := strings.Join(strings.Fields(r.Title), " "); t != "" {
		return t
	}
	return r.Question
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
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return replaceJSON(path, v)
}

// saveInRun saves a file in a question's folder without ever creating the
// folder, so work that finishes after a delete cannot bring it back.
func saveInRun(dir, name string, v any) error {
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return errRunNotFound
	}
	err := replaceJSON(filepath.Join(dir, name), v)
	if errors.Is(err, fs.ErrNotExist) {
		return errRunNotFound
	}
	return err
}

// replaceJSON atomically replaces path, whose folder must exist.
func replaceJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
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
func saveRun(r *Run) error { return saveInRun(r.Dir, "run.json", r) }

// renameRun updates a saved question's custom title in run.json without altering
// its original prompt. Passing an empty or whitespace-only title clears it.
func renameRun(dir, rawTitle string) (string, error) {
	title, err := normalizeTitle(rawTitle)
	if err != nil {
		return "", err
	}
	r, err := loadRun(dir)
	if err != nil {
		return "", err
	}
	r.Title = title
	if err := saveRun(r); err != nil {
		return "", err
	}
	return title, nil
}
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
		// Hidden folders include questions part-way through deletion.
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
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

var (
	errRunNotFound = errors.New("This question no longer exists.")
	errRunBusy     = errors.New("Answers are still arriving for this question. Cancel them first, or wait until they finish.")
	errRunLocked   = errors.New("Couldn't delete this question. Close any open files from it and try again.")
)

const deletingPrefix = ".deleting-"

// removeAll is replaced in tests to simulate a briefly locked file.
var removeAll = os.RemoveAll

// runDirIn returns the folder of saved question id directly inside base. It
// rejects anything that could name a path elsewhere or a hidden folder.
func runDirIn(base, id string) (string, error) {
	invalid := fmt.Errorf("invalid discussion ID")
	if id == "" || strings.HasPrefix(id, ".") || strings.ContainsAny(id, `/\:`) || filepath.IsAbs(id) {
		return "", invalid
	}
	dir := filepath.Join(base, id)
	rel, err := filepath.Rel(base, dir)
	if err != nil || rel != id {
		return "", invalid
	}
	return dir, nil
}

// deleteRun permanently removes a saved question. It first renames the folder
// to a hidden name in one step, so a locked file leaves the question intact
// rather than half-deleted, and the question leaves history immediately.
func deleteRun(base, id string) error {
	hidden, workspace, err := hideRun(base, id)
	if err != nil {
		return err
	}
	purgeHidden(hidden, workspace)
	return nil
}

// hideRun renames a question's folder to a hidden name in one step. It returns
// the hidden path and the question's own temp workspace ("" if none). After
// it succeeds the question is out of history and nothing can write to it.
func hideRun(base, id string) (hidden, workspace string, err error) {
	dir, err := runDirIn(base, id)
	if err != nil {
		return "", "", err
	}
	st, err := os.Lstat(dir)
	if os.IsNotExist(err) || (err == nil && !st.IsDir()) {
		return "", "", errRunNotFound
	}
	if err != nil {
		return "", "", err
	}
	workspace = tempWorkspaceOf(dir)
	hidden = filepath.Join(base, deletingPrefix+id)
	_ = os.RemoveAll(hidden) // a leftover from an earlier attempt
	if err := os.Rename(dir, hidden); err != nil {
		if _, serr := os.Lstat(dir); os.IsNotExist(serr) {
			return "", "", errRunNotFound // deleted meanwhile
		}
		return "", "", errRunLocked
	}
	return hidden, workspace, nil
}

// purgeHidden removes a hidden question and its temp workspace. Antivirus or
// indexing can hold a file briefly on Windows, so removal is retried; anything
// still left stays hidden from history and is retried by cleanupDeleted.
func purgeHidden(hidden, workspace string) {
	if workspace != "" {
		_ = os.RemoveAll(workspace)
	}
	for attempt := 0; attempt < 5; attempt++ {
		if removeAll(hidden) == nil {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// tempWorkspaceOf returns the temp working folder Chorus created for the
// general question saved in dir, read leniently so damaged questions lose
// theirs too. It never returns a project folder.
func tempWorkspaceOf(dir string) string {
	var meta struct {
		Mode      string `json:"mode"`
		Workspace string `json:"workspace"`
	}
	if r, err := loadRun(dir); err == nil {
		meta.Mode, meta.Workspace = r.Mode, r.Workspace
	} else if b, err := os.ReadFile(filepath.Join(dir, "run.json")); err == nil {
		_ = json.Unmarshal(b, &meta)
	}
	if meta.Mode != "general" || !ownTempWorkspace(meta.Workspace) {
		return ""
	}
	return meta.Workspace
}

// ownTempWorkspace reports whether path is a general question's working folder
// that Chorus created directly inside the system temp folder.
func ownTempWorkspace(path string) bool {
	if path == "" || !strings.HasPrefix(filepath.Base(path), "chorus-general-") {
		return false
	}
	parent, temp := filepath.Dir(filepath.Clean(path)), filepath.Clean(os.TempDir())
	if parent == temp {
		return true
	}
	p, err1 := filepath.EvalSymlinks(parent)
	t, err2 := filepath.EvalSymlinks(temp)
	return err1 == nil && err2 == nil && p == t
}

// cleanupDeleted removes questions whose deletion was interrupted.
func cleanupDeleted(base string) {
	entries, err := os.ReadDir(base)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), deletingPrefix) {
			dir := filepath.Join(base, e.Name())
			if ws := tempWorkspaceOf(dir); ws != "" {
				_ = os.RemoveAll(ws)
			}
			_ = removeAll(dir)
		}
	}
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
