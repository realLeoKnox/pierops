package jsonrpc

import (
	"errors"
	"github.com/komari-monitor/komari/pkg/rpc"
	"testing"
)

func TestFilePolicyDenialHidesRootDetails(t *testing.T) {
	for _, msg := range []string{"file path is outside allowed roots", "file path must be absolute and inside an allowed root"} {
		out := fileOperationError(errors.New(msg))
		if out.Code != rpc.PermissionDenied || out.Message != "File operation not permitted" || out.Data != nil {
			t.Fatal("invalid policy response")
		}
	}
}
