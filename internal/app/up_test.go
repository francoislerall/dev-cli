package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
)

type startFixture struct {
	a      *App
	api    *fakeDocker
	ws     string
	calls  string
	st     workspaceState
	errb   *syncBuffer
	hash   string
	config string
}

func newStartFixture(t *testing.T, containers ...container.Summary) *startFixture {
	t.Helper()
	calls := fakeDevcontainer(t)
	root, _ := filepath.EvalSymlinks(t.TempDir())
	ws := filepath.Join(root, "proj")
	writeFile(t, filepath.Join(ws, ".devcontainer", "devcontainer.json"), `{"image":"x"}`)
	t.Setenv("XDG_STATE_HOME", filepath.Join(root, "state"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))

	api := &fakeDocker{containers: containers}
	a, _, errb := execApp(t)
	a.Connect = nil
	a.Home = root
	a.Getenv = os.Getenv
	for i := range api.containers {
		api.containers[i].Labels = map[string]string{labelLocalFolder: ws}
	}
	hash, err := configHash(ws, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return &startFixture{a: a, api: api, ws: ws, calls: calls, st: a.workspaceState(ws), errb: errb, hash: hash}
}

func (f *startFixture) upCalls(t *testing.T) []string {
	data, _ := os.ReadFile(f.calls)
	var ups []string
	for _, l := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(l, "up ") {
			ups = append(ups, l)
		}
	}
	return ups
}

func (f *startFixture) ensure(t *testing.T) error {
	t.Helper()
	return f.a.ensureContainer(t.Context(), f.api, f.ws)
}

func (f *startFixture) storeHash(t *testing.T, h string) {
	t.Helper()
	f.st.ensureDir()
	if err := f.st.storeHash(h); err != nil {
		t.Fatal(err)
	}
}

func TestStartNoContainer(t *testing.T) {
	f := newStartFixture(t)
	if err := f.ensure(t); err != nil {
		t.Fatal(err)
	}
	ups := f.upCalls(t)
	if len(ups) != 1 || !strings.Contains(ups[0], "up --workspace-folder "+f.ws+" DOCKER_HOST=unix:///test.sock") {
		t.Fatalf("up calls: %q", ups)
	}
	if strings.Contains(ups[0], "--remove-existing-container") {
		t.Error("fresh start must not remove")
	}
	if f.st.storedHash() != f.hash {
		t.Errorf("stored hash %q, want %q", f.st.storedHash(), f.hash)
	}
	if !strings.Contains(f.errb.String(), "not running") || !strings.Contains(f.errb.String(), f.st.logPath()) || !strings.Contains(f.errb.String(), f.ws) {
		t.Errorf("progress message: %q", f.errb.String())
	}
	log, _ := os.ReadFile(f.st.logPath())
	if !strings.Contains(string(log), "devcontainer up (not running)") || !strings.Contains(string(log), "building...") || !strings.Contains(string(log), "oops") {
		t.Errorf("log: %q", log)
	}
	info, _ := os.Stat(f.st.dir)
	if info.Mode().Perm() != 0o700 {
		t.Errorf("state dir mode %v", info.Mode().Perm())
	}

	// Log is appended, not truncated.
	f.api.containers = nil
	if err := f.ensure(t); err != nil {
		t.Fatal(err)
	}
	log, _ = os.ReadFile(f.st.logPath())
	if strings.Count(string(log), "=== ") != 2 {
		t.Errorf("log not appended: %q", log)
	}
}

func TestStartReuseRunning(t *testing.T) {
	f := newStartFixture(t, summary("c1", "proj", "", "running", "Up"))
	f.storeHash(t, f.hash)
	if err := f.ensure(t); err != nil {
		t.Fatal(err)
	}
	if ups := f.upCalls(t); len(ups) != 0 {
		t.Errorf("unexpected up: %q", ups)
	}
	if f.errb.Len() != 0 {
		t.Errorf("reuse should be silent: %q", f.errb.String())
	}
}

func TestStartStoppedSameHash(t *testing.T) {
	f := newStartFixture(t, summary("c1", "proj", "", "exited", "Exited"))
	f.storeHash(t, f.hash)
	if err := f.ensure(t); err != nil {
		t.Fatal(err)
	}
	ups := f.upCalls(t)
	if len(ups) != 1 || strings.Contains(ups[0], "--remove-existing-container") {
		t.Errorf("ups: %q", ups)
	}
	if strings.Contains(f.errb.String(), "warning") {
		t.Errorf("stopped container needs no warning: %q", f.errb.String())
	}
}

