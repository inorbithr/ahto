package protocol

import (
	"encoding/json"
	"strings"
	"testing"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// reasonOf is the ErrorInfo reason of a gRPC status, "" when it has none.
func reasonOf(err error) string {
	for _, d := range status.Convert(err).Details() {
		if info, ok := d.(*errdetails.ErrorInfo); ok {
			return info.GetReason()
		}
	}
	return ""
}

// Each permission_denied refusal of a write carries its own ErrorInfo reason on gRPC and in
// the problem JSON (REST, and the MCP tool error text, which is that same JSON); the message
// is unchanged; a permission_denied of another cause has none (issue 1387, 2026-12-10).
func TestRefusalReasons(t *testing.T) {
	other := status.Error(codes.PermissionDenied, "not for you")
	for _, tc := range []struct {
		name string
		err  error
		want string
		text string
	}{
		{"remote write", errRemoteWrite, ReasonRemoteWrite, "every write needs the gateway's write token"},
		{"write token", errWriteToken, ReasonWriteToken, "needs the gateway's write token"},
		{"write token invalid", errWriteTokenInvalid, ReasonWriteTokenInvalid, "is not this gateway's"},
		{"folder on remote", ReasonStatus(codes.PermissionDenied, ReasonFolderOnRemote, "a folder", nil), ReasonFolderOnRemote, "a folder"},
		{"unrelated", other, "", "not for you"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := reasonOf(tc.err); got != tc.want {
				t.Errorf("gRPC reason = %q, want %q", got, tc.want)
			}
			if status.Code(tc.err) != codes.PermissionDenied || !strings.Contains(status.Convert(tc.err).Message(), tc.text) {
				t.Errorf("code or message changed: %v", tc.err)
			}
			p := FromError(tc.err)
			var body struct {
				Code    string `json:"code"`
				Details []struct {
					Reason string `json:"reason"`
					Domain string `json:"domain"`
				} `json:"details"`
			}
			if err := json.Unmarshal(p.JSON(), &body); err != nil {
				t.Fatal(err)
			}
			if body.Code != "permission_denied" || p.Status != 403 {
				t.Errorf("problem = %d %s", p.Status, body.Code)
			}
			if tc.want == "" {
				if len(body.Details) != 0 {
					t.Errorf("an unrelated refusal has details: %s", p.JSON())
				}
				return
			}
			if len(body.Details) != 1 || body.Details[0].Reason != tc.want || body.Details[0].Domain != ErrorDomain {
				t.Errorf("problem details = %s, want reason %s", p.JSON(), tc.want)
			}
		})
	}
}
