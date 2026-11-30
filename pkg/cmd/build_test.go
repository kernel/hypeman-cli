package cmd

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuildCommandReadsRegistryCredentials(t *testing.T) {
	for _, tt := range []struct {
		name        string
		credentials string
	}{
		{name: "from stdin", credentials: `{"registry.example":{"username":"builder","password":"test-token","expires_at":"2027-01-02T03:04:05Z"}}` + "\n"},
		{name: "empty object", credentials: "{}"},
		{name: "flag omitted"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			submissions := make(chan []string, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodPost && r.URL.Path == "/builds":
					if err := r.ParseMultipartForm(1 << 20); err != nil {
						http.Error(w, err.Error(), http.StatusBadRequest)
						return
					}
					select {
					case submissions <- r.MultipartForm.Value["registry_credentials"]:
					default:
						t.Error("unexpected duplicate build submission")
					}
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusAccepted)
					fmt.Fprint(w, `{"id":"build-id"}`)
				case r.Method == http.MethodGet && r.URL.Path == "/builds/build-id/events":
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, "data: {\"type\":\"status\",\"status\":\"ready\"}\n\n")
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			var debugLog bytes.Buffer
			originalWriter := log.Writer()
			log.SetOutput(&debugLog)
			t.Cleanup(func() { log.SetOutput(originalWriter) })

			originalReader := buildCmd.Reader
			buildCmd.Reader = strings.NewReader(tt.credentials)
			t.Cleanup(func() { buildCmd.Reader = originalReader })

			args := []string{"hypeman", "--base-url", server.URL, "--debug", "build", t.TempDir()}
			if tt.credentials != "" {
				args = append(args, "--registry-credentials-stdin")
			}
			require.NoError(t, Command.Run(context.Background(), args))
			require.Len(t, submissions, 1)
			if tt.credentials == "" {
				assert.Empty(t, <-submissions)
				assert.Contains(t, debugLog.String(), "Request Content:")
			} else {
				assert.Equal(t, []string{tt.credentials}, <-submissions)
				assert.Empty(t, debugLog.String(), "HTTP debug dumps can contain credentials")
			}
		})
	}
}

func TestReadBuildRegistryCredentialsRejectsInvalidInput(t *testing.T) {
	for _, input := range []string{"", "null", "[]", `{"registry.example": "sensitive input"`} {
		_, err := readBuildRegistryCredentials(strings.NewReader(input))
		require.EqualError(t, err, "--registry-credentials-stdin requires a valid JSON object")
	}

	_, err := readBuildRegistryCredentials(strings.NewReader(strings.Repeat("x", 65537)))
	require.ErrorContains(t, err, "at most 65536 characters")
}
