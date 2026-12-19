package cmd

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"github.com/urfave/cli/v3"
)

func TestStopForceRequest(t *testing.T) {
	for _, tt := range []struct {
		name     string
		flag     string
		wantBody string
	}{
		{name: "force", flag: "--force", wantBody: `{"force":true}`},
		{name: "default", wantBody: `{}`},
		{name: "explicit false", flag: "--force=false", wantBody: `{"force":false}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server, requests := newInstanceMutationServer(t, http.MethodPost, "/instances/vm-id/stop")
			args := []string{"hypeman", "--base-url", server.URL, "stop", "my-vm"}
			if tt.flag != "" {
				args = append(args, tt.flag)
			}
			require.NoError(t, runInstanceCommand(t, &stopCmd, args))
			require.Len(t, requests, 1)
			assert.JSONEq(t, tt.wantBody, <-requests)
		})
	}
}

func TestUpdateNetworkRequest(t *testing.T) {
	for _, tt := range []struct {
		name     string
		flags    []string
		wantBody string
	}{
		{name: "download", flags: []string{"--bandwidth-down", "1Gbps"}, wantBody: `{"network":{"bandwidth_download":"1Gbps"}}`},
		{name: "upload", flags: []string{"--bandwidth-up", "125MB/s"}, wantBody: `{"network":{"bandwidth_upload":"125MB/s"}}`},
		{name: "both", flags: []string{"--bandwidth-down", "1Gbps", "--bandwidth-up", "125MB/s"}, wantBody: `{"network":{"bandwidth_download":"1Gbps","bandwidth_upload":"125MB/s"}}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server, requests := newInstanceMutationServer(t, http.MethodPatch, "/instances/vm-id")
			args := append([]string{"hypeman", "--base-url", server.URL, "update", "network", "my-vm"}, tt.flags...)
			require.NoError(t, runInstanceCommand(t, &updateNetworkCmd, args))
			require.Len(t, requests, 1)
			assert.JSONEq(t, tt.wantBody, <-requests)
		})
	}
}

func TestUpdateNetworkRequiresBandwidth(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected API request: %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	}))
	defer server.Close()

	args := []string{"hypeman", "--base-url", server.URL, "update", "network", "my-vm"}
	require.ErrorContains(t, runInstanceCommand(t, &updateNetworkCmd, args), "at least one of --bandwidth-down or --bandwidth-up is required")
	require.ErrorContains(t, runInstanceCommand(t, &updateNetworkCmd, append(args, "--bandwidth-down", " ")), "--bandwidth-down requires a bandwidth limit")
}

func TestUpdateAutoStandbyRequest(t *testing.T) {
	for _, tt := range []struct {
		name     string
		flags    []string
		wantBody string
	}{
		{
			name:     "timeout change leaves enabled state and lists unchanged",
			flags:    []string{"--idle-timeout", "10m"},
			wantBody: `{"auto_standby":{"idle_timeout":"10m"}}`,
		},
		{
			name:     "disable without discarding settings",
			flags:    []string{"--enabled=false"},
			wantBody: `{"auto_standby":{"enabled":false}}`,
		},
		{
			name:     "re-enable with saved settings",
			flags:    []string{"--enabled"},
			wantBody: `{"auto_standby":{"enabled":true}}`,
		},
		{
			name:     "clear ports without altering CIDRs",
			flags:    []string{"--ignore-destination-port", ""},
			wantBody: `{"auto_standby":{"ignore_destination_ports":[]}}`,
		},
		{
			name:     "clear CIDRs without altering ports",
			flags:    []string{"--ignore-source-cidr", ""},
			wantBody: `{"auto_standby":{"ignore_source_cidrs":[]}}`,
		},
		{
			name:     "replace ignored ports",
			flags:    []string{"--ignore-destination-port", "22", "--ignore-destination-port", "9000"},
			wantBody: `{"auto_standby":{"ignore_destination_ports":[22,9000]}}`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server, requests := newInstanceMutationServer(t, http.MethodPatch, "/instances/vm-id")
			args := append([]string{"hypeman", "--base-url", server.URL, "update", "auto-standby", "my-vm"}, tt.flags...)
			require.NoError(t, runInstanceCommand(t, &updateAutoStandbyCmd, args))
			require.Len(t, requests, 1)
			assert.JSONEq(t, tt.wantBody, <-requests)
		})
	}
}

