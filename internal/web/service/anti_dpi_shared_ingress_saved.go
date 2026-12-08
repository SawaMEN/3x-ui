package service

import (
	"encoding/json"
	"fmt"
	"sync"

	"github.com/SawaMEN/3x-ui/v3/internal/database"
	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
	"gorm.io/gorm"
)

const sharedIngressDraftKey = "sharedIngressDraftV1"

var sharedIngressDraftMu sync.Mutex

// A saved draft reserves TCP ports in panel inbound conflict checks only.
// It is not a runtime or a promise that an operating system socket is bound.
type SharedIngressDraft struct {
	Groups []SharedIngressRequest `json:"groups"`
}

func readSharedIngressDraft(db *gorm.DB) (SharedIngressDraft, error) {
	out := SharedIngressDraft{Groups: []SharedIngressRequest{}}
	var setting model.Setting
	err := db.Where("key = ?", sharedIngressDraftKey).First(&setting).Error
	if database.IsNotFound(err) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal([]byte(setting.Value), &out); err != nil {
		return out, err
	}
	for _, group := range out.Groups {
		if group.Port == nil || *group.Port < 1 || *group.Port > 65535 {
			return out, fmt.Errorf("invalid stored shared ingress port")
		}
	}
	return out, nil
}

func GetSharedIngressDraft() (SharedIngressDraft, error) {
	db := database.GetDB()
	if db == nil {
		return SharedIngressDraft{}, fmt.Errorf("database unavailable")
	}
	return readSharedIngressDraft(db)
}

func sharedIngressReservedPort(db *gorm.DB, spans []listenerSpan) (*portConflictDetail, error) {
	draft, err := readSharedIngressDraft(db)
	if err != nil {
		return nil, err
	}
	for _, group := range draft.Groups {
		port := *group.Port
		if overlap, _ := spansOverlap(spans, []listenerSpan{{port, port, transportTCP}}); overlap > 0 {
			return &portConflictDetail{Tag: "shared ingress draft", Listen: "", Port: overlap, Transports: transportTCP}, nil
		}
	}
	return nil, nil
}

// Save the complete draft atomically. Replacing it releases old reservations.
// Empty groups explicitly clear it. Existing listeners are never moved.
func SaveSharedIngressDraft(draft SharedIngressDraft) (SharedIngressDraft, error) {
	sharedIngressDraftMu.Lock()
	defer sharedIngressDraftMu.Unlock()
	db := database.GetDB()
	if db == nil {
		return draft, fmt.Errorf("database unavailable")
	}
	if draft.Groups == nil {
		return draft, fmt.Errorf("groups must be provided")
	}
	if len(draft.Groups) > 0 {
		preview, err := PreviewSharedIngress(SharedIngressRequest{Groups: draft.Groups})
		if err != nil {
			return draft, err
		}
		for _, blocker := range preview.Blockers {
			if blocker != "HAProxy is not installed" {
				return draft, fmt.Errorf("cannot reserve draft: %s", blocker)
			}
		}
	}
	raw, err := json.Marshal(draft)
	if err != nil {
		return draft, err
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		if len(draft.Groups) > 0 {
			var rows []model.Inbound
			if err := tx.Where("node_id IS NULL").Order("id ASC").Find(&rows).Error; err != nil {
				return err
			}
			plan, err := planSharedIngressRequest(rows, SharedIngressRequest{Groups: draft.Groups})
			if err != nil {
				return err
			}
			if len(plan.Blockers) != 0 || plan.Config == "" {
				return fmt.Errorf("shared ingress draft changed or is invalid: %v", plan.Blockers)
			}
			for _, group := range plan.Groups {
				candidate := &model.Inbound{Protocol: model.HTTP, Port: group.Port, Settings: "{}"}
				conflict, err := checkPortConflictWithSharedIngress(tx, candidate, 0, true)
				if err != nil {
					return err
				}
				if conflict != nil {
					return fmt.Errorf("shared ingress port conflict: %s", conflict.String())
				}
			}
		}
		return saveSettingIn(tx, sharedIngressDraftKey, string(raw))
	})
	return draft, err
}
