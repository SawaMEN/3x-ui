package service

import (
	"encoding/json"
	"fmt"
	"sync"

	"gorm.io/gorm"

	"github.com/SawaMEN/3x-ui/v3/internal/database"
	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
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
	if len(out.Groups) > sharedIngressMaxGroups {
		return out, fmt.Errorf("too many stored shared ingress groups")
	}
	ports, ids := map[int]bool{}, map[int]bool{}
	for _, group := range out.Groups {
		if group.Port == nil || *group.Port < 1 || *group.Port > 65535 || group.Groups != nil || ports[*group.Port] {
			return out, fmt.Errorf("invalid stored shared ingress port")
		}
		ports[*group.Port] = true
		for _, id := range group.InboundIDs {
			if id <= 0 || ids[id] {
				return out, fmt.Errorf("invalid stored shared ingress inbound")
			}
			ids[id] = true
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
	journal, err := readSharedIngressMigration(db)
	if err != nil {
		return nil, err
	}
	if journal != nil {
		for _, move := range journal.Moves {
			if overlap, _ := spansOverlap(spans, []listenerSpan{{move.OldPort, move.OldPort, transportTCP}}); overlap > 0 {
				return &portConflictDetail{Tag: "shared ingress rollback", Listen: "", Port: overlap, Transports: transportTCP}, nil
			}
		}
	}
	return nil, nil
}

// Save the complete draft atomically. Replacing it releases old reservations.
// Empty groups explicitly clear it. Existing listeners are never moved.
func SaveSharedIngressDraft(draft SharedIngressDraft) (SharedIngressDraft, error) {
	sharedIngressDraftMu.Lock()
	defer sharedIngressDraftMu.Unlock()
	managed, err := sharedIngressJournalPresent()
	if err != nil {
		return draft, err
	}
	if managed {
		return draft, fmt.Errorf("stop shared ingress before changing saved groups")
	}
	db := database.GetDB()
	if db == nil {
		return draft, fmt.Errorf("database unavailable")
	}
	journal, err := readSharedIngressMigration(db)
	if err != nil {
		return draft, err
	}
	if journal != nil {
		return draft, fmt.Errorf("restore migrated listeners before changing saved groups")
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
	err = runSerializedTx(func(tx *gorm.DB) error {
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
	if err == nil {
		InvalidateSubData()
		TriggerFirewallSync()
	}
	return draft, err
}

func sharedIngressDraftGroup(db *gorm.DB, id int) (*SharedIngressRequest, error) {
	draft, err := readSharedIngressDraft(db)
	if err != nil {
		return nil, err
	}
	for i := range draft.Groups {
		for _, selected := range draft.Groups[i].InboundIDs {
			if selected == id {
				return &draft.Groups[i], nil
			}
		}
	}
	return nil, nil
}

// Preserve the identity of a saved route. Ordinary client/remark edits are
// allowed if the resolved endpoint stays identical. Disabling remains possible
// for recovery; a disabled route cannot pass a fresh activation preview.
func protectSharedIngressDraftInbound(db *gorm.DB, old, next *model.Inbound) error {
	group, err := sharedIngressDraftGroup(db, old.Id)
	if err != nil || group == nil {
		return err
	}
	if next == nil {
		return fmt.Errorf("remove inbound %d from the saved shared ingress groups before deleting it", old.Id)
	}
	if old.Protocol != next.Protocol || old.Listen != next.Listen || old.Port != next.Port || old.Tag != next.Tag {
		return fmt.Errorf("remove inbound %d from the saved shared ingress groups before changing its listener", old.Id)
	}
	u1, u2 := independentUDPListener(old), independentUDPListener(next)
	if (u1 == nil) != (u2 == nil) || (u1 != nil && (u1.Listen != u2.Listen || u1.Port != u2.Port)) {
		return fmt.Errorf("restore inbound %d before changing its independent UDP listener", old.Id)
	}
	before, after := *old, *next
	before.Enable, after.Enable = true, true
	h1, a1, p1, s1, e1 := sharedIngressProxyEndpoint(&before, group.PublicDomain, *group.Port)
	h2, a2, p2, s2, e2 := sharedIngressProxyEndpoint(&after, group.PublicDomain, *group.Port)
	if e1 != nil || e2 != nil || h1 != h2 || a1 != a2 || p1 != p2 || s1 != s2 {
		return fmt.Errorf("remove inbound %d from the saved shared ingress groups before changing its TLS route", old.Id)
	}
	return nil
}
