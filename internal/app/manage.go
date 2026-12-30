package app

import (
	"bufio"
	"context"
	"fmt"
	"strings"

	"github.com/docker/docker/api/types/container"
)

func (a *App) targetContainer(ctx context.Context, api DockerAPI, inv invocation) (devContainer, error) {
	cs, err := listDevContainers(ctx, api, true)
	if err != nil {
		return devContainer{}, err
	}
	if inv.name != "" {
		return lookupContainer(cs, inv.name)
	}
	ws, err := a.workspace(inv)
	if err != nil {
		return devContainer{}, err
	}
	c := findWorkspaceContainer(cs, ws)
	if c == nil {
		return devContainer{}, fmt.Errorf("no devcontainer found for %s", ws)
	}
	return *c, nil
}

func (a *App) runStop(ctx context.Context, api DockerAPI, inv invocation) error {
	if inv.all {
		cs, err := listDevContainers(ctx, api, false)
		if err != nil {
			return err
		}
		sortContainers(cs)
		var targets []devContainer
		for _, c := range cs {
			if c.running() {
				targets = append(targets, c)
			}
		}
		return a.eachContainer(targets, "stop", func(c devContainer) error {
			fmt.Fprintf(a.Stdout, "Stopping %s\n", c.display())
			return api.ContainerStop(ctx, c.ID, container.StopOptions{})
		})
	}

	c, err := a.targetContainer(ctx, api, inv)
	if err != nil {
		return err
	}
	if !c.running() {
		label := inv.name
		if label == "" {
			label = c.Name
		}
		return fmt.Errorf("%s is not running (status: %s)", label, c.Status)
	}
	if err := api.ContainerStop(ctx, c.ID, container.StopOptions{}); err != nil {
		return fmt.Errorf("stop %s: %w", c.display(), err)
	}
	fmt.Fprintf(a.Stdout, "Stopped %s\n", c.display())
	return nil
}

func (a *App) runRemove(ctx context.Context, api DockerAPI, inv invocation, volumes bool) error {
	opts := container.RemoveOptions{Force: true, RemoveVolumes: volumes}

	if inv.all {
		cs, err := listDevContainers(ctx, api, true)
		if err != nil {
			return err
		}
		if len(cs) == 0 {
			return nil
		}
		sortContainers(cs)
		if !inv.yes {
			ok, err := a.confirmRemove(cs)
			if err != nil {
				return err
			}
			if !ok {
				fmt.Fprintln(a.Stderr, "Aborted.")
				return nil
			}
		}
		return a.eachContainer(cs, "remove", func(c devContainer) error {
			if err := api.ContainerRemove(ctx, c.ID, opts); err != nil {
				return err
			}
			fmt.Fprintf(a.Stdout, "Removed %s\n", c.display())
			return nil
		})
	}

	c, err := a.targetContainer(ctx, api, inv)
	if err != nil {
		return err
	}
	if err := api.ContainerRemove(ctx, c.ID, opts); err != nil {
		return fmt.Errorf("remove %s: %w", c.display(), err)
	}
	fmt.Fprintf(a.Stdout, "Removed %s\n", c.display())
	return nil
}

func (a *App) confirmRemove(cs []devContainer) (bool, error) {
	if !isTerminal(a.Stdin) {
		return false, fmt.Errorf("confirmation required; use -y")
	}
	for _, c := range cs {
		fmt.Fprintf(a.Stderr, "  %s\n", c.display())
	}
	fmt.Fprintf(a.Stderr, "Remove %d devcontainer(s)? [y/N] ", len(cs))
	line, _ := bufio.NewReader(a.Stdin).ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true, nil
	}
	return false, nil
}

// Continues past failures; returns a silent exit 1 if any failed.
func (a *App) eachContainer(cs []devContainer, verb string, fn func(devContainer) error) error {
	failed := 0
	for _, c := range cs {
		if err := fn(c); err != nil {
			failed++
			fmt.Fprintf(a.Stderr, "dev: %s %s: %v\n", verb, c.display(), err)
		}
	}
	if failed > 0 {
		return &exitError{code: 1}
	}
	return nil
}
