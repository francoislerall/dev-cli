package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestShellQuote(t *testing.T) {
	tests := []struct {
		args []string
		want string
	}{
		{[]string{"echo hi"}, "echo hi"},
		{[]string{"ls", "-la"}, "'ls' '-la'"},
		{[]string{"echo", "it's"}, `'echo' 'it'\''s'`},
		{[]string{"a b", "", "$HOME"}, `'a b' '' '$HOME'`},
		{[]string{"grep", "-w", "foo bar"}, `'grep' '-w' 'foo bar'`},
		{[]string{`x"y`, "`id`"}, "'x\"y' '`id`'"},
	}
	for _, tt := range tests {
		if got := commandString(tt.args); got != tt.want {
			t.Errorf("commandString(%q) = %q, want %q", tt.args, got, tt.want)
		}
	}
}

func TestShellQuoteRoundTrip(t *testing.T) {
	args := []string{"printf", "%s\n", "a b", "it's", "$HOME", "", "`id`", `"q"`}
	out, err := exec.Command("bash", "-c", commandString(args)).Output()
	if err != nil {
		t.Fatal(err)
	}
	if want := "a b\nit's\n$HOME\n\n`id`\n\"q\"\n"; string(out) != want {
		t.Errorf("got %q, want %q", out, want)
	}
}

func TestWatchdogDuration(t *testing.T) {
	tests := map[string]time.Duration{
		"":      defaultWatchdog,
		"90m":   90 * time.Minute,
		"0":     0,
		"0s":    0,
		"abc":   defaultWatchdog,
		"-5m":   defaultWatchdog,
		"1.5h":  90 * time.Minute,
		"10":    defaultWatchdog,
		"2h30m": 150 * time.Minute,
	}
	for in, want := range tests {
		got := watchdogDuration(func(string) string { return in })
		if got != want {
			t.Errorf("DEV_WATCHDOG=%q: got %v, want %v", in, got, want)
		}
	}
}

