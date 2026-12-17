package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func newTestWebServer(t *testing.T) (*webServer, *httptest.Server, string) {
	t.Helper()
	base := filepath.Join(t.TempDir(), "runs")
	cwd := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	ws, err := newWebServer(ctx, base, cwd, 10, 0)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	ts := httptest.NewServer(ws.handler())
	t.Cleanup(func() {
		cancel()
		ts.Close()
		ws.wg.Wait()
	})
	return ws, ts, base
}

func apiReq(t *testing.T, ts *httptest.Server, token, method, path string, body any) *http.Response {
	t.Helper()
	var r *bytes.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r = bytes.NewReader(b)
	} else {
		r = bytes.NewReader(nil)
	}
	req, err := http.NewRequest(method, ts.URL+path, r)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("X-Chorus-Token", token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func waitJobDone(t *testing.T, ts *httptest.Server, token, id string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		resp := apiReq(t, ts, token, "GET", "/api/runs/"+id, nil)
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			resp.Body.Close()
			t.Fatal(err)
		}
		resp.Body.Close()
		job, _ := out["job"].(map[string]any)
		if job == nil || job["active"] == false {
			return out
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for job on run %s", id)
	return nil
}

func TestParseUICommand(t *testing.T) {
	helpers(t)
	o, err := parse([]string{"ui", "--port", "8787", "--no-open"})
	if err != nil {
		t.Fatal(err)
	}
	if o.Command != "ui" || o.Port != 8787 || !o.NoOpen {
		t.Fatalf("unexpected options: %+v", o)
	}
	if _, err := parse([]string{"ui", "--port", "99999"}); err == nil {
		t.Fatal("expected invalid port error")
	}
	if _, err := parse([]string{"ui", "extra"}); err == nil {
		t.Fatal("expected positional argument error for ui")
	}
	if o.Bare {
		t.Fatal("explicit chorus ui is not a bare launch")
	}
}

func TestBareLaunchOpensUI(t *testing.T) {
	helpers(t)
	old := stdinInteractive
	t.Cleanup(func() { stdinInteractive = old })
	stdinInteractive = func() bool { return true }
	for _, args := range [][]string{{}, {"--port", "0", "--no-open"}} {
		o, err := parse(args)
		if err != nil || o.Command != "ui" || !o.Bare {
			t.Fatalf("%v: %+v %v", args, o, err)
		}
	}
	// A broken settings file must not stop the UI from opening.
	if err := os.MkdirAll(filepath.Dir(configFile()), 0700); err != nil {
		t.Fatal(err)
	}
	if err := write(configFile(), "{broken"); err != nil {
		t.Fatal(err)
	}
	if o, err := parse(nil); err != nil || o.Command != "ui" {
		t.Fatalf("corrupt config blocked UI: %+v %v", o, err)
	}
	os.Remove(configFile())
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"ask"}, "ask"},
		{[]string{"a question"}, "ask"},
		{[]string{"-"}, "ask"},
		{[]string{"--no-interactive"}, "ask"},
	} {
		o, err := parse(tc.args)
		if err != nil || o.Command != tc.want || o.Bare {
			t.Fatalf("%v: %+v %v", tc.args, o, err)
		}
	}
	stdinInteractive = func() bool { return false } // piped stdin
	if o, err := parse(nil); err != nil || o.Command != "ask" || o.Bare {
		t.Fatalf("piped: %+v %v", o, err)
	}
}

// A double-clicked program gets a console (Windows) or terminal as stdin; a
// script gets a pipe. os.DevNull is a character device on every OS.
func TestStdinInteractiveDefault(t *testing.T) {
	old := os.Stdin
	t.Cleanup(func() { os.Stdin = old })
	devnull, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer devnull.Close()
	os.Stdin = devnull
	if !stdinInteractive() {
		t.Fatal("character device stdin should count as interactive")
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	os.Stdin = r
	if stdinInteractive() {
		t.Fatal("piped stdin must not open the UI")
	}
}

func TestWebSecurityAndAuth(t *testing.T) {
	helpers(t)
	ws, ts, _ := newTestWebServer(t)

	// Unauthenticated root returns 403.
	resp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("GET / without token: got %d, want 403", resp.StatusCode)
	}

	// Token bootstrap sets cookie and redirects to /, then serves UI.
	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err = client.Get(ts.URL + "/?token=" + ws.token)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("GET /?token=valid: got %d, want 303", resp.StatusCode)
	}
	var cookie *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == "chorus_token_0" { // test server port
			cookie = c
		}
	}
	if cookie == nil || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("expected strict HttpOnly chorus_token_0 cookie, got %+v", cookie)
	}

	req, _ := http.NewRequest("GET", ts.URL+"/", nil)
	req.AddCookie(cookie)
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var page bytes.Buffer
	_, _ = page.ReadFrom(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(page.String(), ws.token) {
		t.Fatalf("GET / with cookie failed: status=%d", resp.StatusCode)
	}

	// Missing API token rejected.
	resp = apiReq(t, ts, "", "GET", "/api/state", nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("GET /api/state without token: got %d, want 401", resp.StatusCode)
	}

	// Cross-origin header rejected.
	req, _ = http.NewRequest("GET", ts.URL+"/api/state", nil)
	req.Header.Set("X-Chorus-Token", ws.token)
	req.Header.Set("Origin", "https://evil.example")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin request: got %d, want 403", resp.StatusCode)
	}

	// Bad Host header rejected (DNS rebinding guard).
	rec := httptest.NewRecorder()
	hostReq := httptest.NewRequest("GET", "http://evil.example/api/state", nil)
	hostReq.Host = "evil.example:8080"
	hostReq.Header.Set("X-Chorus-Token", ws.token)
	ws.handler().ServeHTTP(rec, hostReq)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("evil Host header: got %d, want 403", rec.Code)
	}

	// Remapped SSH local port (e.g. ssh -L 9000:127.0.0.1:8787) works when Origin matches Host,
	// while a different localhost port Origin is still blocked.
	rec = httptest.NewRecorder()
	fwdReq := httptest.NewRequest("GET", "http://localhost:9000/api/state", nil)
	fwdReq.Host = "localhost:9000"
	fwdReq.Header.Set("Origin", "http://localhost:9000")
	fwdReq.Header.Set("X-Chorus-Token", ws.token)
	ws.handler().ServeHTTP(rec, fwdReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("forwarded loopback port: got %d, want 200", rec.Code)
	}
	rec = httptest.NewRecorder()
	otherPortReq := httptest.NewRequest("GET", "http://localhost:9000/api/state", nil)
	otherPortReq.Host = "localhost:9000"
	otherPortReq.Header.Set("Origin", "http://localhost:3000")
	otherPortReq.Header.Set("X-Chorus-Token", ws.token)
	ws.handler().ServeHTTP(rec, otherPortReq)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("different localhost port Origin: got %d, want 403", rec.Code)
	}

	// Path traversal run ID rejected.
	resp = apiReq(t, ts, ws.token, "GET", "/api/runs/..%2Fetc", nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("traversal run ID: got %d, want 400", resp.StatusCode)
	}
}

