package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
)

type fakeDocker struct {
	mu         sync.Mutex
	containers []container.Summary
	stats      map[string]container.StatsResponse
	statsErr   map[string]bool
	failOp     map[string]bool
	stopped    []string
	removed    []string
	removeOpts []container.RemoveOptions
	listAll    []bool
	statsStrm  []bool
}

func (f *fakeDocker) ContainerList(_ context.Context, o container.ListOptions) ([]container.Summary, error) {
	f.listAll = append(f.listAll, o.All)
	var out []container.Summary
	for _, c := range f.containers {
		if o.All || c.State == "running" {
			out = append(out, c)
		}
	}
	return out, nil
}

func (f *fakeDocker) ContainerStats(_ context.Context, id string, stream bool) (container.StatsResponseReader, error) {
	f.statsStrm = append(f.statsStrm, stream)
	if f.statsErr[id] {
		return container.StatsResponseReader{}, errors.New("stats failed")
	}
	data, _ := json.Marshal(f.stats[id])
	return container.StatsResponseReader{Body: io.NopCloser(bytes.NewReader(data))}, nil
}

func (f *fakeDocker) ContainerStop(_ context.Context, id string, _ container.StopOptions) error {
	if f.failOp[id] {
		return errors.New("boom")
	}
	f.stopped = append(f.stopped, id)
	return nil
}

func (f *fakeDocker) ContainerRemove(_ context.Context, id string, o container.RemoveOptions) error {
	if f.failOp[id] {
		return errors.New("boom")
	}
	f.removed = append(f.removed, id)
	f.removeOpts = append(f.removeOpts, o)
	return nil
}

func TestCPUPercent(t *testing.T) {
	mk := func(total, preTotal, sys, preSys uint64, online uint32, percpu int) *container.StatsResponse {
		var s container.StatsResponse
		s.CPUStats.CPUUsage.TotalUsage = total
		s.PreCPUStats.CPUUsage.TotalUsage = preTotal
		s.CPUStats.SystemUsage = sys
		s.PreCPUStats.SystemUsage = preSys
		s.CPUStats.OnlineCPUs = online
		s.CPUStats.CPUUsage.PercpuUsage = make([]uint64, percpu)
		return &s
	}
	tests := []struct {
		name string
		s    *container.StatsResponse
		want float64
		fmt  string
	}{
		{"basic", mk(200, 100, 2000, 1000, 4, 0), 40, "40.00%"},
		{"percpu fallback", mk(200, 100, 2000, 1000, 0, 2), 20, "20.00%"},
		{"small", mk(1012, 1000, 10000, 0, 1, 0), 0.12, "0.12%"},
		{"zero cpu delta", mk(100, 100, 2000, 1000, 4, 0), 0, "0.00%"},
		{"negative system delta", mk(200, 100, 500, 1000, 4, 0), 0, "0.00%"},
		{"no previous sample", mk(200, 0, 0, 0, 4, 0), 0, "0.00%"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := cpuPercent(tt.s)
			if d := got - tt.want; d > 1e-9 || d < -1e-9 {
				t.Errorf("got %v, want %v", got, tt.want)
			}
			if f := formatCPU(tt.s); f != tt.fmt {
				t.Errorf("got %q, want %q", f, tt.fmt)
			}
		})
	}
}

func TestMemory(t *testing.T) {
	var s container.StatsResponse
	s.MemoryStats.Usage = 20 * 1024 * 1024
	s.MemoryStats.Limit = 2 * 1024 * 1024 * 1024
	s.MemoryStats.Stats = map[string]uint64{"inactive_file": 4 * 1024 * 1024} // cgroup v2
	if got := memoryUsage(&s); got != 16*1024*1024 {
		t.Errorf("v2: got %d", got)
	}
	s.MemoryStats.Stats = map[string]uint64{"total_inactive_file": 5 * 1024 * 1024, "inactive_file": 1} // cgroup v1
	if got := memoryUsage(&s); got != 15*1024*1024 {
		t.Errorf("v1: got %d", got)
	}
	s.MemoryStats.Stats = nil
	if got := memoryUsage(&s); got != 20*1024*1024 {
		t.Errorf("no stats: got %d", got)
	}
	s.MemoryStats.Stats = map[string]uint64{"inactive_file": 30 * 1024 * 1024} // larger than usage
	if got := memoryUsage(&s); got != 20*1024*1024 {
		t.Errorf("underflow guard: got %d", got)
	}

	s.MemoryStats.Usage = 15938355
	s.MemoryStats.Stats = nil
	s.MemoryStats.Limit = 2087354106
	if got := formatMemory(&s); got != "15.2MiB / 1.944GiB" {
		t.Errorf("got %q", got)
	}
	for in, want := range map[uint64]string{0: "0B", 512: "512B", 1024: "1KiB", 1536: "1.5KiB"} {
		if got := formatBytes(in); got != want {
			t.Errorf("formatBytes(%d) = %q, want %q", in, got, want)
		}
	}
}

func TestFormatAge(t *testing.T) {
	now := time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		ago  time.Duration
		want string
	}{
		{45*time.Minute + 20*time.Second, "45m"},
		{3*time.Hour + 12*time.Minute, "3h12m"},
		{2*24*time.Hour + 4*time.Hour + 10*time.Minute, "2d4h"},
		{20 * time.Second, "0m"},
	}
	for _, tt := range tests {
		if got := formatAge(now.Add(-tt.ago), now); got != tt.want {
			t.Errorf("%v: got %q, want %q", tt.ago, got, tt.want)
		}
	}
	if got := formatAge(time.Time{}, now); got != "" {
		t.Errorf("zero time: got %q", got)
	}
}

