package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadUserConfig(t *testing.T) {
	dir := t.TempDir()
	tests := []struct {
		name       string
		content    *string
		want       string
		wantRemote []string
		wantMounts []string
		errMatch   string
	}{
		{name: "missing file"},
		{name: "no features key", content: ptr(`{}`)},
		{name: "empty map", content: ptr(`{"additional-features": {}}`)},
		{name: "null", content: ptr(`{"additional-features": null}`)},
		{
			name:    "sorted compact",
			content: ptr(`{ "additional-features": { "ghcr.io/b/f:1": {"z": 1, "a": [true, {"y": 2, "x": "<&>"}]}, "ghcr.io/a/f:1": {} } }`),
			want:    `{"ghcr.io/a/f:1":{},"ghcr.io/b/f:1":{"a":[true,{"x":"<&>","y":2}],"z":1}}`,
		},
		{name: "large number kept", content: ptr(`{"additional-features": {"f": {"n": 12345678901234567890}}}`), want: `{"f":{"n":12345678901234567890}}`},
		{name: "remote env object sorted", content: ptr(`{"remote-env": {"FOOFOO": "barbar", "FOO": "bar"}}`), wantRemote: []string{"FOO=bar", "FOOFOO=barbar"}},
		{name: "remote env empty", content: ptr(`{"remote-env": {}}`)},
		{name: "remote env null", content: ptr(`{"remote-env": null}`)},
		{
			name:       "features and remote env",
			content:    ptr(`{"additional-features": {"f": {}}, "remote-env": {"B": "2", "A": "1"}}`),
			want:       `{"f":{}}`,
			wantRemote: []string{"A=1", "B=2"},
		},
		{name: "malformed", content: ptr(`{"additional-features": `), errMatch: "invalid config"},
		{name: "unknown key", content: ptr(`{"remove-existing-container": true}`), errMatch: `unknown key "remove-existing-container"`},
		{name: "features not object", content: ptr(`{"additional-features": []}`), errMatch: "must be an object"},
		{name: "remote env not object", content: ptr(`{"remote-env": ["FOO=bar"]}`), errMatch: "must be an object"},
		{name: "remote env value not string", content: ptr(`{"remote-env": {"FOO": 1}}`), errMatch: "must be an object"},
		{
			name:       "mounts sorted",
			content:    ptr(`{"mounts": ["type=bind,source=~/.b,target=/b", "type=bind,source=~/.a,target=/a"]}`),
			wantMounts: []string{"type=bind,source=~/.a,target=/a", "type=bind,source=~/.b,target=/b"},
		},
		{name: "mounts empty", content: ptr(`{"mounts": []}`)},
		{name: "mounts null", content: ptr(`{"mounts": null}`)},
		{name: "mounts not array", content: ptr(`{"mounts": "x"}`), errMatch: "must be an array of strings"},
		{name: "mounts not strings", content: ptr(`{"mounts": [1]}`), errMatch: "must be an array of strings"},
		{name: "trailing data", content: ptr(`{} {}`), errMatch: "invalid config"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(dir, strings.ReplaceAll(tt.name, " ", "_")+".json")
			if tt.content != nil {
				writeFile(t, path, *tt.content)
			}
			cfg, err := loadUserConfig(path)
			if tt.errMatch != "" {
				if err == nil || !strings.Contains(err.Error(), tt.errMatch) {
					t.Fatalf("got err %v, want match %q", err, tt.errMatch)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if cfg.AdditionalFeatures != tt.want {
				t.Errorf("got %q, want %q", cfg.AdditionalFeatures, tt.want)
			}
			if !slicesEqual(cfg.RemoteEnv, tt.wantRemote) {
				t.Errorf("got remote-env %v, want %v", cfg.RemoteEnv, tt.wantRemote)
			}
			if !slicesEqual(cfg.Mounts, tt.wantMounts) {
				t.Errorf("got mounts %v, want %v", cfg.Mounts, tt.wantMounts)
			}
		})
	}
}

func slicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func ptr(s string) *string { return &s }

func TestExpandLocalEnv(t *testing.T) {
	getenv := func(k string) string {
		switch k {
		case "FOO":
			return "bar"
		case "EMPTY":
			return ""
		}
		return ""
	}
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "plain", in: "hello", want: "hello"},
		{name: "set", in: "${localEnv:FOO}", want: "bar"},
		{name: "unset", in: "${localEnv:NOPE}", want: ""},
		{name: "default unset", in: "${localEnv:NOPE:x}", want: "x"},
		{name: "default set", in: "${localEnv:FOO:x}", want: "bar"},
		{name: "default with colon", in: "${localEnv:NOPE:a:b:c}", want: "a:b:c"},
		{name: "empty falls back to default", in: "${localEnv:EMPTY:x}", want: "x"},
		{name: "embedded", in: "pre-${localEnv:FOO}-post", want: "pre-bar-post"},
		{name: "multiple", in: "${localEnv:FOO}${localEnv:NOPE:z}", want: "barz"},
		{name: "other vars untouched", in: "${containerEnv:PATH}:${localWorkspaceFolder}:$FOO", want: "${containerEnv:PATH}:${localWorkspaceFolder}:$FOO"},
		{name: "unknown localEnv left", in: "$${localEnv}", want: "$${localEnv}"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := expandLocalEnv(tt.in, getenv); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestExpandRemoteEnv(t *testing.T) {
	getenv := func(k string) string {
		if k == "FOO" {
			return "bar"
		}
		return ""
	}
	tests := []struct {
		name string
		in   []string
		want []string
	}{
		{name: "nil", in: nil, want: nil},
		{name: "empty", in: []string{}, want: nil},
		{name: "literal", in: []string{"A=1"}, want: []string{"A=1"}},
		{name: "localEnv", in: []string{"K=${localEnv:FOO}"}, want: []string{"K=bar"}},
		{name: "unset", in: []string{"K=${localEnv:NOPE}"}, want: []string{"K="}},
		{name: "default", in: []string{"K=${localEnv:NOPE:x}"}, want: []string{"K=x"}},
		{name: "other var untouched", in: []string{"K=${containerEnv:PATH}"}, want: []string{"K=${containerEnv:PATH}"}},
		{name: "value with equals", in: []string{"K=a=b"}, want: []string{"K=a=b"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := expandRemoteEnv(tt.in, getenv); !slicesEqual(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestExpandMount(t *testing.T) {
	getenv := func(k string) string {
		if k == "DEV_DIR" {
			return "/host/dev"
		}
		return ""
	}
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "literal", in: "type=bind,source=/a,target=/b", want: "type=bind,source=/a,target=/b"},
		{name: "tilde both sides", in: "type=bind,source=~/.config/AGENTS.md,target=~/.config/AGENTS.md", want: "type=bind,source=/home/u/.config/AGENTS.md,target=/home/u/.config/AGENTS.md"},
		{name: "bare tilde", in: "source=~", want: "source=/home/u"},
		{name: "tilde user untouched", in: "type=bind,source=~other/x,target=/x", want: "type=bind,source=~other/x,target=/x"},
		{name: "localEnv", in: "type=bind,source=${localEnv:DEV_DIR},target=/d", want: "type=bind,source=/host/dev,target=/d"},
		{name: "localEnv default", in: "type=bind,source=${localEnv:NOPE:/d},target=/d", want: "type=bind,source=/d,target=/d"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := expandMount(tt.in, "/home/u", getenv); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestExpandMounts(t *testing.T) {
	if got := expandMounts(nil, "/home/u", func(string) string { return "" }); got != nil {
		t.Errorf("nil input: got %v, want nil", got)
	}
	got := expandMounts([]string{"source=~", "source=${localEnv:X:/x}"}, "/home/u", func(k string) string {
		if k == "X" {
			return "/h"
		}
		return ""
	})
	want := []string{"source=/home/u", "source=/h"}
	if !slicesEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestConfigHash(t *testing.T) {
	newWS := func(files [][2]string) string {
		ws := t.TempDir()
		for _, f := range files {
			writeFile(t, filepath.Join(ws, ".devcontainer", filepath.FromSlash(f[0])), f[1])
		}
		return ws
	}
	base := [][2]string{{"devcontainer.json", `{"a":1}`}, {"sub/Dockerfile", "FROM x"}, {"a.sh", "echo"}}

	t.Run("layout", func(t *testing.T) {
		ws := newWS(base)
		got, err := configHash(ws, `{"f":{}}`, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		want := hash8(`{"f":{}}` + "a.sh\x00echo\x00" + "devcontainer.json\x00{\"a\":1}\x00" + "sub/Dockerfile\x00FROM x\x00")
		if got != want {
			t.Errorf("got %s, want %s", got, want)
		}
		if len(got) != 8 {
			t.Errorf("hash length %d", len(got))
		}
	})

	t.Run("remote env layout", func(t *testing.T) {
		ws := newWS(base)
		got, err := configHash(ws, `{"f":{}}`, []string{"A=1", "B=2"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		want := hash8(`{"f":{}}` + "A=1\x00B=2\x00" + "a.sh\x00echo\x00" + "devcontainer.json\x00{\"a\":1}\x00" + "sub/Dockerfile\x00FROM x\x00")
		if got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	})

	t.Run("mounts layout", func(t *testing.T) {
		ws := newWS(base)
		got, err := configHash(ws, `{"f":{}}`, nil, []string{"type=bind,source=/a,target=/a", "type=bind,source=/b,target=/b"})
		if err != nil {
			t.Fatal(err)
		}
		want := hash8(`{"f":{}}` + "type=bind,source=/a,target=/a\x00type=bind,source=/b,target=/b\x00" + "a.sh\x00echo\x00" + "devcontainer.json\x00{\"a\":1}\x00" + "sub/Dockerfile\x00FROM x\x00")
		if got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	})

	t.Run("deterministic and order independent", func(t *testing.T) {
		reversed := [][2]string{base[2], base[1], base[0]}
		h1, _ := configHash(newWS(base), "", nil, nil)
		h2, _ := configHash(newWS(base), "", nil, nil)
		h3, _ := configHash(newWS(reversed), "", nil, nil)
		if h1 != h2 || h1 != h3 {
			t.Errorf("hashes differ: %s %s %s", h1, h2, h3)
		}
	})

	t.Run("changes", func(t *testing.T) {
		ws := newWS(base)
		orig, _ := configHash(ws, "", nil, nil)

		if h, _ := configHash(ws, `{"f":{}}`, nil, nil); h == orig {
			t.Error("features change did not alter hash")
		}
		if h, _ := configHash(ws, "", []string{"FOO=bar"}, nil); h == orig {
			t.Error("remote-env change did not alter hash")
		}
		if h, _ := configHash(ws, "", nil, []string{"type=bind,source=/a,target=/a"}); h == orig {
			t.Error("mounts change did not alter hash")
		}
		writeFile(t, filepath.Join(ws, ".devcontainer", "a.sh"), "echo2")
		changed, _ := configHash(ws, "", nil, nil)
		if changed == orig {
			t.Error("content change did not alter hash")
		}
		writeFile(t, filepath.Join(ws, ".devcontainer", "new.txt"), "")
		added, _ := configHash(ws, "", nil, nil)
		if added == changed {
			t.Error("added file did not alter hash")
		}
	})

	t.Run("path and content boundaries differ", func(t *testing.T) {
		h1, _ := configHash(newWS([][2]string{{"a", "b"}}), "", nil, nil)
		h2, _ := configHash(newWS([][2]string{{"ab", ""}}), "", nil, nil)
		if h1 == h2 {
			t.Error("collision between path/content boundaries")
		}
	})

	t.Run("generated files ignored", func(t *testing.T) {
		ws := newWS(base)
		orig, _ := configHash(ws, "", nil, nil)
		writeFile(t, filepath.Join(ws, ".devcontainer", "devcontainer-lock.json"), `{"features":{}}`)
		writeFile(t, filepath.Join(ws, ".devcontainer", ".dev-up.log"), `[2026-01-01T00:00:00Z] success`)
		if h, _ := configHash(ws, "", nil, nil); h != orig {
			t.Errorf("generated files altered hash: got %s, want %s", h, orig)
		}
	})
}