func TestRunOmitsUnspecifiedAutoStandbyEnabled(t *testing.T) {
	server, requests := newInstanceMutationServer(t, http.MethodPost, "/instances")
	args := []string{"hypeman", "--base-url", server.URL, "run", "--name", "my-vm", "--auto-standby-idle-timeout", "10m", "test-image"}
	require.NoError(t, runInstanceCommand(t, &runCmd, args))
	require.Len(t, requests, 1)
	assert.JSONEq(t, `{"idle_timeout":"10m"}`, gjson.Get(<-requests, "auto_standby").Raw)
}

func TestRunUsesServerResourceDefaultsUnlessOverridden(t *testing.T) {
	for _, tt := range []struct {
		name     string
		flags    []string
		platform string
		want     map[string]string
	}{
		{
			name:     "macOS uses image defaults without an overlay",
			flags:    []string{"--platform", "darwin/arm64", "--hypervisor", "vz"},
			platform: "darwin/arm64",
		},
		{
			name:     "explicit Linux resource settings",
			flags:    []string{"--platform", "linux/amd64", "--memory", "8GB", "--cpus", "4", "--overlay-size", "20GB"},
			platform: "linux/amd64",
			want:     map[string]string{"size": `"8GB"`, "vcpus": "4", "overlay_size": `"20GB"`},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server, requests := newInstanceMutationServer(t, http.MethodPost, "/instances")
			args := append([]string{"hypeman", "--base-url", server.URL, "run", "--name", "my-vm"}, tt.flags...)
			require.NoError(t, runInstanceCommand(t, &runCmd, append(args, "test-image")))
			require.Len(t, requests, 1)
			body := gjson.Parse(<-requests)
			assert.Equal(t, tt.platform, body.Get("platform").String())
			for _, field := range []string{"size", "vcpus", "overlay_size"} {
				assert.Equal(t, tt.want[field], body.Get(field).Raw, "request field %s", field)
			}
		})
	}
}

func TestLogsWithSwtpmSource(t *testing.T) {
	queries := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/instances":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `[{"id":"vm-id","name":"my-vm"}]`)
		case r.Method == http.MethodGet && r.URL.Path == "/instances/vm-id/logs":
			select {
			case queries <- r.URL.Query().Get("source"):
			default:
				t.Error("unexpected duplicate logs request")
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: \"test log line\"\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	args := []string{"hypeman", "--base-url", server.URL, "logs", "--source", "swtpm", "my-vm"}
	require.NoError(t, runInstanceCommand(t, &logsCmd, args))
	require.Len(t, queries, 1)
	assert.Equal(t, "swtpm", <-queries)
}

// urfave/cli keeps a flag's IsSet state across calls to Run. Copy the original
// flag definitions so every invocation starts with fresh optional flags.
func runInstanceCommand(t *testing.T, cmd *cli.Command, args []string) error {
	t.Helper()
	original := cmd.Flags
	flags := make([]cli.Flag, 0, len(original))
	for _, flag := range original {
		switch f := flag.(type) {
		case *cli.BoolFlag:
			copy := *f
			flags = append(flags, &copy)
		case *cli.StringFlag:
			copy := *f
			flags = append(flags, &copy)
		case *cli.StringSliceFlag:
			copy := *f
			flags = append(flags, &copy)
		case *cli.IntFlag:
			copy := *f
			flags = append(flags, &copy)
		default:
			t.Fatalf("cannot copy flag type %T", f)
		}
	}
	cmd.Flags = flags
	defer func() { cmd.Flags = original }()
	return Command.Run(context.Background(), args)
}

func newInstanceMutationServer(t *testing.T, method, path string) (*httptest.Server, <-chan string) {
	t.Helper()
	requests := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/instances":
			fmt.Fprint(w, `[{"id":"vm-id","name":"my-vm"}]`)
		case r.Method == http.MethodGet && r.URL.Path == "/images/test-image":
			fmt.Fprint(w, `{"name":"test-image","status":"ready"}`)
		case r.Method == method && r.URL.Path == path:
			body, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			select {
			case requests <- string(body):
			default:
				t.Error("unexpected duplicate instance mutation")
			}
			fmt.Fprint(w, `{"id":"vm-id","name":"my-vm","state":"Stopped"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server, requests
}
