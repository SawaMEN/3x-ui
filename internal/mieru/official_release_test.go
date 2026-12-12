package mieru

import (
	"context"
	"os"
	"testing"

	"github.com/SawaMEN/3x-ui/v3/internal/clientlimit"
)

func TestOfficialMieruRejectsUnsupportedSpeedLimits(t *testing.T) {
	binary := os.Getenv("MIERU_TEST_BINARY")
	if binary == "" {
		t.Skip("requires official Mita release executable")
	}
	if err := clientlimit.CheckBrokerBinary(context.Background(), binary); err == nil {
		t.Fatal("official Mita unexpectedly claims private broker capability; review the release before changing the limit contract")
	}
}
