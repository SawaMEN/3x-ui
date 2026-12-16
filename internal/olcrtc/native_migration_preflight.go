package olcrtc

import (
	"bytes"
	"encoding/json"
	"errors"
	"time"
)

var (
	errMigrationClientList     = errors.New("OlcRTC configuration has no explicit client list")
	errMigrationLegacyLayout   = errors.New("legacy OlcRTC location layout requires migration support")
	errMigrationNativeMetadata = errors.New("migration source already contains native accounting metadata")
)

// The preflight is intentionally read-only. It distinguishes stored quota
// eligibility from actual enforcement, which is not yet available natively.
type nativeMigrationReport struct {
	clients   int
	locations int
	advanced  int
	limited   int
	speed     int
	traffic   int
	expiry    int
	inactive  int
	invalid   int
}

func (r nativeMigrationReport) ready() bool {
	return r.advanced == 0 && r.limited == 0 && r.invalid == 0
}

func inspectNativeMigration(d *roomDocument, now time.Time) (nativeMigrationReport, error) {
	var report nativeMigrationReport
	if d == nil {
		return report, errors.New("missing OlcRTC room document")
	}
	// An absent or null client list is not proof of an empty installation.
	// Older configurations may store rooms outside the client list.
	raw, exists := d.fields["clients"]
	if !exists || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return report, errMigrationClientList
	}
	if raw := d.fields["locations"]; len(raw) != 0 {
		var legacy []json.RawMessage
		if err := json.Unmarshal(raw, &legacy); err != nil || len(legacy) != 0 {
			return report, errMigrationLegacyLayout
		}
	}
	if _, _, err := d.clientRows(); err != nil {
		return report, err
	}
	for _, client := range d.config.Clients {
		report.clients++
		if len(client.Locations) == 0 || duplicateNativeLocation(client.Locations) {
			report.invalid++
		}
		q, err := evaluateNativeQuota(client.Quota, now)
		if err != nil {
			report.invalid++
		} else if !q.active() || client.Disabled {
			report.inactive++
		}
		if client.Quota.SpeedMbps != 0 {
			report.speed++
		}
		if client.Quota.TrafficGB != 0 {
			report.traffic++
		}
		if client.Quota.ExpiresAt != "" {
			report.expiry++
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

// inspectLegacyMigration applies the same source checks to both the panel
// preview and migration staging. Native checkpoints cannot be imported as
// legacy data because their counter baseline would be ambiguous.
func inspectLegacyMigration(d *roomDocument, now time.Time) (nativeMigrationReport, error) {
	report, err := inspectNativeMigration(d, now)
	if err != nil {
		return report, err
	}
	if _, ok := d.fields[nativeUsageField]; ok {
		return report, errMigrationNativeMetadata
	}
	if _, ok := d.fields[nativeUsageArchiveField]; ok {
		return report, errMigrationNativeMetadata
	}
	if _, ok := d.fields[nativeUsageSourceField]; ok {
		return report, errMigrationNativeMetadata
	}
	return report, nil
}

// MigrationCheck is a sanitized configuration-only assessment. It never
// reports that an automatic cutover is available.
type MigrationCheck struct {
	Reason           string             `json:"reason,omitempty"`
	Available        bool               `json:"available"`
	ConfigCompatible bool               `json:"configCompatible"`
	Clients          int                `json:"clients"`
	Locations        int                `json:"locations"`
	Advanced         int                `json:"advanced"`
	Limited          int                `json:"limited"`
	Speed            int                `json:"speed"`
	Traffic          int                `json:"traffic"`
	Expiry           int                `json:"expiry"`
	Inactive         int                `json:"inactive"`
	Invalid          int                `json:"invalid"`
	CopyState        MigrationCopyState `json:"copyState,omitempty"`
}

func readMigrationCheck() *MigrationCheck {
	if err := beginClientOperation(); err != nil {
		return nil
	}
	defer operationMu.RUnlock()
	doc, err := loadRoomDocument(configPath)
	if err != nil {
		return &MigrationCheck{Reason: "sourceUnavailable"}
	}
	result := migrationCheckForDocument(doc, time.Now())
	if result.Available {
		result.ConfigCompatible = nativeMigrationCanActivate(doc)
	}
	if result.Available && result.Invalid == 0 {
		result.CopyState = readMigrationCopyState(configPath, migrationPreparationRoot, doc)
	}
	return result
}

// Return only stable diagnostic codes, never raw errors or file contents.
func migrationCheckForDocument(doc *roomDocument, now time.Time) *MigrationCheck {
	report, err := inspectLegacyMigration(doc, now)
	if err != nil {
		reason := "invalidConfiguration"
		switch {
		case errors.Is(err, errMigrationClientList), errors.Is(err, errMigrationLegacyLayout):
			reason = "legacyLayout"
		case errors.Is(err, errMigrationNativeMetadata):
			reason = "nativeMetadata"
		}
		return &MigrationCheck{Reason: reason}
	}
	return &MigrationCheck{
		Available: true, ConfigCompatible: report.ready(),
		Clients: report.clients, Locations: report.locations,
		Advanced: report.advanced, Limited: report.limited,
		Speed: report.speed, Traffic: report.traffic, Expiry: report.expiry,
		Inactive: report.inactive, Invalid: report.invalid,
	}
}
