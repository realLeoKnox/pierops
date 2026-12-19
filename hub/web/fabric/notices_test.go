package fabric

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/komari-monitor/komari/utils/messageSender"
)

func TestDeliveryStateDoesNotAssumeTimeoutIsRejection(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{nil, "accepted"},
		{fmt.Errorf("sender: %w", context.DeadlineExceeded), "unknown"},
		{context.Canceled, "unknown"},
		{messageSender.ErrDeliveryUnknown, "unknown"},
		{messageSender.ErrChannelChanged, "unavailable"},
		{errors.New("rejected"), "failed"},
	} {
		if got := deliveryState(context.Background(), tc.err); got != tc.want {
			t.Errorf("got %q want %q", got, tc.want)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if deliveryState(ctx, errors.New("interrupted")) != "unknown" {
		t.Fatal("cancelled call treated as certain")
	}
	if deliveryState(ctx, nil) != "accepted" {
		t.Fatal("channel success discarded")
	}
}
