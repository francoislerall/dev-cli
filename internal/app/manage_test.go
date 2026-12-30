package app

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/docker/docker/api/types/container"
)

func manageFixture() *fakeDocker {
	return &fakeDocker{containers: []container.Summary{
		summary("a1", "alpha", "/src/alpha", "running", "Up 1 hour"),
		summary("b1", "beta", "/src/beta", "exited", "Exited (0) 2 hours ago"),
		summary("c1", "gamma", "/src/gamma", "running", "Up 5 minutes"),
	}}
}

func TestStop(t *testing.T) {
	api := manageFixture()
	a, out, _ := newTestApp(api)
	if code := a.Run([]string{"stop", "alpha"}); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if out.String() != "Stopped alpha (alpha)\n" || !reflect.DeepEqual(api.stopped, []string{"a1"}) {
		t.Errorf("out %q stopped %v", out.String(), api.stopped)
	}

	a, _, errb := newTestApp(api)
	if code := a.Run([]string{"stop", "beta"}); code != 1 || errb.String() != "dev: beta is not running (status: Exited (0) 2 hours ago)\n" {
		t.Errorf("code %d err %q", code, errb.String())
	}
	a, _, errb = newTestApp(api)
	if code := a.Run([]string{"stop", "zzz"}); code != 1 || !strings.Contains(errb.String(), `no devcontainer found matching "zzz"`) {
		t.Errorf("code %d err %q", code, errb.String())
	}
}

func TestStopAllContinuesOnError(t *testing.T) {
	api := manageFixture()
	api.failOp = map[string]bool{"a1": true}
	a, out, errb := newTestApp(api)
	if code := a.Run([]string{"stop", "--all"}); code != 1 {
		t.Fatalf("exit %d", code)
	}
	if out.String() != "Stopping alpha (alpha)\nStopping gamma (gamma)\n" {
		t.Errorf("out %q", out.String())
	}
	if !reflect.DeepEqual(api.stopped, []string{"c1"}) {
		t.Errorf("stopped %v", api.stopped)
	}
	if !strings.Contains(errb.String(), "dev: stop alpha (alpha): boom") {
		t.Errorf("err %q", errb.String())
	}
}

func TestRemove(t *testing.T) {
	api := manageFixture()
	a, out, _ := newTestApp(api)
	if code := a.Run([]string{"rm", "beta"}); code != 0 || out.String() != "Removed beta (beta)\n" {
		t.Fatalf("code %d out %q", code, out.String())
	}
	a, _, _ = newTestApp(api)
	a.Run([]string{"rmv", "alpha"})
	want := []container.RemoveOptions{{Force: true}, {Force: true, RemoveVolumes: true}}
	if !reflect.DeepEqual(api.removeOpts, want) {
		t.Errorf("opts %+v", api.removeOpts)
	}
}

func TestRemoveAll(t *testing.T) {
	api := manageFixture()
	a, _, errb := newTestApp(api)
	if code := a.Run([]string{"rm", "--all"}); code != 1 || !strings.Contains(errb.String(), "confirmation required; use -y") {
		t.Errorf("code %d err %q", code, errb.String())
	}
	if len(api.removed) != 0 {
		t.Errorf("removed without confirmation: %v", api.removed)
	}

	a, out, _ := newTestApp(api)
	if code := a.Run([]string{"rm", "-y", "--all"}); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if !reflect.DeepEqual(api.removed, []string{"a1", "b1", "c1"}) {
		t.Errorf("removed %v", api.removed)
	}
	if !strings.Contains(out.String(), "Removed beta (beta)") {
		t.Errorf("out %q", out.String())
	}
	if api.listAll[len(api.listAll)-1] != true {
		t.Error("rm --all must include stopped containers")
	}

	api = manageFixture()
	api.failOp = map[string]bool{"b1": true}
	a, _, errb = newTestApp(api)
	if code := a.Run([]string{"rmv", "--all", "--yes"}); code != 1 {
		t.Errorf("exit %d", code)
	}
	if !reflect.DeepEqual(api.removed, []string{"a1", "c1"}) || !strings.Contains(errb.String(), "boom") {
		t.Errorf("removed %v err %q", api.removed, errb.String())
	}
}

func TestStopNoArgUsesWorkspace(t *testing.T) {
	ws, _ := filepath.EvalSymlinks(t.TempDir())
	if err := os.Mkdir(filepath.Join(ws, ".devcontainer"), 0o755); err != nil {
		t.Fatal(err)
	}
	api := &fakeDocker{containers: []container.Summary{summary("w1", "mine", ws, "running", "Up")}}
	a, out, _ := newTestApp(api)
	a.Getwd = func() (string, error) { return ws, nil }
	if code := a.Run([]string{"stop"}); code != 0 || !strings.HasPrefix(out.String(), "Stopped ") {
		t.Fatalf("code %d out %q", code, out.String())
	}

	api.containers = nil
	a, _, errb := newTestApp(api)
	a.Getwd = func() (string, error) { return ws, nil }
	if code := a.Run([]string{"rm"}); code != 1 || !strings.Contains(errb.String(), "no devcontainer found for "+ws) {
		t.Errorf("code %d err %q", code, errb.String())
	}
}

func TestStopByNameNeedsNoWorkspace(t *testing.T) {
	api := manageFixture()
	a, _, _ := newTestApp(api)
	a.Getwd = func() (string, error) { return "/nonexistent", nil }
	if code := a.Run([]string{"stop", "--all"}); code != 0 {
		t.Errorf("exit %d", code)
	}
}
