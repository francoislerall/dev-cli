package app

import (
	"context"
	"encoding/json"
	"fmt"
	"text/tabwriter"
	"time"

	"github.com/docker/docker/api/types/container"
)

func cpuPercent(s *container.StatsResponse) float64 {
	cpuDelta := float64(s.CPUStats.CPUUsage.TotalUsage) - float64(s.PreCPUStats.CPUUsage.TotalUsage)
	systemDelta := float64(s.CPUStats.SystemUsage) - float64(s.PreCPUStats.SystemUsage)
	if cpuDelta <= 0 || systemDelta <= 0 {
		return 0
	}
	online := float64(s.CPUStats.OnlineCPUs)
	if online == 0 {
		online = float64(len(s.CPUStats.CPUUsage.PercpuUsage))
	}
	return cpuDelta / systemDelta * online * 100
}

// Excludes page cache: inactive_file (cgroup v2), total_inactive_file (v1).
func memoryUsage(s *container.StatsResponse) uint64 {
	usage := s.MemoryStats.Usage
	cache, ok := s.MemoryStats.Stats["total_inactive_file"]
	if !ok {
		cache = s.MemoryStats.Stats["inactive_file"]
	}
	if cache < usage {
		return usage - cache
	}
	return usage
}

func formatBytes(b uint64) string {
	units := []string{"B", "KiB", "MiB", "GiB", "TiB", "PiB"}
	v := float64(b)
	i := 0
	for v >= 1024 && i < len(units)-1 {
		v /= 1024
		i++
	}
	return fmt.Sprintf("%.4g%s", v, units[i])
}

func formatCPU(s *container.StatsResponse) string {
	return fmt.Sprintf("%.2f%%", cpuPercent(s))
}

func formatMemory(s *container.StatsResponse) string {
	return formatBytes(memoryUsage(s)) + " / " + formatBytes(s.MemoryStats.Limit)
}

func formatAge(created, now time.Time) string {
	if created.IsZero() {
		return ""
	}
	d := now.Sub(created).Round(time.Minute)
	if d < 0 {
		d = 0
	}
	minutes := int64(d / time.Minute)
	switch {
	case minutes < 60:
		return fmt.Sprintf("%dm", minutes)
	case minutes < 24*60:
		return fmt.Sprintf("%dh%dm", minutes/60, minutes%60)
	default:
		return fmt.Sprintf("%dd%dh", minutes/(24*60), minutes%(24*60)/60)
	}
}

// Previous-CPU data is only populated with stream=false, not one-shot.
func containerStats(ctx context.Context, api DockerAPI, id string) (*container.StatsResponse, error) {
	r, err := api.ContainerStats(ctx, id, false)
	if err != nil {
		return nil, err
	}
	defer r.Body.Close()
	var s container.StatsResponse
	if err := json.NewDecoder(r.Body).Decode(&s); err != nil {
		return nil, err
	}
	return &s, nil
}

func (a *App) runPs(ctx context.Context, api DockerAPI, all bool) error {
	cs, err := listDevContainers(ctx, api, all)
	if err != nil {
		return err
	}
	sortContainers(cs)

	tw := tabwriter.NewWriter(a.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "REPOSITORY\tSTATUS\tCPU\tMEMORY\tWORKSPACE\tAGE")
	now := a.Now()
	for _, c := range cs {
		var cpu, mem string
		if c.running() {
			if s, err := containerStats(ctx, api, c.ID); err == nil {
				cpu, mem = formatCPU(s), formatMemory(s)
			}
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n",
			c.repository(), c.Status, cpu, mem, c.Workspace, formatAge(c.Created, now))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	fmt.Fprintf(a.Stdout, "%d devcontainer(s)\n", len(cs))
	return nil
}