// Fake `devcontainer` on PATH: runs `exec` locally, records `up`.
func fakeDevcontainer(t *testing.T) (logFile string) {
	t.Helper()
	for _, bin := range []string{"bash", "setsid"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not available", bin)
		}
	}
	dir := t.TempDir()
	logFile = filepath.Join(dir, "calls.log")
	script := `#!/bin/bash
sub=$1; shift
case $sub in
exec) shift 2; while [ "$1" = "--remote-env" ]; do export "$2"; shift 2; done; echo "exec $*" | head -c 60 >>"` + logFile + `"; echo >>"` + logFile + `"; exec "$@" ;;
up)
  echo "up $* DOCKER_HOST=$DOCKER_HOST" >>"` + logFile + `"
  echo "building..."; echo "oops" >&2
  [ -n "$FAKE_UP_FAIL" ] && { printf '\033[31mred failure\033[0m\n' >&2; exit 3; }
  exit 0 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "devcontainer"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return logFile
}

func execApp(t *testing.T) (*App, *syncBuffer, *syncBuffer) {
	t.Helper()
	a, out, errb := newTestApp(&fakeDocker{})
	a.Environ = os.Environ()
	a.Getenv = os.Getenv
	a.ep = endpoint{Host: "unix:///test.sock"}
	return a, out, errb
}

func uniqueCmd(t *testing.T, body string) (command, pidFile string) {
	command = body + " # " + t.Name() + strconv.Itoa(os.Getpid()) + strconv.FormatInt(time.Now().UnixNano(), 10)
	pidFile = pidFilePath(command)
	t.Cleanup(func() { os.Remove(pidFile) })
	return
}

func TestRunCommandPassesOutputAndExitCode(t *testing.T) {
	fakeDevcontainer(t)
	t.Setenv("DEV_WATCHDOG", "0")
	a, out, _ := execApp(t)

	cmd, pf := uniqueCmd(t, "echo hello; exit 7")
	err := a.runCommand("/ws", cmd)
	if ee, ok := err.(*exitError); !ok || ee.code != 7 {
		t.Fatalf("got %v, want exit 7", err)
	}
	if out.String() != "hello\n" {
		t.Errorf("stdout %q", out.String())
	}
	if _, err := os.Stat(pf); !os.IsNotExist(err) {
		t.Errorf("pid file should be removed, stat err = %v", err)
	}

	cmd, _ = uniqueCmd(t, "cat")
	a.Stdin = strings.NewReader("from stdin")
	out.Reset()
	if err := a.runCommand("/ws", cmd); err != nil || out.String() != "from stdin" {
		t.Errorf("err %v out %q", err, out.String())
	}
}

func TestRunCommandPidFileRecordsGroupLeader(t *testing.T) {
	fakeDevcontainer(t)
	t.Setenv("DEV_WATCHDOG", "2s")
	a, _, _ := execApp(t)
	cmd, pf := uniqueCmd(t, "sleep 30")

	done := make(chan error, 1)
	go func() { done <- a.runCommand("/ws", cmd) }()
	waitForFile(t, pf)

	data, _ := os.ReadFile(pf)
	fields := strings.Fields(string(data))
	if len(fields) != 3 {
		t.Fatalf("pid file %q, want 'pid starttime token'", data)
	}
	stat, err := os.ReadFile("/proc/" + fields[0] + "/stat")
	if err != nil {
		t.Fatal(err)
	}
	rest := strings.Fields(string(stat)[strings.LastIndex(string(stat), ")")+2:])
	if rest[2] != fields[0] {
		t.Errorf("recorded pid %s is not a process group leader (pgrp %s)", fields[0], rest[2])
	}
	if rest[19] != fields[1] {
		t.Errorf("recorded start time %s, /proc says %s", fields[1], rest[19])
	}
	if err := <-done; err == nil {
		t.Error("expected watchdog error")
	}
}

func TestRunCommandWatchdogKillsRemoteGroup(t *testing.T) {
	fakeDevcontainer(t)
	t.Setenv("DEV_WATCHDOG", "1s")
	a, _, errb := execApp(t)

	pidOut := filepath.Join(t.TempDir(), "pids")
	cmd, pf := uniqueCmd(t, `sleep 60 & echo $$ $! >`+pidOut+`; wait`)
	start := time.Now()
	err := a.runCommand("/ws", cmd)
	ee, ok := err.(*exitError)
	if !ok || ee.code != 124 || ee.msg != "server watchdog expired" {
		t.Fatalf("got %v, want watchdog 124", err)
	}
	if time.Since(start) > 15*time.Second {
		t.Errorf("took %v", time.Since(start))
	}
	if !strings.Contains(errb.String(), "watchdog") {
		t.Errorf("no notice: %q", errb.String())
	}
	data, _ := os.ReadFile(pidOut)
	fields := strings.Fields(string(data))
	if len(fields) != 2 {
		t.Fatalf("pid file contents %q", data)
	}
	for _, p := range fields {
		if processAlive(p) {
			t.Errorf("process %s survived cleanup", p)
		}
	}
	if _, err := os.Stat(pf); !os.IsNotExist(err) {
		t.Errorf("pid file should be removed: %v", err)
	}
}

func processAlive(pid string) bool {
	data, err := os.ReadFile("/proc/" + pid + "/stat")
	if err != nil {
		return false
	}
	s := string(data)
	state := strings.Fields(s[strings.LastIndex(s, ")")+2:])[0]
	return state != "Z"
}

func TestRunCommandRestartKillsPreviousRun(t *testing.T) {
	fakeDevcontainer(t)
	t.Setenv("DEV_WATCHDOG", "0")
	body := `echo started >>` + filepath.Join(t.TempDir(), "starts") + `; sleep 4`
	cmd, pf := uniqueCmd(t, body)

	a1, _, _ := execApp(t)
	first := make(chan error, 1)
	go func() { first <- a1.runCommand("/ws", cmd) }()
	waitForFile(t, pf)

	a2, _, _ := execApp(t)
	second := make(chan error, 1)
	time.Sleep(200 * time.Millisecond)
	go func() { second <- a2.runCommand("/ws", cmd) }()

	select {
	case err := <-first:
		if err == nil {
			t.Error("first run should have been terminated, got exit 0")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("first run was not terminated by the second start")
	}
	select {
	case err := <-second:
		if err != nil {
			t.Errorf("second run was disturbed by the first run's cleanup: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("second run did not finish")
	}
}

func TestRunCommandStalePidFile(t *testing.T) {
	fakeDevcontainer(t)
	t.Setenv("DEV_WATCHDOG", "0")
	a, out, _ := execApp(t)
	cmd, pf := uniqueCmd(t, "echo ok")

	// A live process that is not the recorded group leader must not be killed.
	victim := exec.Command("sleep", "30")
	if err := victim.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { victim.Process.Kill(); victim.Wait() }()
	os.WriteFile(pf, []byte(strconv.Itoa(victim.Process.Pid)+" 1 sometoken\n"), 0o644)

	if err := a.runCommand("/ws", cmd); err != nil || out.String() != "ok\n" {
		t.Fatalf("err %v out %q", err, out.String())
	}
	if !processAlive(strconv.Itoa(victim.Process.Pid)) {
		t.Error("unrelated process was killed through a stale PID file")
	}
}

func waitForFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(path); err == nil && strings.Count(string(data), " ") >= 2 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("%s never appeared", path)
}

func TestExecRemoteEnv(t *testing.T) {
	f := newStartFixture(t)
	writeFile(t, f.a.configPath(), `{"remote-env": {"DEEPSEEK_API_KEY": "${localEnv:DEV_HOST_KEY}"}}`)
	t.Setenv("DEV_HOST_KEY", "sekrit")
	if err := f.ensure(t); err != nil {
		t.Fatal(err)
	}

	out := &syncBuffer{}
	f.a.Stdout = out
	cmd, _ := uniqueCmd(t, `printf '%s' "$DEEPSEEK_API_KEY"`)
	if err := f.a.runCommand(f.ws, cmd); err != nil {
		t.Fatal(err)
	}
	if out.String() != "sekrit" {
		t.Errorf("got %q, want %q", out.String(), "sekrit")
	}
}

func TestRunInteractiveAndShell(t *testing.T) {
	fakeDevcontainer(t)
	a, out, _ := execApp(t)
	if err := a.runInteractive("/ws", "echo interactive; exit 3"); err == nil {
		t.Fatal("expected exit error")
	} else if ee, ok := err.(*exitError); !ok || ee.code != 3 {
		t.Fatalf("got %v", err)
	}
	if out.String() != "interactive\n" {
		t.Errorf("out %q", out.String())
	}

	a, out, _ = execApp(t)
	a.Stdin = strings.NewReader("echo from-shell\n")
	if err := a.runShell("/ws"); err != nil || out.String() != "from-shell\n" {
		t.Errorf("err %v out %q", err, out.String())
	}
}