func newTestApp(api DockerAPI) (*App, *syncBuffer, *syncBuffer) {
	var out, errb syncBuffer
	a := &App{
		Stdin:    strings.NewReader(""),
		Stdout:   &out,
		Stderr:   &errb,
		Getenv:   func(string) string { return "" },
		Now:      func() time.Time { return time.Unix(1_000_000+3*3600+12*60, 0) },
		LookPath: func(string) (string, error) { return "/bin/devcontainer", nil },
		Connect:  func(context.Context) (DockerAPI, endpoint, error) { return api, endpoint{Host: "unix:///x"}, nil },
	}
	return a, &out, &errb
}

func summary(id, name, ws, state, status string) container.Summary {
	return container.Summary{
		ID: id, Names: []string{"/" + name}, State: state, Status: status, Created: 1_000_000,
		Labels: map[string]string{labelLocalFolder: ws},
	}
}

func TestPs(t *testing.T) {
	legacy := summary("l1", "legacy", "/src/alpha", "exited", "Exited (0) 1 hour ago")
	legacy.Labels = map[string]string{labelWorkspaceFolder: "/src/alpha"}
	nolabel := summary("n1", "plain", "", "running", "Up")
	nolabel.Labels = nil
	noCreated := summary("z1", "zeta", "/", "running", "Up 1 minute")
	noCreated.Created = 0

	var st container.StatsResponse
	st.CPUStats.CPUUsage.TotalUsage, st.PreCPUStats.CPUUsage.TotalUsage = 200, 100
	st.CPUStats.SystemUsage, st.PreCPUStats.SystemUsage = 2000, 1000
	st.CPUStats.OnlineCPUs = 1
	st.MemoryStats.Usage, st.MemoryStats.Limit = 1024*1024, 1024*1024*1024

	api := &fakeDocker{
		containers: []container.Summary{
			summary("b1", "beta-box", "/src/beta", "running", "Up 3 hours"),
			summary("a2", "alpha-2", "/src/alpha", "running", "Up 2 hours"),
			legacy, nolabel, noCreated,
		},
		stats:    map[string]container.StatsResponse{"b1": st},
		statsErr: map[string]bool{"a2": true},
	}
	a, out, _ := newTestApp(api)

	if code := a.Run([]string{"ps", "--all"}); code != 0 {
		t.Fatalf("exit %d", code)
	}
	lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
	want := []string{
		"REPOSITORY", "alpha ", "alpha ", "beta ", "zeta ", "4 devcontainer(s)",
	}
	if len(lines) != len(want) {
		t.Fatalf("got %d lines:\n%s", len(lines), out.String())
	}
	for i, prefix := range want {
		if !strings.HasPrefix(lines[i], prefix) {
			t.Errorf("line %d = %q, want prefix %q", i, lines[i], prefix)
		}
	}
	// alpha-2 (running, stats failing) sorts before the legacy "legacy" container.
	if !strings.Contains(lines[1], "Up 2 hours") || !strings.Contains(lines[2], "Exited") {
		t.Errorf("sort order wrong:\n%s", out.String())
	}
	if !strings.Contains(lines[3], "10.00%") || !strings.Contains(lines[3], "1MiB / 1GiB") || !strings.Contains(lines[3], "3h12m") {
		t.Errorf("beta line missing stats: %q", lines[3])
	}
	if strings.Contains(lines[1], "%") {
		t.Errorf("failed stats should leave cpu empty: %q", lines[1])
	}
	if !strings.Contains(lines[4], "zeta") || strings.HasSuffix(strings.TrimSpace(lines[4]), "m") {
		t.Errorf("zero creation time should leave age empty: %q", lines[4])
	}
	for _, s := range api.statsStrm {
		if s {
			t.Error("stats must use stream=false")
		}
	}
	if len(api.listAll) != 1 || !api.listAll[0] {
		t.Errorf("--all not passed to list: %v", api.listAll)
	}
}

func TestPsEmpty(t *testing.T) {
	a, out, _ := newTestApp(&fakeDocker{})
	if code := a.Run([]string{"ps"}); code != 0 {
		t.Fatalf("exit %d", code)
	}
	want := "REPOSITORY  STATUS  CPU  MEMORY  WORKSPACE  AGE\n0 devcontainer(s)\n"
	if out.String() != want {
		t.Errorf("got %q, want %q", out.String(), want)
	}
}

func TestPreflight(t *testing.T) {
	a, _, errb := newTestApp(&fakeDocker{})
	a.LookPath = func(string) (string, error) { return "", errors.New("nope") }
	if code := a.Run([]string{"ps"}); code != 1 || errb.String() != "dev: \"devcontainer\" not found in PATH\n" {
		t.Errorf("code %d, stderr %q", code, errb.String())
	}
	a, out, _ := newTestApp(&fakeDocker{})
	a.LookPath = func(string) (string, error) { return "", errors.New("nope") }
	if code := a.Run([]string{"--version"}); code != 0 || out.Len() == 0 {
		t.Errorf("--version should not need devcontainer: %d", code)
	}
	a, _, errb = newTestApp(&fakeDocker{})
	a.Connect = func(context.Context) (DockerAPI, endpoint, error) { return nil, endpoint{}, errors.New("unreachable") }
	if code := a.Run([]string{"ps"}); code != 1 || !strings.Contains(errb.String(), "dev: unreachable") {
		t.Errorf("code %d, stderr %q", code, errb.String())
	}
}

// os/exec writes child output from its own goroutine.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func (s *syncBuffer) Len() int { return len(s.String()) }
func (s *syncBuffer) Reset()   { s.mu.Lock(); s.b.Reset(); s.mu.Unlock() }
