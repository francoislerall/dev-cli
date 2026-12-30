package app

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/docker/docker/api/types/container"
)

const (
	labelLocalFolder     = "devcontainer.local_folder"
	labelWorkspaceFolder = "devcontainer.workspace_folder" // legacy
)

type devContainer struct {
	ID        string
	Name      string
	Workspace string
	State     string
	Status    string
	Created   time.Time
}

func (c devContainer) running() bool { return c.State == "running" }

func (c devContainer) repository() string {
	base := filepath.Base(c.Workspace)
	if base == "." || base == string(filepath.Separator) || base == "" {
		return c.Name
	}
	return base
}

func (c devContainer) display() string {
	return fmt.Sprintf("%s (%s)", c.repository(), c.Name)
}

func containerName(names []string) string {
	for _, n := range names {
		n = strings.TrimPrefix(n, "/")
		if !strings.Contains(n, "/") {
			return n
		}
	}
	if len(names) > 0 {
		return strings.TrimPrefix(names[0], "/")
	}
	return ""
}

func toDevContainer(s container.Summary) (devContainer, bool) {
	ws := s.Labels[labelLocalFolder]
	if ws == "" {
		ws = s.Labels[labelWorkspaceFolder]
	}
	if ws == "" {
		return devContainer{}, false
	}
	c := devContainer{
		ID:        s.ID,
		Name:      containerName(s.Names),
		Workspace: ws,
		State:     s.State,
		Status:    s.Status,
	}
	if s.Created > 0 {
		c.Created = time.Unix(s.Created, 0)
	}
	return c, true
}

func listDevContainers(ctx context.Context, api DockerAPI, all bool) ([]devContainer, error) {
	summaries, err := api.ContainerList(ctx, container.ListOptions{All: all})
	if err != nil {
		return nil, fmt.Errorf("list containers: %w", err)
	}
	seen := make(map[string]bool, len(summaries))
	var out []devContainer
	for _, s := range summaries {
		c, ok := toDevContainer(s)
		if !ok || seen[c.ID] {
			continue
		}
		seen[c.ID] = true
		out = append(out, c)
	}
	return out, nil
}

func sortContainers(cs []devContainer) {
	sort.SliceStable(cs, func(i, j int) bool {
		ri, rj := cs[i].repository(), cs[j].repository()
		if ri != rj {
			return ri < rj
		}
		return cs[i].Name < cs[j].Name
	})
}

// Running containers win over stopped ones, then the most recently created.
func findWorkspaceContainer(cs []devContainer, workspace string) *devContainer {
	var best *devContainer
	for i := range cs {
		c := &cs[i]
		if c.Workspace != workspace {
			continue
		}
		if best == nil ||
			(c.running() && !best.running()) ||
			(c.running() == best.running() && c.Created.After(best.Created)) {
			best = c
		}
	}
	return best
}

// First tier with any match wins:
//  1. exact name or full ID
//  2. workspace basename or ID prefix
func lookupContainer(cs []devContainer, name string) (devContainer, error) {
	var exact, loose []devContainer
	seen := map[string]bool{}
	for _, c := range cs {
		if seen[c.ID] {
			continue
		}
		seen[c.ID] = true
		if c.Name == name || c.ID == name {
			exact = append(exact, c)
		}
		if filepath.Base(c.Workspace) == name || (name != "" && strings.HasPrefix(c.ID, name)) {
			loose = append(loose, c)
		}
	}
	matches := exact
	if len(matches) == 0 {
		matches = loose
	}
	switch len(matches) {
	case 0:
		return devContainer{}, fmt.Errorf("no devcontainer found matching %q", name)
	case 1:
		return matches[0], nil
	default:
		return devContainer{}, fmt.Errorf("%q matches multiple devcontainers; use the full container name or ID", name)
	}
}
