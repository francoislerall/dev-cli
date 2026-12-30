package app

import (
	"crypto/sha256"
	"encoding/hex"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/docker/docker/client"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func writeContext(t *testing.T, cfgDir, name, host string, skipTLS bool, tlsFiles ...string) {
	sum := sha256.Sum256([]byte(name))
	id := hex.EncodeToString(sum[:])
	skip := "false"
	if skipTLS {
		skip = "true"
	}
	writeFile(t, filepath.Join(cfgDir, "contexts", "meta", id, "meta.json"),
		`{"Name":"`+name+`","Metadata":{},"Endpoints":{"docker":{"Host":"`+host+`","SkipTLSVerify":`+skip+`}}}`)
	for _, f := range tlsFiles {
		writeFile(t, filepath.Join(cfgDir, "contexts", "tls", id, "docker", f), "x")
	}
}

func TestResolveEndpoint(t *testing.T) {
	home := t.TempDir()
	cfg := filepath.Join(home, ".docker")
	writeFile(t, filepath.Join(cfg, "config.json"), `{"currentContext":"remote"}`)
	writeContext(t, cfg, "remote", "tcp://10.0.0.5:2376", false, "ca.pem", "cert.pem", "key.pem")
	writeContext(t, cfg, "other", "unix:///run/other.sock", false)
	sum := sha256.Sum256([]byte("remote"))
	tlsDir := filepath.Join(cfg, "contexts", "tls", hex.EncodeToString(sum[:]), "docker")

	t.Run("DOCKER_HOST wins", func(t *testing.T) {
		ep, err := resolveEndpoint(env(map[string]string{"DOCKER_HOST": "tcp://1.2.3.4:2375", "DOCKER_CONTEXT": "other"}), home)
		if err != nil || ep.Host != "tcp://1.2.3.4:2375" || ep.TLS != nil {
			t.Errorf("got %+v, %v", ep, err)
		}
	})
	t.Run("DOCKER_CONTEXT over config", func(t *testing.T) {
		ep, err := resolveEndpoint(env(map[string]string{"DOCKER_CONTEXT": "other"}), home)
		if err != nil || ep.Host != "unix:///run/other.sock" || ep.TLS != nil {
			t.Errorf("got %+v, %v", ep, err)
		}
	})
	t.Run("current context with TLS", func(t *testing.T) {
		ep, err := resolveEndpoint(env(nil), home)
		if err != nil || ep.Host != "tcp://10.0.0.5:2376" || ep.TLS == nil {
			t.Fatalf("got %+v, %v", ep, err)
		}
		joined := strings.Join(ep.Env, " ")
		if !strings.Contains(joined, "DOCKER_TLS_VERIFY=1") || !strings.Contains(joined, "DOCKER_CERT_PATH="+tlsDir) {
			t.Errorf("env %v", ep.Env)
		}
	})
	t.Run("default context name", func(t *testing.T) {
		ep, err := resolveEndpoint(env(map[string]string{"DOCKER_CONTEXT": "default"}), home)
		if err != nil || ep.Host != client.DefaultDockerHost {
			t.Errorf("got %+v, %v", ep, err)
		}
	})
	t.Run("no config", func(t *testing.T) {
		ep, err := resolveEndpoint(env(nil), t.TempDir())
		if err != nil || ep.Host != client.DefaultDockerHost {
			t.Errorf("got %+v, %v", ep, err)
		}
	})
	t.Run("unknown context", func(t *testing.T) {
		if _, err := resolveEndpoint(env(map[string]string{"DOCKER_CONTEXT": "ghost"}), home); err == nil || !strings.Contains(err.Error(), `"ghost" not found`) {
			t.Errorf("got %v", err)
		}
	})
	t.Run("DOCKER_CONFIG", func(t *testing.T) {
		alt := t.TempDir()
		writeFile(t, filepath.Join(alt, "config.json"), `{"currentContext":"other"}`)
		writeContext(t, alt, "other", "unix:///alt.sock", false)
		ep, err := resolveEndpoint(env(map[string]string{"DOCKER_CONFIG": alt}), home)
		if err != nil || ep.Host != "unix:///alt.sock" {
			t.Errorf("got %+v, %v", ep, err)
		}
	})
}

func TestSubprocessEnv(t *testing.T) {
	ep := endpoint{Host: "tcp://h:1", Env: []string{"DOCKER_TLS_VERIFY=1"}}
	got := ep.subprocessEnv([]string{"A=1", "DOCKER_HOST=old", "DOCKER_CONTEXT=ctx", "DOCKER_TLS_VERIFY=0", "B=2"})
	want := []string{"A=1", "B=2", "DOCKER_HOST=tcp://h:1", "DOCKER_TLS_VERIFY=1"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestNewClientFromEndpoint(t *testing.T) {
	for _, host := range []string{"unix:///var/run/docker.sock", "tcp://127.0.0.1:2375"} {
		cli, err := endpoint{Host: host}.newClient()
		if err != nil {
			t.Errorf("%s: %v", host, err)
			continue
		}
		cli.Close()
	}
}

func TestConnectDockerAgainstFakeDaemon(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Skipf("unix sockets unavailable: %v", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/_ping", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("API-Version", "1.45")
		w.Header().Set("Content-Type", "text/plain")
		w.Write([]byte("OK"))
	})
	mux.HandleFunc("/v1.45/containers/json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`[{"Id":"abc","Names":["/web"],"State":"running","Status":"Up","Created":1,"Labels":{"devcontainer.local_folder":"/src/web"}},{"Id":"zzz","Names":["/db"],"Labels":{}}]`))
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	defer srv.Close()

	api, ep, err := connectDocker(t.Context(), env(map[string]string{"DOCKER_HOST": "unix://" + sock}), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if ep.Host != "unix://"+sock {
		t.Errorf("endpoint %+v", ep)
	}
	cs, err := listDevContainers(t.Context(), api, true)
	if err != nil || len(cs) != 1 || cs[0].Name != "web" || cs[0].Workspace != "/src/web" {
		t.Errorf("got %+v, %v", cs, err)
	}

	_, _, err = connectDocker(t.Context(), env(map[string]string{"DOCKER_HOST": "unix://" + sock + ".missing"}), t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "cannot reach Docker Engine") {
		t.Errorf("unreachable daemon error: %v", err)
	}
}
