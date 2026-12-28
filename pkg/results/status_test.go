package results

import (
	"bytes"
	"strings"
	"testing"

	"github.com/els0r/goProbe/v4/pkg/types"
	jsoniter "github.com/json-iterator/go"
	"github.com/stretchr/testify/require"
)

func TestStatus_HostJSON(t *testing.T) {
	tests := []struct {
		name   string
		status Status
		want   string
	}{
		{
			name:   "with host",
			status: Status{Code: types.StatusOK, Host: "edge-zrh-1"},
			want:   `{"code":"ok","host":"edge-zrh-1"}`,
		},
		{
			name:   "host omitted when empty",
			status: Status{Code: types.StatusError, Message: "connection refused"},
			want:   `{"code":"error","message":"connection refused"}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b, err := jsoniter.Marshal(tt.status)
			require.NoError(t, err)
			require.JSONEq(t, tt.want, string(b))

			var decoded Status
			require.NoError(t, jsoniter.Unmarshal(b, &decoded))
			require.Equal(t, tt.status, decoded)
		})
	}
}

func TestHostsStatuses_Print_ShowsHostIDAndHost(t *testing.T) {
	hs := HostsStatuses{
		"77ab01c4f5e": {Code: types.StatusError, Message: "connection refused", Host: "edge-fra-2"},
		"e27dee39203": {Code: types.StatusOK, Host: "edge-zrh-1"},
		"0unlabelled": {Code: types.StatusEmpty},
	}

	var buf bytes.Buffer
	require.NoError(t, hs.Print(&buf))

	lines := strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
	require.Len(t, lines, 4)
	require.Equal(t, []string{"#", "host_id", "host", "status", "message"}, strings.Fields(lines[0]))
	require.Equal(t, []string{"1", "0unlabelled", "empty"}, strings.Fields(lines[1]))
	require.Equal(t, []string{"2", "77ab01c4f5e", "edge-fra-2", "error", "connection", "refused"}, strings.Fields(lines[2]))
	require.Equal(t, []string{"3", "e27dee39203", "edge-zrh-1", "ok"}, strings.Fields(lines[3]))
}

func TestHostErrorLine(t *testing.T) {
	require.Equal(t, `Host 77ab01c4f5e (edge-fra-2) returned with error "error": connection refused`,
		HostErrorLine(HostStatus{HostID: "77ab01c4f5e", Status: Status{Code: types.StatusError, Message: "connection refused", Host: "edge-fra-2"}}))
	require.Equal(t, `Host 77ab01c4f5e returned with error "error": connection refused`,
		HostErrorLine(HostStatus{HostID: "77ab01c4f5e", Status: Status{Code: types.StatusError, Message: "connection refused"}}))
}

func TestResult_RejectionErr(t *testing.T) {
	tests := []struct {
		name   string
		result Result
		want   string
	}{
		{name: "no status", result: Result{}},
		{name: "ok without rows", result: Result{Status: Status{Code: types.StatusOK}}},
		{name: "empty", result: Result{Status: Status{Code: types.StatusEmpty, Message: ErrorNoResults.Error()}}},
		{name: "missing data", result: Result{Status: Status{Code: types.StatusMissingData, Message: ErrorDataMissing.Error()}}},
		{name: "rows", result: Result{Status: Status{Code: types.StatusError}, Rows: Rows{{}}}},
		{
			name:   "too many requests",
			result: Result{Status: Status{Code: types.StatusTooManyRequests, Message: "too many concurrent requests"}},
			want:   "query rejected: too many concurrent requests",
		},
		{
			name:   "no message",
			result: Result{Status: Status{Code: types.StatusTooManyRequests}},
			want:   "query rejected: too many requests",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.result.RejectionErr()
			if tt.want == "" {
				require.NoError(t, err)
				return
			}

			require.EqualError(t, err, tt.want)
		})
	}
}