func TestStartConfigChangedRunning(t *testing.T) {
	for _, stored := range []string{"deadbeef", ""} {
		f := newStartFixture(t, summary("c1", "proj", "", "running", "Up"))
		if stored != "" {
			f.storeHash(t, stored)
		}
		if err := f.ensure(t); err != nil {
			t.Fatal(err)
		}
		ups := f.upCalls(t)
		if len(ups) != 1 || !strings.Contains(ups[0], "--remove-existing-container") {
			t.Errorf("stored %q: ups %q", stored, ups)
		}
		if !strings.Contains(f.errb.String(), "config changed") || !strings.Contains(f.errb.String(), "warning") {
			t.Errorf("stored %q: stderr %q", stored, f.errb.String())
		}
		if f.st.storedHash() != f.hash {
			t.Errorf("hash not updated")
		}
	}
}

func TestStartConfigChangedStopped(t *testing.T) {
	f := newStartFixture(t, summary("c1", "proj", "", "exited", "Exited"))
	f.storeHash(t, "deadbeef")
	if err := f.ensure(t); err != nil {
		t.Fatal(err)
	}
	ups := f.upCalls(t)
	if len(ups) != 1 || !strings.Contains(ups[0], "--remove-existing-container") {
		t.Errorf("ups: %q", ups)
	}
	if strings.Contains(f.errb.String(), "warning") {
		t.Errorf("no warning expected for stopped container: %q", f.errb.String())
	}
}

func TestStartAdditionalFeatures(t *testing.T) {
	f := newStartFixture(t)
	writeFile(t, f.a.configPath(), `{"additional-features": {"ghcr.io/x/y:1": {"b": 1, "a": 2}}}`)
	if err := f.ensure(t); err != nil {
		t.Fatal(err)
	}
	ups := f.upCalls(t)
	if len(ups) != 1 || !strings.Contains(ups[0], `--additional-features {"ghcr.io/x/y:1":{"a":2,"b":1}}`) {
		t.Errorf("ups: %q", ups)
	}
	if want, _ := configHash(f.ws, `{"ghcr.io/x/y:1":{"a":2,"b":1}}`, nil, nil); f.st.storedHash() != want {
		t.Errorf("stored hash does not include features")
	}
}

func TestStartRemoteEnv(t *testing.T) {
	f := newStartFixture(t)
	writeFile(t, f.a.configPath(), `{"remote-env": {"FOOFOO": "barbar", "FOO": "bar"}}`)
	if err := f.ensure(t); err != nil {
		t.Fatal(err)
	}
	ups := f.upCalls(t)
	if len(ups) != 1 || !strings.Contains(ups[0], `--remote-env FOO=bar --remote-env FOOFOO=barbar`) {
		t.Errorf("ups: %q", ups)
	}
	if want, _ := configHash(f.ws, "", []string{"FOO=bar", "FOOFOO=barbar"}, nil); f.st.storedHash() != want {
		t.Errorf("stored hash does not include remote-env")
	}
}

func TestStartRemoteEnvLocalEnv(t *testing.T) {
	f := newStartFixture(t)
	t.Setenv("DEV_HOST_KEY", "sekrit")
	f.a.Getenv = os.Getenv
	writeFile(t, f.a.configPath(), `{"remote-env": {"DEEPSEEK_API_KEY": "${localEnv:DEV_HOST_KEY}", "MISSING": "${localEnv:UNSET:fallback}"}}`)
	if err := f.ensure(t); err != nil {
		t.Fatal(err)
	}
	ups := f.upCalls(t)
	if len(ups) != 1 || !strings.Contains(ups[0], `--remote-env DEEPSEEK_API_KEY=sekrit --remote-env MISSING=fallback`) {
		t.Errorf("ups: %q", ups)
	}
	// The hash reflects the raw template, not the expanded value.
	if want, _ := configHash(f.ws, "", []string{"DEEPSEEK_API_KEY=${localEnv:DEV_HOST_KEY}", "MISSING=${localEnv:UNSET:fallback}"}, nil); f.st.storedHash() != want {
		t.Errorf("stored hash should use raw template")
	}
}

