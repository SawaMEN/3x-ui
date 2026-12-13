package olcrtc

import (
	"errors"
	"time"
)

// The preflight is intentionally read-only. It distinguishes stored quota
// eligibility from actual enforcement, which is not yet available natively.
type nativeMigrationReport struct {
	clients       int
	locations     int
	advanced      int
	limited       int
	inactive      int
	invalid       int
}

func (r nativeMigrationReport) ready() bool {
	return r.advanced == 0 && r.limited == 0 && r.invalid == 0
}

func inspectNativeMigration(d *roomDocument, now time.Time) (nativeMigrationReport, error) {
	var report nativeMigrationReport
	if d == nil {
		return report, errors.New("missing OlcRTC room document")
	}
	if _, _, err := d.clientRows(); err != nil {
		return report, err
	}
	for _, client := range d.config.Clients {
		report.clients++
		if len(client.Locations) == 0 {
			report.invalid++
		}
		q, err := evaluateNativeQuota(client.Quota, now)
		if err != nil {
			report.invalid++
		} else if !q.active() {
			report.inactive++
		}
		if client.Quota.SpeedMbps != 0 || client.Quota.TrafficGB != 0 || client.Quota.ExpiresAt != "" {
			report.limited++
		}
		for _, loc := range client.Locations {
			report.locations++
			if !SimpleLocation(loc) {
				report.advanced++
				continue
			}
			// A fixed absolute placeholder is used only for validation.
			// No files or processes are created by the preflight.
			if _, err := renderNativeRoom(loc, "/native-preflight"); err != nil {
				report.invalid++
			}
		}
	}
	return report, nil
}