func TestWebAskDiscussAndConfig(t *testing.T) {
	helpers(t)
	ws, ts, _ := newTestWebServer(t)

	// Reject empty config.
	resp := apiReq(t, ts, ws.token, "POST", "/api/config", map[string]any{"enabled": []string{}, "host": "agy"})
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty config: got %d, want 400", resp.StatusCode)
	}

	// Enable claude and agy, host agy.
	resp = apiReq(t, ts, ws.token, "POST", "/api/config", map[string]any{"enabled": []string{"claude", "agy"}, "host": "agy"})
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save config: got %d, want 200", resp.StatusCode)
	}

	// Health check returns all three assistants.
	resp = apiReq(t, ts, ws.token, "GET", "/api/health", nil)
	var healthOut struct {
		Health []Health `json:"health"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&healthOut)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(healthOut.Health) != 3 {
		t.Fatalf("unexpected health response: %d %+v", resp.StatusCode, healthOut)
	}

	// Ask question.
	resp = apiReq(t, ts, ws.token, "POST", "/api/ask", map[string]any{
		"question": "How should I learn Go?",
		"mode":     "general",
		"host":     "agy",
	})
	var askOut struct {
		ID string `json:"id"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&askOut)
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted || askOut.ID == "" {
		t.Fatalf("ask failed: %d %+v", resp.StatusCode, askOut)
	}

	detail := waitJobDone(t, ts, ws.token, askOut.ID)
	answers, _ := detail["answers"].(map[string]any)
	if !strings.Contains(answers["claude"].(string), "Answer from claude") ||
		!strings.Contains(answers["agy"].(string), "Answer from agy") {
		t.Fatalf("missing expected answers: %+v", answers)
	}
	if _, hasCodex := answers["codex"]; hasCodex {
		t.Fatalf("disabled assistant codex should not be in answers: %+v", answers)
	}

	// Reject discussing with a non-participant host.
	resp = apiReq(t, ts, ws.token, "POST", "/api/runs/"+askOut.ID+"/discuss", map[string]any{
		"host":       "codex",
		"synthesize": true,
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("ineligible host should fail: got %d", resp.StatusCode)
	}

	// Synthesize answers with agy.
	resp = apiReq(t, ts, ws.token, "POST", "/api/runs/"+askOut.ID+"/discuss", map[string]any{
		"host":       "agy",
		"synthesize": true,
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("synthesize failed: got %d", resp.StatusCode)
	}
	detail = waitJobDone(t, ts, ws.token, askOut.ID)
	turns, _ := detail["discussion"].([]any)
	if len(turns) != 1 {
		t.Fatalf("expected 1 synthesis turn, got %d", len(turns))
	}

	// Ask follow-up question.
	resp = apiReq(t, ts, ws.token, "POST", "/api/runs/"+askOut.ID+"/discuss", map[string]any{
		"host":   "claude",
		"prompt": "Which point is most important?",
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("follow-up failed: got %d", resp.StatusCode)
	}
	detail = waitJobDone(t, ts, ws.token, askOut.ID)
	turns, _ = detail["discussion"].([]any)
	if len(turns) != 3 {
		t.Fatalf("expected 3 turns (synthesis + user + host), got %d", len(turns))
	}
}

func TestWebRetryOnlyEligibleFailedAndBlocksCorruptHistory(t *testing.T) {
	capture := helpers(t)
	ws, ts, base := newTestWebServer(t)

	// Fail codex on initial ask.
	t.Setenv("CHORUS_TEST_FAIL", "codex")
	resp := apiReq(t, ts, ws.token, "POST", "/api/ask", map[string]any{
		"question": "Retry check",
		"mode":     "general",
		"host":     "agy",
	})
	var askOut struct {
		ID string `json:"id"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&askOut)
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("ask failed: %d", resp.StatusCode)
	}
	waitJobDone(t, ts, ws.token, askOut.ID)

	// Clear failure and retry: only codex should be retried.
	t.Setenv("CHORUS_TEST_FAIL", "")
	_ = os.Remove(filepath.Join(capture, "claude.invoked"))
	_ = os.Remove(filepath.Join(capture, "agy.invoked"))
	_ = os.Remove(filepath.Join(capture, "codex.invoked"))

	resp = apiReq(t, ts, ws.token, "POST", "/api/runs/"+askOut.ID+"/retry", nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("retry failed: %d", resp.StatusCode)
	}
	detail := waitJobDone(t, ts, ws.token, askOut.ID)
	answers, _ := detail["answers"].(map[string]any)
	if !strings.Contains(answers["codex"].(string), "Answer from codex") {
		t.Fatalf("codex retry did not succeed: %+v", answers)
	}
	if _, err := os.Stat(filepath.Join(capture, "claude.invoked")); err == nil {
		t.Fatal("claude should not have been re-queried on retry")
	}
	if _, err := os.Stat(filepath.Join(capture, "agy.invoked")); err == nil {
		t.Fatal("agy should not have been re-queried on retry")
	}

	// Corrupt history must never dispatch on retry or discuss.
	corruptID := "20261214T000000.000000000Z-corrupt"
	corruptDir := filepath.Join(base, corruptID)
	if err := os.MkdirAll(corruptDir, 0700); err != nil {
		t.Fatal(err)
	}
	_ = write(filepath.Join(corruptDir, "query.txt"), "damaged question")
	_ = write(filepath.Join(corruptDir, "run.json"), "{corrupt")
	for _, n := range names {
		_ = os.Remove(filepath.Join(capture, n+".invoked"))
	}

	resp = apiReq(t, ts, ws.token, "POST", "/api/runs/"+corruptID+"/retry", nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("corrupt retry: got %d, want 400", resp.StatusCode)
	}
	resp = apiReq(t, ts, ws.token, "POST", "/api/runs/"+corruptID+"/discuss", map[string]any{"synthesize": true})
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("corrupt discuss: got %d, want 400", resp.StatusCode)
	}
	for _, n := range names {
		if _, err := os.Stat(filepath.Join(capture, n+".invoked")); err == nil {
			t.Fatalf("%s was dispatched for corrupt history", n)
		}
	}
}

func TestWebCancelRunningJob(t *testing.T) {
	helpers(t)
	ws, ts, _ := newTestWebServer(t)

	t.Setenv("CHORUS_TEST_SLEEP", "claude")
	resp := apiReq(t, ts, ws.token, "POST", "/api/config", map[string]any{"enabled": []string{"claude"}, "host": "claude"})
	resp.Body.Close()

	resp = apiReq(t, ts, ws.token, "POST", "/api/ask", map[string]any{
		"question": "Cancel me",
		"mode":     "general",
		"host":     "claude",
	})
	var askOut struct {
		ID string `json:"id"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&askOut)
	resp.Body.Close()

	time.Sleep(150 * time.Millisecond)
	resp = apiReq(t, ts, ws.token, "POST", "/api/runs/"+askOut.ID+"/cancel", nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("cancel failed: %d", resp.StatusCode)
	}
	detail := waitJobDone(t, ts, ws.token, askOut.ID)
	run, _ := detail["run"].(map[string]any)
	results, _ := run["results"].(map[string]any)
	claudeRes, _ := results["claude"].(map[string]any)
	if claudeRes["state"] != "Cancelled" {
		t.Fatalf("expected Cancelled state, got %+v", claudeRes)
	}
}

func TestWebQuit(t *testing.T) {
	ws, ts, _ := newTestWebServer(t)
	for _, tc := range []struct {
		token, method string
		want          int
	}{
		{"", "POST", http.StatusUnauthorized},
		{ws.token, "GET", http.StatusMethodNotAllowed},
		{ws.token, "POST", http.StatusOK},
		{ws.token, "POST", http.StatusOK}, // a second quit must not panic
	} {
		resp := apiReq(t, ts, tc.token, tc.method, "/api/quit", nil)
		resp.Body.Close()
		if resp.StatusCode != tc.want {
			t.Fatalf("%s with token %t: got %d, want %d", tc.method, tc.token != "", resp.StatusCode, tc.want)
		}
	}
	select {
	case <-ws.quit:
	default:
		t.Fatal("quit was not signalled")
	}
}

func TestServeUIQuitExits(t *testing.T) {
	helpers(t)
	pr, pw := io.Pipe()
	lines := make(chan string, 16)
	go func() {
		sc := bufio.NewScanner(pr)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	a := &App{output: pw}
	done := make(chan error, 1)
	go func() {
		done <- a.serveUI(context.Background(), Options{Port: 0, NoOpen: true, Base: t.TempDir(), Timeout: 3, Mode: "general", Host: "agy"})
		pw.Close()
	}()
	var url string
	for url == "" {
		select {
		case l := <-lines:
			if strings.Contains(l, "?token=") {
				url = strings.TrimSpace(l)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("UI address was never printed")
		}
	}
	base, token, _ := strings.Cut(url, "/?token=")
	req, _ := http.NewRequest("POST", base+"/api/quit", nil)
	req.Header.Set("X-Chorus-Token", token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("quit returned %d", resp.StatusCode)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serveUI did not return after quit")
	}
	var rest []string
	for l := range lines {
		rest = append(rest, l)
	}
	if !strings.Contains(strings.Join(rest, "\n"), "Chorus stopped.") {
		t.Fatalf("missing stop message: %q", rest)
	}
}

// newLoginTestServer is newTestWebServer with the server context's cancel
// exposed and a console that writes to one file the test can read.
func newLoginTestServer(t *testing.T) (*webServer, *httptest.Server, context.CancelFunc, string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	ws, err := newWebServer(ctx, filepath.Join(t.TempDir(), "runs"), t.TempDir(), 10, 0)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	consolePath := filepath.Join(t.TempDir(), "console")
	ws.console = func() (*os.File, *os.File, error) {
		in, err := os.Open(os.DevNull)
		if err != nil {
			return nil, nil, err
		}
		out, err := os.OpenFile(consolePath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			in.Close()
			return nil, nil, err
		}
		return in, out, nil
	}
	ts := httptest.NewServer(ws.handler())
	t.Cleanup(func() {
		cancel()
		ts.Close()
		ws.wg.Wait()
	})
	return ws, ts, cancel, consolePath
}

func loginState(t *testing.T, ts *httptest.Server, token string) (map[string]any, map[string]any) {
	t.Helper()
	resp := apiReq(t, ts, token, "GET", "/api/state", nil)
	defer resp.Body.Close()
	var out struct {
		Logins       map[string]any `json:"logins"`
		InstallLinks map[string]any `json:"installLinks"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out.Logins, out.InstallLinks
}

func waitLogin(t *testing.T, ts *httptest.Server, token, name string) string {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		logins, _ := loginState(t, ts, token)
		if st, _ := logins[name].(string); st != "" && st != "running" {
			return st
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("sign-in for %s never finished", name)
	return ""
}

func postStatus(t *testing.T, ts *httptest.Server, token, method, path string) (int, string) {
	t.Helper()
	resp := apiReq(t, ts, token, method, path, nil)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestWebLogin(t *testing.T) {
	capture := helpers(t)
	t.Setenv("CHORUS_TEST_EXPIRED", "claude")
	ws, ts, _, consolePath := newLoginTestServer(t)

	if code, _ := postStatus(t, ts, "", "POST", "/api/login/claude"); code != http.StatusUnauthorized {
		t.Fatalf("no token: %d", code)
	}
	if code, _ := postStatus(t, ts, ws.token, "GET", "/api/login/claude"); code != http.StatusMethodNotAllowed {
		t.Fatalf("GET: %d", code)
	}
	if code, _ := postStatus(t, ts, ws.token, "POST", "/api/login/bogus"); code != http.StatusBadRequest {
		t.Fatalf("unknown assistant: %d", code)
	}

	working := ws.console
	ws.console = func() (*os.File, *os.File, error) { return nil, nil, os.ErrNotExist }
	if code, body := postStatus(t, ts, ws.token, "POST", "/api/login/claude"); code != http.StatusConflict || !strings.Contains(body, "chorus login claude") {
		t.Fatalf("no console: %d %s", code, body)
	}
	ws.console = working

	if code, body := postStatus(t, ts, ws.token, "POST", "/api/login/claude"); code != http.StatusAccepted {
		t.Fatalf("start: %d %s", code, body)
	}
	if st := waitLogin(t, ts, ws.token, "claude"); st != "done" {
		t.Fatalf("claude sign-in ended %q", st)
	}
	if !strings.Contains(read(consolePath), "Signing in to claude.") {
		t.Fatalf("console line missing: %q", read(consolePath))
	}
	if read(filepath.Join(capture, "claude.login")) != "signed in" {
		t.Fatal("the assistant's own login did not run")
	}

	t.Setenv("CHORUS_TEST_EXPIRED", "codex")
	t.Setenv("CHORUS_TEST_LOGIN_FAIL", "codex")
	if code, body := postStatus(t, ts, ws.token, "POST", "/api/login/codex"); code != http.StatusAccepted {
		t.Fatalf("start codex: %d %s", code, body)
	}
	if st := waitLogin(t, ts, ws.token, "codex"); st != "failed" {
		t.Fatalf("codex sign-in ended %q", st)
	}

	agy, err := exec.LookPath("agy")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(agy); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(agy)) // hide any real agy on this machine
	if code, body := postStatus(t, ts, ws.token, "POST", "/api/login/agy"); code != http.StatusNotFound || !strings.Contains(body, "Install") {
		t.Fatalf("missing agy: %d %s", code, body)
	}

	_, links := loginState(t, ts, ws.token)
	if links["claude"] != "https://code.claude.com/docs/en/setup" || links["codex"] != "https://developers.openai.com/codex/cli/" || links["agy"] != nil {
		t.Fatalf("install links: %v", links)
	}
}

func TestWebLoginBusy(t *testing.T) {
	helpers(t)
	t.Setenv("CHORUS_TEST_SLEEP", "claude")
	ws, ts, _, _ := newLoginTestServer(t)
	if code, body := postStatus(t, ts, ws.token, "POST", "/api/login/claude"); code != http.StatusAccepted {
		t.Fatalf("first: %d %s", code, body)
	}
	if code, body := postStatus(t, ts, ws.token, "POST", "/api/login/codex"); code != http.StatusConflict || !strings.Contains(body, "Finish the current sign-in first.") {
		t.Fatalf("second: %d %s", code, body)
	}
}

func TestWebQuitStopsRunningLogin(t *testing.T) {
	helpers(t)
	t.Setenv("CHORUS_TEST_SLEEP", "claude")
	ws, ts, cancel, _ := newLoginTestServer(t)
	if code, body := postStatus(t, ts, ws.token, "POST", "/api/login/claude"); code != http.StatusAccepted {
		t.Fatalf("start: %d %s", code, body)
	}
	time.Sleep(200 * time.Millisecond) // let the sleeping login start
	cancel()                           // what serveUI does on quit
	stopped := make(chan struct{})
	go func() { ws.wg.Wait(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown hung on a running sign-in")
	}
	ws.loginMu.Lock()
	st := ws.logins["claude"]
	ws.loginMu.Unlock()
	if st != "failed" {
		t.Fatalf("interrupted sign-in recorded %q", st)
	}
}

func TestIndexHasQuitAndSignIn(t *testing.T) {
	ws, ts, _ := newTestWebServer(t)
	req, _ := http.NewRequest("GET", ts.URL+"/", nil)
	req.AddCookie(&http.Cookie{Name: "chorus_token_0", Value: ws.token})
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	page := string(b)
	for _, want := range []string{
		`id="quitBtn"`, `id="mobileQuitBtn"`, `'/api/quit'`, `/api/login/`, `data-login=`, `installLinks`,
		"Chorus has stopped. You can close this tab.",
		"Answers are still arriving. Stop Chorus anyway? Saved answers stay in history and you can retry the rest later.",
		"Follow the steps in your browser. If it asks for a code, look at the Chorus window.",
		"Install agy from your Antigravity distribution.",
		"data-cancel-login=", "method: 'DELETE'",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("page is missing %q", want)
		}
	}
	if strings.Contains(page, `<input type="checkbox" tabindex="-1"`) {
		t.Error("history rows still nest a checkbox inside a button")
	}
}

// The npm Codex launcher runs the real CLI as a child. Stopping a sign-in must
// reach that child, or it keeps the Windows console window open.
func TestWebQuitStopsLoginBehindWrapper(t *testing.T) {
	capture := helpers(t)
	t.Setenv("CHORUS_TEST_LOGIN_CHILD", "codex")
	ws, ts, cancel, _ := newLoginTestServer(t)
	if code, body := postStatus(t, ts, ws.token, "POST", "/api/login/codex"); code != http.StatusAccepted {
		t.Fatalf("start: %d %s", code, body)
	}
	beat := filepath.Join(capture, "codex.heartbeat")
	deadline := time.Now().Add(5 * time.Second)
	for read(beat) == "" {
		if time.Now().After(deadline) {
			t.Fatal("the wrapped sign-in never started")
		}
		time.Sleep(50 * time.Millisecond)
	}
	cancel()
	stopped := make(chan struct{})
	go func() { ws.wg.Wait(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(8 * time.Second):
		t.Fatal("shutdown hung on a wrapped sign-in")
	}
	last := read(beat)
	time.Sleep(600 * time.Millisecond)
	if now := read(beat); now != last {
		t.Fatalf("the real sign-in kept running after quit (%s -> %s)", last, now)
	}
}

func TestWebCancelLogin(t *testing.T) {
	helpers(t)
	t.Setenv("CHORUS_TEST_SLEEP", "claude")
	t.Setenv("CHORUS_TEST_EXPIRED", "claude")
	ws, ts, _, _ := newLoginTestServer(t)
	if code, body := postStatus(t, ts, ws.token, "DELETE", "/api/login/codex"); code != http.StatusOK || !strings.Contains(body, `"cancelled":false`) {
		t.Fatalf("cancel with nothing running: %d %s", code, body)
	}
	if code, body := postStatus(t, ts, ws.token, "POST", "/api/login/claude"); code != http.StatusAccepted {
		t.Fatalf("start: %d %s", code, body)
	}
	if code, body := postStatus(t, ts, ws.token, "DELETE", "/api/login/claude"); code != http.StatusOK || !strings.Contains(body, `"cancelled":true`) {
		t.Fatalf("cancel: %d %s", code, body)
	}
	if st := waitLogin(t, ts, ws.token, "claude"); st != "cancelled" {
		t.Fatalf("cancelled sign-in ended %q", st)
	}
	t.Setenv("CHORUS_TEST_SLEEP", "")
	if code, body := postStatus(t, ts, ws.token, "POST", "/api/login/codex"); code != http.StatusAccepted {
		t.Fatalf("a cancelled sign-in must not block the next one: %d %s", code, body)
	}
}

// Browsers share cookies across ports on one host, so each copy of Chorus must
// use its own cookie or opening a second copy breaks reloading the first.
func TestSessionCookieIsPerPort(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ws, err := newWebServer(ctx, t.TempDir(), t.TempDir(), 10, 8787)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(ws.handler())
	defer ts.Close()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Get(ts.URL + "/?token=" + ws.token)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	cookies := resp.Cookies()
	if len(cookies) != 1 || cookies[0].Name != "chorus_token_8787" {
		t.Fatalf("cookies: %+v", cookies)
	}
	for name, want := range map[string]int{"chorus_token_8787": http.StatusOK, "chorus_token": http.StatusForbidden, "chorus_token_9999": http.StatusForbidden} {
		req, _ := http.NewRequest("GET", ts.URL+"/", nil)
		req.AddCookie(&http.Cookie{Name: name, Value: ws.token})
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("cookie %s: got %d, want %d", name, resp.StatusCode, want)
		}
	}
}

// startTestUI runs serveUI with output captured line by line. It returns the
// printed address (empty if none), the collected lines and the result channel.
func startTestUI(t *testing.T, base string) (string, *[]string, chan error) {
	t.Helper()
	pr, pw := io.Pipe()
	lines := make(chan string, 64)
	go func() {
		sc := bufio.NewScanner(pr)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	a := &App{output: pw}
	done := make(chan error, 1)
	go func() {
		done <- a.serveUI(context.Background(), Options{Port: 0, NoOpen: true, Base: base, Timeout: 3, Mode: "general", Host: "agy"})
		pw.Close()
	}()
	var seen []string
	for {
		select {
		case l, ok := <-lines:
			if !ok {
				return "", &seen, done
			}
			seen = append(seen, l)
			if strings.Contains(l, "?token=") {
				go func() {
					for range lines {
					}
				}()
				return strings.TrimSpace(l[strings.Index(l, "http://"):]), &seen, done
			}
		case <-time.After(5 * time.Second):
			t.Fatal("UI address was never printed")
		}
	}
}

func quitTestUI(t *testing.T, url string, done chan error) {
	t.Helper()
	base, token, _ := strings.Cut(url, "/?token=")
	req, _ := http.NewRequest("POST", base+"/api/quit", nil)
	req.Header.Set("X-Chorus-Token", token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	// The client may hold a spare connection it never sent a request on;
	// the server waits for such a connection during shutdown.
	http.DefaultClient.CloseIdleConnections()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serveUI did not stop")
	}
}

func TestSecondCopyOpensRunningCopy(t *testing.T) {
	helpers(t)
	base := t.TempDir()
	first, _, firstDone := startTestUI(t, base)

	second, lines, secondDone := startTestUI(t, base)
	select {
	case err := <-secondDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("second copy kept running")
	}
	if second != first {
		t.Fatalf("second copy pointed at %q, want the running copy %q (output %q)", second, first, *lines)
	}
	if !strings.Contains(strings.Join(*lines, "\n"), "already running") {
		t.Fatalf("no explanation printed: %q", *lines)
	}

	quitTestUI(t, first, firstDone)
	if _, err := os.Stat(uiInstanceFile(base)); !os.IsNotExist(err) {
		t.Fatalf("instance file left after quit: %v", err)
	}
}

func TestStaleInstanceFileIsIgnored(t *testing.T) {
	helpers(t)
	base := t.TempDir()
	// A copy that crashed: its address no longer answers.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadPort := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	if err := saveJSON(uiInstanceFile(base), map[string]any{"pid": 1, "port": deadPort, "token": "stale"}); err != nil {
		t.Fatal(err)
	}
	url, lines, done := startTestUI(t, base)
	if url == "" || strings.Contains(url, fmt.Sprintf(":%d/", deadPort)) {
		t.Fatalf("did not start a fresh copy: %q", *lines)
	}
	info, err := os.Stat(uiInstanceFile(base))
	if err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0600) {
		t.Fatalf("instance file must exist and be private: %v %v", info, err)
	}
	var rec struct {
		Port int `json:"port"`
	}
	if err := json.Unmarshal([]byte(read(uiInstanceFile(base))), &rec); err != nil || !strings.Contains(url, fmt.Sprintf(":%d/", rec.Port)) {
		t.Fatalf("instance file does not point at the new copy: %q vs %s", read(uiInstanceFile(base)), url)
	}
	quitTestUI(t, url, done)
}

// Double-click users see this window, not chorus --version.
func TestUIBannerShowsVersion(t *testing.T) {
	helpers(t)
	url, lines, done := startTestUI(t, t.TempDir())
	if len(*lines) == 0 || (*lines)[0] != "Chorus "+version+" is running at:" {
		t.Fatalf("first line: %q", *lines)
	}
	quitTestUI(t, url, done)
}

func askViaAPI(t *testing.T, ts *httptest.Server, token, question string) string {
	t.Helper()
	resp := apiReq(t, ts, token, "POST", "/api/ask", map[string]any{"question": question, "mode": "general", "host": "agy"})
	defer resp.Body.Close()
	var out struct {
		ID string `json:"id"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if resp.StatusCode != http.StatusAccepted || out.ID == "" {
		t.Fatalf("ask failed: %d %+v", resp.StatusCode, out)
	}
	return out.ID
}

func listedIDs(t *testing.T, ts *httptest.Server, token string) []string {
	t.Helper()
	resp := apiReq(t, ts, token, "GET", "/api/state", nil)
	defer resp.Body.Close()
	var out struct {
		Runs []struct {
			ID string `json:"id"`
		} `json:"runs"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, r := range out.Runs {
		ids = append(ids, r.ID)
	}
	return ids
}

func TestWebDeleteRun(t *testing.T) {
	helpers(t)
	ws, ts, base := newTestWebServer(t)
	id := askViaAPI(t, ts, ws.token, "Delete me")
	waitJobDone(t, ts, ws.token, id)

	if code, _ := postStatus(t, ts, "", "DELETE", "/api/runs/"+id); code != http.StatusUnauthorized {
		t.Fatalf("no token: %d", code)
	}
	if code, body := postStatus(t, ts, ws.token, "DELETE", "/api/runs/"+id); code != http.StatusOK || !strings.Contains(body, `"deleted":true`) {
		t.Fatalf("delete: %d %s", code, body)
	}
	if ids := listedIDs(t, ts, ws.token); len(ids) != 0 {
		t.Fatalf("still listed: %v", ids)
	}
	if _, err := os.Stat(filepath.Join(base, id)); !os.IsNotExist(err) {
		t.Fatalf("folder still there: %v", err)
	}
	if code, _ := postStatus(t, ts, ws.token, "DELETE", "/api/runs/"+id); code != http.StatusNotFound {
		t.Fatalf("second delete: %d", code)
	}
	if code, _ := postStatus(t, ts, ws.token, "DELETE", "/api/runs/.deleting-x"); code != http.StatusBadRequest {
		t.Fatalf("hidden ID: %d", code)
	}

	t.Setenv("CHORUS_TEST_SLEEP", "claude")
	busy := askViaAPI(t, ts, ws.token, "Still answering")
	if code, body := postStatus(t, ts, ws.token, "DELETE", "/api/runs/"+busy); code != http.StatusConflict || !strings.Contains(body, "Cancel them first") {
		t.Fatalf("running delete: %d %s", code, body)
	}
	if ids := listedIDs(t, ts, ws.token); len(ids) != 1 || ids[0] != busy {
		t.Fatalf("running question lost: %v", ids)
	}
	if code, _ := postStatus(t, ts, ws.token, "POST", "/api/runs/"+busy+"/cancel"); code != http.StatusOK {
		t.Fatalf("cancel: %d", code)
	}
	waitJobDone(t, ts, ws.token, busy)
	if code, _ := postStatus(t, ts, ws.token, "DELETE", "/api/runs/"+busy); code != http.StatusOK {
		t.Fatalf("delete after stop: %d", code)
	}
}

func TestIndexHasDeleteControls(t *testing.T) {
	ws, ts, _ := newTestWebServer(t)
	req, _ := http.NewRequest("GET", ts.URL+"/", nil)
	req.AddCookie(&http.Cookie{Name: "chorus_token_0", Value: ws.token})
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	page := string(b)
	for _, want := range []string{
		`id="deleteRunBtn"`, `id="selectHistoryBtn"`, `id="deleteSelectedBtn"`, `data-select-id=`, `method: 'DELETE'`,
		`This permanently removes the question, its answers, retries and browser follow-up chat from Chorus. It can't be undone. Follow-up chats you had in the terminal are kept by the assistants themselves.`,
		"Answers are still arriving for this question. Cancel them first, or wait until they finish.",
		`role="checkbox"`, `aria-checked=`, `.danger-btn:disabled`, `.history-item[aria-disabled="true"]`, `state.deleting`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("page is missing %q", want)
		}
	}
}

func waitInactive(t *testing.T, ws *webServer, id string) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		ws.mu.Lock()
		j := ws.jobs[id]
		ws.mu.Unlock()
		if j == nil {
			return
		}
		j.mu.Lock()
		active := j.active
		j.mu.Unlock()
		if !active {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("job never finished")
}

// A follow-up or retry whose request loaded the question just before another
// tab deleted it must not bring the folder back.
func TestJobOnDeletedQuestionDoesNotRecreateIt(t *testing.T) {
	helpers(t)
	ws, _, base := newTestWebServer(t)
	if err := os.MkdirAll(base, 0700); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"discuss", "retry"} {
		r := savedRun(t, base, "general")
		run, err := loadRun(r.Dir)
		if err != nil {
			t.Fatal(err)
		}
		if err := deleteRun(base, r.ID); err != nil {
			t.Fatal(err)
		}
		if kind == "discuss" {
			err = ws.startDiscussJob(run, "agy", "hello", false)
		} else {
			err = ws.startFanoutJob(run, []string{"claude"}, "retry")
		}
		if err == nil {
			waitInactive(t, ws, r.ID)
		}
		if !errors.Is(err, errRunNotFound) || exists(r.Dir) {
			t.Fatalf("%s on a deleted question: err %v, folder back %t", kind, err, exists(r.Dir))
		}
	}
}

// chorus delete in a terminal must respect work running in the browser UI.
func TestDeleteCommandUsesRunningUI(t *testing.T) {
	helpers(t)
	base := t.TempDir()
	url, _, done := startTestUI(t, base)
	defer quitTestUI(t, url, done)
	addr, token, _ := strings.Cut(url, "/?token=")
	ts := &httptest.Server{URL: addr}

	t.Setenv("CHORUS_TEST_SLEEP", "claude")
	id := askViaAPI(t, ts, token, "Busy in the browser")
	var out bytes.Buffer
	a := &App{output: &out}
	fakeConsole(t, a, "y\n")
	err := a.run(context.Background(), Options{Command: "delete", Args: []string{id}, Base: base, Host: "agy", Mode: "general"})
	if err == nil || !strings.Contains(err.Error(), "Cancel them first") || !exists(filepath.Join(base, id)) {
		t.Fatalf("delete during browser work: %v (exists %t) %s", err, exists(filepath.Join(base, id)), out.String())
	}
	if code, _ := postStatus(t, ts, token, "POST", "/api/runs/"+id+"/cancel"); code != http.StatusOK {
		t.Fatalf("cancel: %d", code)
	}
	waitJobDone(t, ts, token, id)
	a = &App{output: &out} // fakeConsole closes only the latest input file
	fakeConsole(t, a, "y\n")
	if err := a.run(context.Background(), Options{Command: "delete", Args: []string{id}, Base: base, Host: "agy", Mode: "general"}); err != nil || exists(filepath.Join(base, id)) {
		t.Fatalf("delete after stop: %v", err)
	}
	if ids := listedIDs(t, ts, token); len(ids) != 0 {
		t.Fatalf("browser still lists %v", ids)
	}
}

// Removal retries happen after the lock is released, so the page keeps
// answering while Windows holds a file; leftovers are cleaned on each delete.
func TestDeleteDoesNotBlockUIAndCleansLeftovers(t *testing.T) {
	ws, ts, base := newTestWebServer(t)
	if err := os.MkdirAll(filepath.Join(base, ".deleting-old"), 0700); err != nil {
		t.Fatal(err)
	}
	r := savedRun(t, base, "general")
	entered, release := make(chan struct{}), make(chan struct{})
	orig := removeAll
	var once sync.Once
	removeAll = func(p string) error {
		if filepath.Base(p) == deletingPrefix+r.ID {
			once.Do(func() { close(entered); <-release })
		}
		return orig(p)
	}
	t.Cleanup(func() { removeAll = orig })

	done := make(chan int, 1)
	go func() {
		code, _ := postStatus(t, ts, ws.token, "DELETE", "/api/runs/"+r.ID)
		done <- code
	}()
	<-entered
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+"/api/state", nil)
	req.Header.Set("X-Chorus-Token", ws.token)
	resp, err := http.DefaultClient.Do(req)
	close(release)
	if err != nil {
		t.Fatalf("page stalled during removal: %v", err)
	}
	resp.Body.Close()
	if code := <-done; code != http.StatusOK {
		t.Fatalf("delete: %d", code)
	}
	if exists(filepath.Join(base, ".deleting-old")) {
		t.Fatal("leftover not cleaned on delete")
	}
}

func TestDeletedQuestionIsNotFound(t *testing.T) {
	ws, ts, _ := newTestWebServer(t)
	for _, req := range [][2]string{{"GET", ""}, {"PATCH", ""}, {"POST", "/retry"}, {"POST", "/discuss"}} {
		code, body := postStatus(t, ts, ws.token, req[0], "/api/runs/gone"+req[1])
		if code != http.StatusNotFound || !strings.Contains(body, "This question no longer exists.") {
			t.Fatalf("%s %s: %d %s", req[0], req[1], code, body)
		}
	}
}

func TestWebRenameRun(t *testing.T) {
	ws, ts, base := newTestWebServer(t)
	if err := os.MkdirAll(base, 0700); err != nil {
		t.Fatal(err)
	}
	r := savedRun(t, base, "general")
	origQuestion := r.Question

	// Rename with whitespace normalization.
	resp := apiReq(t, ts, ws.token, http.MethodPatch, "/api/runs/"+r.ID, map[string]string{"title": "  Reading\n habit   plan  "})
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		t.Fatalf("PATCH rename status %d: %s", resp.StatusCode, b)
	}
	var patchOut struct {
		ID    string `json:"id"`
		Title string `json:"title"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&patchOut); err != nil {
		resp.Body.Close()
		t.Fatal(err)
	}
	resp.Body.Close()
	if patchOut.ID != r.ID || patchOut.Title != "Reading habit plan" {
		t.Fatalf("unexpected patch output: %+v", patchOut)
	}

	// Verify GET /api/runs/<id> returns custom title and preserves original question.
	resp = apiReq(t, ts, ws.token, http.MethodGet, "/api/runs/"+r.ID, nil)
	var detail struct {
		Run Run `json:"run"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&detail); err != nil {
		resp.Body.Close()
		t.Fatal(err)
	}
	resp.Body.Close()
	if detail.Run.Title != "Reading habit plan" || detail.Run.Question != origQuestion {
		t.Fatalf("detail mismatch: title=%q question=%q (want %q)", detail.Run.Title, detail.Run.Question, origQuestion)
	}

	// Verify /api/state exposes the custom title.
	resp = apiReq(t, ts, ws.token, http.MethodGet, "/api/state", nil)
	var st struct {
		Runs []runListItem `json:"runs"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		resp.Body.Close()
		t.Fatal(err)
	}
	resp.Body.Close()
	if len(st.Runs) != 1 || st.Runs[0].Title != "Reading habit plan" {
		t.Fatalf("state runs mismatch: %+v", st.Runs)
	}

	// Reject titles longer than maxTitleRunes.
	resp = apiReq(t, ts, ws.token, http.MethodPatch, "/api/runs/"+r.ID, map[string]string{"title": strings.Repeat("a", maxTitleRunes+1)})
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for overlong title, got %d", resp.StatusCode)
	}

	// Reset title with whitespace-only string.
	resp = apiReq(t, ts, ws.token, http.MethodPatch, "/api/runs/"+r.ID, map[string]string{"title": "   "})
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		t.Fatalf("reset title status: %d", resp.StatusCode)
	}
	resp.Body.Close()
	reloaded, err := loadRun(r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Title != "" || reloaded.Question != origQuestion {
		t.Fatalf("after reset: title=%q question=%q", reloaded.Title, reloaded.Question)
	}

	// Corrupt run.json must not be overwritten by rename.
	corruptDir := filepath.Join(base, "corrupt-run")
	if err := os.MkdirAll(corruptDir, 0700); err != nil {
		t.Fatal(err)
	}
	corruptPath := filepath.Join(corruptDir, "run.json")
	if err := os.WriteFile(corruptPath, []byte("{bad json"), 0600); err != nil {
		t.Fatal(err)
	}
	resp = apiReq(t, ts, ws.token, http.MethodPatch, "/api/runs/corrupt-run", map[string]string{"title": "Fixed?"})
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for corrupt run, got %d", resp.StatusCode)
	}
	if got := read(corruptPath); got != "{bad json" {
		t.Fatalf("corrupt run.json was modified: %q", got)
	}
}

func TestWebRenamePreservedDuringActiveFanout(t *testing.T) {
	helpers(t)
	ws, ts, base := newTestWebServer(t)
	t.Setenv("CHORUS_TEST_SLEEP", "claude")

	id := askViaAPI(t, ts, ws.token, "Original prompt while streaming")
	resp := apiReq(t, ts, ws.token, http.MethodPatch, "/api/runs/"+id, map[string]string{"title": "Renamed mid-flight"})
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		t.Fatalf("rename during fanout failed: %d %s", resp.StatusCode, b)
	}
	resp.Body.Close()

	if code, _ := postStatus(t, ts, ws.token, "POST", "/api/runs/"+id+"/cancel"); code != http.StatusOK {
		t.Fatalf("cancel: %d", code)
	}
	waitJobDone(t, ts, ws.token, id)

	saved, err := loadRun(filepath.Join(base, id))
	if err != nil {
		t.Fatal(err)
	}
	if saved.Title != "Renamed mid-flight" {
		t.Fatalf("title lost when fanout finished: got %q", saved.Title)
	}
	if saved.Question != "Original prompt while streaming" {
		t.Fatalf("original question changed: got %q", saved.Question)
	}
}

func TestRenameCommandUsesRunningUI(t *testing.T) {
	helpers(t)
	base := t.TempDir()
	url, _, done := startTestUI(t, base)
	defer quitTestUI(t, url, done)
	addr, token, _ := strings.Cut(url, "/?token=")
	ts := &httptest.Server{URL: addr}

	r := savedRun(t, base, "general")
	var out bytes.Buffer
	a := &App{output: &out}
	err := a.run(context.Background(), Options{Command: "rename", Args: []string{r.ID, "From", "CLI"}, Base: base, Host: "agy", Mode: "general"})
	if err != nil || !strings.Contains(out.String(), "Renamed to: From CLI") {
		t.Fatalf("rename via UI failed: %v %q", err, out.String())
	}
	resp := apiReq(t, ts, token, http.MethodGet, "/api/runs/"+r.ID, nil)
	var detail struct {
		Run Run `json:"run"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&detail); err != nil {
		resp.Body.Close()
		t.Fatal(err)
	}
	resp.Body.Close()
	if detail.Run.Title != "From CLI" {
		t.Fatalf("UI did not reflect renamed title: %q", detail.Run.Title)
	}
}

func TestDiscussionPromptNeverTruncatesAndDeliversFullContext(t *testing.T) {
	capture := helpers(t)
	origGOOS := argvPromptGOOS
	argvPromptGOOS = "windows"
	t.Cleanup(func() { argvPromptGOOS = origGOOS })

	ws, ts, base := newTestWebServer(t)
	if err := os.MkdirAll(base, 0700); err != nil {
		t.Fatal(err)
	}
	r := savedRun(t, base, "general")
	r.Question = "Long question start " + strings.Repeat("q", 2500) + " QUESTION_TAIL"
	if err := saveRun(r); err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		ans := fmt.Sprintf("START_%s_%s_END_%s", n, strings.Repeat("body ", 1400), n)
		if err := write(filepath.Join(r.Dir, n+".md"), ans); err != nil {
			t.Fatal(err)
		}
		r.Results[n] = Result{Agent: n, Code: 0, State: "Ready", Bytes: int64(len(ans))}
	}
	if err := saveRun(r); err != nil {
		t.Fatal(err)
	}
	var prior []DiscussionTurn
	for i := 0; i < 6; i++ {
		prior = append(prior, DiscussionTurn{
			ID:      fmt.Sprintf("t-%d", i),
			Role:    "user",
			Text:    fmt.Sprintf("TURN_%d_%s_TAIL_%d", i, strings.Repeat("d", 700), i),
			Created: time.Now().UTC(),
		})
	}
	if err := saveDiscussion(r.Dir, prior); err != nil {
		t.Fatal(err)
	}

	prompt := discussionPrompt(r, prior, "FINAL_FOLLOWUP_MARKER", false)
	if strings.Contains(prompt, "truncated") {
		t.Fatal("discussionPrompt unexpectedly truncated context")
	}
	for _, marker := range []string{"QUESTION_TAIL", "END_claude", "END_codex", "END_agy", "TURN_0_", "TAIL_0", "TURN_5_", "TAIL_5", "FINAL_FOLLOWUP_MARKER"} {
		if !strings.Contains(prompt, marker) {
			t.Fatalf("discussionPrompt missing marker %q", marker)
		}
	}

	// Verify browser discuss delivers the full untruncated context to each host even under Windows argv limits.
	for _, host := range names {
		_ = os.Remove(filepath.Join(capture, host+".calls"))
		resp := apiReq(t, ts, ws.token, http.MethodPost, "/api/runs/"+r.ID+"/discuss", map[string]any{
			"host":   host,
			"prompt": "HOST_CHECK_" + host,
		})
		if resp.StatusCode != http.StatusAccepted {
			b, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			t.Fatalf("discuss %s status %d: %s", host, resp.StatusCode, b)
		}
		resp.Body.Close()
		waitJobDone(t, ts, ws.token, r.ID)

		var call struct {
			Args  []string
			Stdin string
		}
		if err := json.Unmarshal([]byte(strings.TrimSpace(read(filepath.Join(capture, host+".calls")))), &call); err != nil {
			t.Fatalf("%s call json: %v", host, err)
		}
		delivered := call.Stdin
		if host == "agy" {
			delivered = read(filepath.Join(r.Dir, "discuss", "agy-prompt.txt"))
		}
		for _, marker := range []string{"QUESTION_TAIL", "END_claude", "END_codex", "END_agy", "HOST_CHECK_" + host} {
			if !strings.Contains(delivered, marker) {
				t.Fatalf("%s did not receive full context marker %q (delivered len=%d)", host, marker, len(delivered))
			}
		}
	}
}