func TestStartMounts(t *testing.T) {
	f := newStartFixture(t)
	t.Setenv("DEV_HOST_DIR", "/host/cfg")
	f.a.Getenv = os.Getenv
	writeFile(t, f.a.configPath(), `{"mounts": ["type=bind,source=${localEnv:DEV_HOST_DIR},target=/cfg", "type=bind,source=~/cfg/AGENTS.md,target=~/cfg/AGENTS.md"]}`)
	if err := f.ensure(t); err != nil {
		t.Fatal(err)
	}
	ups := f.upCalls(t)
	if len(ups) != 1 ||
		!strings.Contains(ups[0], "--mount type=bind,source=/host/cfg,target=/cfg") ||
		!strings.Contains(ups[0], "--mount type=bind,source="+f.a.Home+"/cfg/AGENTS.md,target="+f.a.Home+"/cfg/AGENTS.md") {
		t.Errorf("ups: %q", ups)
	}
	// The hash reflects the raw mount specs, not the expanded values.
	want, _ := configHash(f.ws, "", nil, []string{"type=bind,source=${localEnv:DEV_HOST_DIR},target=/cfg", "type=bind,source=~/cfg/AGENTS.md,target=~/cfg/AGENTS.md"})
	if f.st.storedHash() != want {
		t.Errorf("stored hash does not include raw mount specs")
	}
}

func TestStartInvalidConfig(t *testing.T) {
	f := newStartFixture(t)
	writeFile(t, f.a.configPath(), `{"nope": 1}`)
	err := f.ensure(t)
	if err == nil || !strings.Contains(err.Error(), "invalid config") {
		t.Fatalf("got %v", err)
	}
	if len(f.upCalls(t)) != 0 {
		t.Error("up must not run with invalid config")
	}
}

func TestStartFailure(t *testing.T) {
	f := newStartFixture(t)
	t.Setenv("FAKE_UP_FAIL", "1")
	f.a.Environ = os.Environ()
	err := f.ensure(t)
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "red failure") || strings.Contains(err.Error(), "\x1b") {
		t.Errorf("error should include ANSI-stripped log tail: %q", err)
	}
	if f.st.storedHash() != "" {
		t.Error("hash stored despite failure")
	}
}

func TestTailLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log")
	var b strings.Builder
	for i := 1; i <= 80; i++ {
		b.WriteString("\x1b[1mline " + string(rune('0'+i%10)) + "\x1b[0m\r\n")
	}
	os.WriteFile(path, []byte(b.String()), 0o644)
	got, err := tailLog(path, 50)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(got, "\n")
	if len(lines) != 50 || strings.ContainsAny(got, "\x1b\r") {
		t.Errorf("%d lines, escapes: %q", len(lines), got[:40])
	}
	if got, _ := tailLog(filepath.Join(t.TempDir(), "none"), 50); got != "" {
		t.Errorf("missing log: %q", got)
	}
}

func TestStartupLockSerializes(t *testing.T) {
	f := newStartFixture(t)
	if err := f.st.ensureDir(); err != nil {
		t.Fatal(err)
	}
	unlock, err := f.st.lock()
	if err != nil {
		t.Fatal(err)
	}
	acquired := make(chan struct{})
	go func() {
		u, err := f.st.lock()
		if err == nil {
			defer u()
		}
		close(acquired)
	}()
	select {
	case <-acquired:
		t.Fatal("second lock acquired while first held")
	case <-time.After(200 * time.Millisecond):
	}
	unlock()
	select {
	case <-acquired:
	case <-time.After(5 * time.Second):
		t.Fatal("second lock not acquired after release")
	}
}

func TestSecondStartReusesAfterFirst(t *testing.T) {
	f := newStartFixture(t)
	// First terminal starts; the container then shows up as running.
	if err := f.ensure(t); err != nil {
		t.Fatal(err)
	}
	f.api.containers = []container.Summary{summary("c1", "proj", f.ws, "running", "Up")}
	if err := f.ensure(t); err != nil {
		t.Fatal(err)
	}
	if ups := f.upCalls(t); len(ups) != 1 {
		t.Errorf("second start re-ran up: %q", ups)
	}
}

func TestLogsCommand(t *testing.T) {
	f := newStartFixture(t)
	f.a.Getwd = func() (string, error) { return f.ws, nil }
	f.a.Connect = func(context.Context) (DockerAPI, endpoint, error) { return f.api, endpoint{Host: "unix:///x"}, nil }
	out := &syncBuffer{}
	f.a.Stdout = out

	if code := f.a.Run([]string{"logs"}); code != 1 || !strings.Contains(f.errb.String(), "no startup log yet for "+f.ws) {
		t.Fatalf("code %d, stderr %q", code, f.errb.String())
	}
	if err := f.ensure(t); err != nil {
		t.Fatal(err)
	}
	if code := f.a.Run([]string{"logs"}); code != 0 || !strings.Contains(out.String(), "building...") {
		t.Fatalf("code %d, out %q", code, out.String())
	}
}
