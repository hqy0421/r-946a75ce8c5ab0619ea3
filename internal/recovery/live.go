package recovery

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"choircarry/internal/model"
	"choircarry/internal/planner"
)

const (
	KindWithdraw = "withdraw"
	KindReturn   = "return"
)

// LiveRequest describes a mid-concert status change for one singer. The
// arrangement is re-planned only for the un-sung suffix after Progress; the
// frozen actual prefix is kept verbatim and anchors the boundary continuity.
type LiveRequest struct {
	SingerID    string
	Kind        string
	StartSongID string
	Progress    model.Progress
	Current     model.Plan
	Pins        []model.Pin
	Absent      []string
}

// NormalizeKind accepts the canonical vocabulary plus the common aliases used
// by desks and integrations. An empty raw value returns an empty kind so the
// caller can fall back to the legacy whole-program withdrawal path.
func NormalizeKind(raw string) (string, error) {
	value := strings.ToLower(strings.TrimSpace(raw))
	value = strings.ReplaceAll(value, " ", "_")
	value = strings.ReplaceAll(value, "-", "_")
	switch value {
	case "", KindWithdraw, "withdrawal", "withdrawn", "exit", "depart", "departure", "leave", "left", "remove", "removed",
		"退演":
		if value == "" {
			return "", nil
		}
		return KindWithdraw, nil
	case KindReturn, "returning", "returns", "rejoin", "rejoined", "comeback", "come_back", "come_back_on",
		"reinstate", "reinstatement", "restore", "restored", "back", "归队":
		return KindReturn, nil
	default:
		return "", fmt.Errorf("unknown change kind %q", raw)
	}
}

// FreezeProgress snapshots the lineups of an edition for every song through
// lastSongID (inclusive). The snapshot is the record of what was actually
// sung and must never be rebuilt from a later re-prearranged plan.
func FreezeProgress(p model.Program, edition model.Plan, revision int, lastSongID string) (model.Progress, error) {
	through := p.SongIndex(lastSongID)
	if through < 0 {
		return model.Progress{}, fmt.Errorf("song %q is not in the program", lastSongID)
	}
	actuals := make([]model.Lineup, 0, through+1)
	for i := 0; i <= through; i++ {
		lineup, ok := edition.Lineup(p.Songs[i].ID)
		if !ok {
			return model.Progress{}, fmt.Errorf("edition is missing lineup for song %q", p.Songs[i].ID)
		}
		actuals = append(actuals, model.CloneLineup(lineup))
	}
	return model.Progress{LastSongID: lastSongID, Revision: revision, Actuals: actuals}, nil
}

// ReviseLive plans the suffix after the performance checkpoint for one
// singer's withdrawal or return. The returned Report.Plan is the effective
// merged edition: frozen actual prefix followed by the newly arranged suffix.
func ReviseLive(ctx context.Context, p model.Program, req LiveRequest) (Report, error) {
	if _, exists := p.Singer(req.SingerID); !exists {
		return Report{}, fmt.Errorf("unknown singer %q", req.SingerID)
	}
	kind := req.Kind
	if kind == "" {
		kind = KindWithdraw
	}
	if kind != KindWithdraw && kind != KindReturn {
		return Report{}, fmt.Errorf("unknown change kind %q", req.Kind)
	}
	through := p.SongIndex(req.Progress.LastSongID)
	if through < 0 {
		return Report{}, fmt.Errorf("checkpoint song %q is not in the program", req.Progress.LastSongID)
	}
	if len(req.Progress.Actuals) != through+1 {
		return Report{}, fmt.Errorf("performance record for %q is incomplete", req.Progress.LastSongID)
	}
	startIndex := through + 1
	if startIndex >= len(p.Songs) {
		return Report{}, fmt.Errorf("song %q is the last program song; no un-sung song remains to arrange",
			req.Progress.LastSongID)
	}
	firstUnsung := p.Songs[startIndex]
	if req.StartSongID != "" && req.StartSongID != firstUnsung.ID {
		return Report{}, fmt.Errorf("start song %q must be the first un-sung song after %q (%q)",
			req.StartSongID, req.Progress.LastSongID, firstUnsung.ID)
	}

	absent := slices.Clone(req.Absent)
	var excluded []string
	switch kind {
	case KindWithdraw:
		if slices.Contains(absent, req.SingerID) {
			return Report{}, fmt.Errorf("singer %q has already withdrawn", req.SingerID)
		}
		excluded = append(absent, req.SingerID)
	case KindReturn:
		if !slices.Contains(absent, req.SingerID) {
			return Report{}, fmt.Errorf("singer %q is not recorded as withdrawn and cannot return", req.SingerID)
		}
		excluded = slices.DeleteFunc(absent, func(id string) bool { return id == req.SingerID })
	}

	// Pins belonging to singers outside the active roster are released; the
	// original pin set on the entry stays untouched for later returns.
	retained := make([]model.Pin, 0, len(req.Pins))
	for _, pin := range req.Pins {
		if !slices.Contains(excluded, pin.SingerID) {
			retained = append(retained, pin)
		}
	}

	plan, err := planner.Solve(ctx, p, planner.Options{
		Pins:        retained,
		Excluded:    excluded,
		Previous:    &req.Current,
		FixedPrefix: req.Progress.Actuals,
	})
	if err != nil {
		return Report{}, err
	}
	report := compare(req.Current, plan, req.SingerID, excluded)
	report.Kind = kind
	report.ThroughSongID = req.Progress.LastSongID
	report.StartSongID = firstUnsung.ID
	report.BaseRevision = req.Progress.Revision
	return report, nil
}
