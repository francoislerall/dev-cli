package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	featuresKey  = "additional-features"
	remoteEnvKey = "remote-env"
	mountsKey    = "mounts"
)

type userConfig struct {
	// Canonical JSON, "" when unset.
	AdditionalFeatures string
	// Sorted "NAME=VALUE" pairs.
	RemoteEnv []string
	// Sorted `devcontainer up --mount` specs.
	Mounts []string
}

// A missing file is not an error.
func loadUserConfig(path string) (userConfig, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return userConfig{}, nil
	}
	if err != nil {
		return userConfig{}, fmt.Errorf("read config %s: %w", path, err)
	}
	cfg, err := parseUserConfig(data)
	if err != nil {
		return userConfig{}, fmt.Errorf("invalid config %s: %w", path, err)
	}
	return cfg, nil
}

func parseUserConfig(data []byte) (userConfig, error) {
	var top map[string]json.RawMessage
	if err := decodeJSON(data, &top); err != nil {
		return userConfig{}, err
	}

	var keys []string
	for k := range top {
		if k != featuresKey && k != remoteEnvKey && k != mountsKey {
			keys = append(keys, k)
		}
	}
	if len(keys) > 0 {
		sort.Strings(keys)
		return userConfig{}, fmt.Errorf("unknown key %q (supported: %s, %s, %s)", keys[0], featuresKey, remoteEnvKey, mountsKey)
	}

	var cfg userConfig
	if raw, ok := top[featuresKey]; ok {
		var features map[string]any
		if err := decodeJSON(raw, &features); err != nil {
			return userConfig{}, fmt.Errorf("%s must be an object: %w", featuresKey, err)
		}
		if len(features) > 0 {
			cfg.AdditionalFeatures = canonicalJSON(features)
		}
	}
	if raw, ok := top[remoteEnvKey]; ok {
		var env map[string]string
		if err := decodeJSON(raw, &env); err != nil {
			return userConfig{}, fmt.Errorf("%s must be an object: %w", remoteEnvKey, err)
		}
		cfg.RemoteEnv = keyValuePairs(env)
	}
	if raw, ok := top[mountsKey]; ok {
		var mounts []string
		if err := decodeJSON(raw, &mounts); err != nil {
			return userConfig{}, fmt.Errorf("%s must be an array of strings: %w", mountsKey, err)
		}
		sort.Strings(mounts)
		if len(mounts) == 0 {
			mounts = nil
		}
		cfg.Mounts = mounts
	}
	return cfg, nil
}

func canonicalJSON(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	// encoding/json writes map keys in sorted order at every level.
	_ = enc.Encode(v)
	return strings.TrimRight(buf.String(), "\n")
}

var localEnvPattern = regexp.MustCompile(`\$\{localEnv:([^:}]+)(?::([^}]*))?\}`)

// Supports only ${localEnv:NAME[:default]}; default applies when NAME is unset
// or empty. $VAR and other ${...} forms stay unchanged.
func expandLocalEnv(s string, getenv func(string) string) string {
	return localEnvPattern.ReplaceAllStringFunc(s, func(m string) string {
		sub := localEnvPattern.FindStringSubmatch(m)
		if v := getenv(sub[1]); v != "" {
			return v
		}
		if len(sub) >= 3 {
			return sub[2]
		}
		return ""
	})
}

func expandRemoteEnv(remoteEnv []string, getenv func(string) string) []string {
	if len(remoteEnv) == 0 {
		return nil
	}
	out := make([]string, len(remoteEnv))
	for i, kv := range remoteEnv {
		name, value, _ := strings.Cut(kv, "=")
		out[i] = name + "=" + expandLocalEnv(value, getenv)
	}
	return out
}

func keyValuePairs(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = k + "=" + m[k]
	}
	return out
}

// Expands ~ only when it begins a path: at the start or after '=', ',' or ':',
// and followed by '/' or the end. ~user stays unchanged.
func expandHome(s, home string) string {
	if home == "" || !strings.Contains(s, "~") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + len(home))
	for i := 0; i < len(s); i++ {
		c := s[i]
		atPathStart := i == 0 || s[i-1] == '=' || s[i-1] == ',' || s[i-1] == ':'
		atPathEnd := i+1 == len(s) || s[i+1] == '/'
		if c == '~' && atPathStart && atPathEnd {
			b.WriteString(home)
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

func expandMount(spec, home string, getenv func(string) string) string {
	return expandHome(expandLocalEnv(spec, getenv), home)
}

func expandMounts(mounts []string, home string, getenv func(string) string) []string {
	if len(mounts) == 0 {
		return nil
	}
	out := make([]string, len(mounts))
	for i, m := range mounts {
		out[i] = expandMount(m, home, getenv)
	}
	return out
}

// Exactly one value; numbers kept verbatim.
func decodeJSON(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); err == nil {
		return errors.New("unexpected data after JSON value")
	}
	return nil
}

// Written by the devcontainer CLI on each `up`; hashing them would force
// spurious rebuilds.
var generatedConfigFiles = map[string]bool{
	"devcontainer-lock.json": true,
	".dev-up.log":            true,
}

// Hash input: features, remote-env pairs and mount specs (each NUL-terminated),
// then path NUL content NUL of each regular file under .devcontainer, sorted by
// slash path, generated files excepted.
func configHash(workspace, features string, remoteEnv, mounts []string) (string, error) {
	root := filepath.Join(workspace, ".devcontainer")
	var rels []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		if generatedConfigFiles[filepath.Base(rel)] {
			return nil
		}
		rels = append(rels, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("hash .devcontainer: %w", err)
	}
	sort.Strings(rels)

	var in bytes.Buffer
	in.WriteString(features)
	for _, kv := range remoteEnv {
		in.WriteString(kv)
		in.WriteByte(0)
	}
	for _, m := range mounts {
		in.WriteString(m)
		in.WriteByte(0)
	}
	for _, rel := range rels {
		content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return "", fmt.Errorf("hash .devcontainer: %w", err)
		}
		in.WriteString(rel)
		in.WriteByte(0)
		in.Write(content)
		in.WriteByte(0)
	}
	return hash8(in.String()), nil
}
