package app

import (
	"strings"
	"testing"
)

func TestLookupContainer(t *testing.T) {
	cs := []devContainer{
		{ID: "aaa111", Name: "web", Workspace: "/src/web"},
		{ID: "bbb222", Name: "api-1", Workspace: "/src/api"},
		{ID: "bbb333", Name: "api-2", Workspace: "/other/api"},
		{ID: "ccc444", Name: "api", Workspace: "/src/something"},
		{ID: "ddd555", Name: "dup", Workspace: "/x/dup"},
		{ID: "ddd555", Name: "dup", Workspace: "/x/dup"},
	}
	tests := []struct {
		name    string
		query   string
		wantID  string
		wantErr string
	}{
		{"exact name", "web", "aaa111", ""},
		{"full id", "bbb222", "bbb222", ""},
		{"exact name beats basename", "api", "ccc444", ""},
		{"basename unique", "something", "ccc444", ""},
		{"id prefix", "aaa", "aaa111", ""},
		{"id prefix ambiguous", "bbb", "", "matches multiple"},
		{"basename shared by two", "dup", "ddd555", ""},
		{"no match", "nope", "", `no devcontainer found matching "nope"`},
		{"empty name does not prefix match", "", "", `no devcontainer found matching ""`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := lookupContainer(cs, tt.query)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("got err %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.ID != tt.wantID {
				t.Errorf("got %s, want %s", got.ID, tt.wantID)
			}
		})
	}
}

func TestLookupBasenameTier(t *testing.T) {
	cs := []devContainer{
		{ID: "1", Name: "one", Workspace: "/a/app"},
		{ID: "2", Name: "two", Workspace: "/b/app"},
	}
	if _, err := lookupContainer(cs, "app"); err == nil || !strings.Contains(err.Error(), "matches multiple") {
		t.Errorf("expected ambiguity, got %v", err)
	}
	if got, err := lookupContainer(cs, "two"); err != nil || got.ID != "2" {
		t.Errorf("got %v %v", got, err)
	}
}

func TestFindWorkspaceContainer(t *testing.T) {
	cs := []devContainer{
		{ID: "old", Workspace: "/w", State: "exited"},
		{ID: "run", Workspace: "/w", State: "running"},
		{ID: "x", Workspace: "/other", State: "running"},
	}
	if c := findWorkspaceContainer(cs, "/w"); c == nil || c.ID != "run" {
		t.Errorf("got %v", c)
	}
	if c := findWorkspaceContainer(cs, "/none"); c != nil {
		t.Errorf("got %v", c)
	}
}
