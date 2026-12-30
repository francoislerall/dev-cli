package app

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/docker/cli/cli/connhelper"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
)

// DockerAPI is the subset of the Docker Engine API used by dev.
type DockerAPI interface {
	ContainerList(ctx context.Context, options container.ListOptions) ([]container.Summary, error)
	ContainerStats(ctx context.Context, containerID string, stream bool) (container.StatsResponseReader, error)
	ContainerStop(ctx context.Context, containerID string, options container.StopOptions) error
	ContainerRemove(ctx context.Context, containerID string, options container.RemoveOptions) error
}

const pingTimeout = 5 * time.Second

type tlsFiles struct {
	CA, Cert, Key string
	SkipVerify    bool
}

type endpoint struct {
	Host string
	TLS  *tlsFiles
	// TLS settings for devcontainer subprocesses; only set for context endpoints.
	Env []string
}

// Precedence: DOCKER_HOST, active Docker context, default local socket.
func resolveEndpoint(getenv func(string) string, home string) (endpoint, error) {
	configDir := getenv("DOCKER_CONFIG")
	if configDir == "" {
		configDir = filepath.Join(home, ".docker")
	}

	if host := getenv("DOCKER_HOST"); host != "" {
		ep := endpoint{Host: host}
		if getenv("DOCKER_TLS_VERIFY") != "" {
			certDir := getenv("DOCKER_CERT_PATH")
			if certDir == "" {
				certDir = configDir
			}
			ep.TLS = &tlsFiles{
				CA:   filepath.Join(certDir, "ca.pem"),
				Cert: filepath.Join(certDir, "cert.pem"),
				Key:  filepath.Join(certDir, "key.pem"),
			}
		}
		return ep, nil
	}

	name := getenv("DOCKER_CONTEXT")
	if name == "" {
		name = currentContext(configDir)
	}
	if name == "" || name == "default" {
		return endpoint{Host: client.DefaultDockerHost}, nil
	}
	return contextEndpoint(configDir, name)
}

func currentContext(configDir string) string {
	data, err := os.ReadFile(filepath.Join(configDir, "config.json"))
	if err != nil {
		return ""
	}
	var cfg struct {
		CurrentContext string `json:"currentContext"`
	}
	if json.Unmarshal(data, &cfg) != nil {
		return ""
	}
	return cfg.CurrentContext
}

func contextEndpoint(configDir, name string) (endpoint, error) {
	sum := sha256.Sum256([]byte(name))
	id := hex.EncodeToString(sum[:])

	data, err := os.ReadFile(filepath.Join(configDir, "contexts", "meta", id, "meta.json"))
	if err != nil {
		if os.IsNotExist(err) {
			return endpoint{}, fmt.Errorf("docker context %q not found", name)
		}
		return endpoint{}, fmt.Errorf("read docker context %q: %w", name, err)
	}
	var meta struct {
		Endpoints map[string]struct {
			Host          string `json:"Host"`
			SkipTLSVerify bool   `json:"SkipTLSVerify"`
		} `json:"Endpoints"`
	}
	if err := json.Unmarshal(data, &meta); err != nil {
		return endpoint{}, fmt.Errorf("parse docker context %q: %w", name, err)
	}
	dep, ok := meta.Endpoints["docker"]
	if !ok || dep.Host == "" {
		return endpoint{}, fmt.Errorf("docker context %q has no docker endpoint", name)
	}

	ep := endpoint{Host: dep.Host}
	tlsDir := filepath.Join(configDir, "contexts", "tls", id, "docker")
	files := &tlsFiles{
		CA:         filepath.Join(tlsDir, "ca.pem"),
		Cert:       filepath.Join(tlsDir, "cert.pem"),
		Key:        filepath.Join(tlsDir, "key.pem"),
		SkipVerify: dep.SkipTLSVerify,
	}
	hasFiles := false
	for _, f := range []string{files.CA, files.Cert, files.Key} {
		if _, err := os.Stat(f); err == nil {
			hasFiles = true
		}
	}
	if hasFiles || (dep.SkipTLSVerify && strings.HasPrefix(dep.Host, "tcp://")) {
		ep.TLS = files
		if files.SkipVerify {
			ep.Env = []string{"DOCKER_TLS=1"}
		} else {
			ep.Env = []string{"DOCKER_TLS_VERIFY=1"}
		}
		if hasFiles {
			ep.Env = append(ep.Env, "DOCKER_CERT_PATH="+tlsDir)
		}
	}
	return ep, nil
}

func (e endpoint) tlsConfig() (*tls.Config, error) {
	cfg := &tls.Config{InsecureSkipVerify: e.TLS.SkipVerify}
	if data, err := os.ReadFile(e.TLS.CA); err == nil {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(data) {
			return nil, fmt.Errorf("no certificates found in %s", e.TLS.CA)
		}
		cfg.RootCAs = pool
	}
	if _, err := os.Stat(e.TLS.Cert); err == nil {
		cert, err := tls.LoadX509KeyPair(e.TLS.Cert, e.TLS.Key)
		if err != nil {
			return nil, fmt.Errorf("load TLS client certificate: %w", err)
		}
		cfg.Certificates = []tls.Certificate{cert}
	}
	return cfg, nil
}

func (e endpoint) newClient() (*client.Client, error) {
	opts := []client.Opt{client.WithVersionFromEnv(), client.WithAPIVersionNegotiation()}

	switch {
	case strings.HasPrefix(e.Host, "ssh://"):
		helper, err := connhelper.GetConnectionHelper(e.Host)
		if err != nil {
			return nil, err
		}
		opts = append(opts,
			client.WithHTTPClient(&http.Client{Transport: &http.Transport{DialContext: helper.Dialer}}),
			client.WithHost(helper.Host),
			client.WithDialContext(helper.Dialer),
		)
	case e.TLS != nil:
		cfg, err := e.tlsConfig()
		if err != nil {
			return nil, err
		}
		opts = append(opts,
			client.WithHTTPClient(&http.Client{Transport: &http.Transport{TLSClientConfig: cfg}}),
			client.WithHost(e.Host),
		)
	default:
		opts = append(opts, client.WithHost(e.Host))
	}
	return client.NewClientWithOpts(opts...)
}

func connectDocker(ctx context.Context, getenv func(string) string, home string) (DockerAPI, endpoint, error) {
	ep, err := resolveEndpoint(getenv, home)
	if err != nil {
		return nil, endpoint{}, err
	}
	cli, err := ep.newClient()
	if err != nil {
		return nil, ep, fmt.Errorf("configure Docker client for %s: %w", ep.Host, err)
	}
	pctx, cancel := context.WithTimeout(ctx, pingTimeout)
	defer cancel()
	if _, err := cli.Ping(pctx); err != nil {
		cli.Close()
		return nil, ep, fmt.Errorf("cannot reach Docker Engine at %s (is Docker running?): %w", ep.Host, err)
	}
	return cli, ep, nil
}

func (e endpoint) subprocessEnv(environ []string) []string {
	drop := map[string]bool{"DOCKER_HOST": true, "DOCKER_CONTEXT": true}
	for _, kv := range e.Env {
		drop[strings.SplitN(kv, "=", 2)[0]] = true
	}
	out := make([]string, 0, len(environ)+len(e.Env)+1)
	for _, kv := range environ {
		if drop[strings.SplitN(kv, "=", 2)[0]] {
			continue
		}
		out = append(out, kv)
	}
	out = append(out, "DOCKER_HOST="+e.Host)
	return append(out, e.Env...)
}
