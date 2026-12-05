package planner

import (
	"context"
	"testing"

	"choircarry/internal/carry"
	"choircarry/internal/model"
)

// liveAnchorProgram is a two-song program where the only singer who can cover
// the second song's T chair also sang the first song's A chair. The directed
// A→T move takes exactly the interval in one case and longer than it in the
// other.
func liveAnchorProgram(gap int) model.Program {
	band := model.Range{Low: 50, High: 70}
	return model.Program{
		Title: "Anchor set",
		Singers: []model.Singer{
			{ID: "ada", Name: "Ada", Home: "A", Covers: []string{"T"}, Range: band,
				SwitchSeconds: 10, Moves: []model.MoveRule{{From: "A", To: "T", Seconds: 3}}},
			{ID: "abe", Name: "Abe", Home: "A", Range: band},
		},
		Songs: []model.Song{
			{ID: "first", Title: "First", GapBefore: 0, Chairs: []model.Chair{{ID: "a1", Voice: "A", Range: band}}},
			{ID: "second", Title: "Second", GapBefore: gap, Chairs: []model.Chair{{ID: "t1", Voice: "T", Range: band}}},
		},
	}
}

func actualFirstLineup() model.Lineup {
	return model.Lineup{SongID: "first", Placements: []model.Placement{
		{ChairID: "a1", Voice: "A", SingerID: "ada"},
	}}
}

func TestFixedPrefixIsKeptAndAnchorsBoundarySwitch(t *testing.T) {
	program := liveAnchorProgram(3) // directed move needs 3s, interval is 3s
	prefix := []model.Lineup{actualFirstLineup()}

	plan, err := Solve(context.Background(), program, Options{
		Excluded:    []string{"abe"}, // only Ada can reach the T chair
		FixedPrefix: prefix,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Lineups) != 2 {
		t.Fatalf("merged plan should cover both songs, got %d lineups", len(plan.Lineups))
	}
	if plan.Lineups[0].Placements[0].SingerID != "ada" || plan.Lineups[0].SongID != "first" {
		t.Fatalf("performed prefix was not preserved verbatim: %+v", plan.Lineups[0])
	}
	if plan.Lineups[1].Placements[0].SingerID != "ada" {
		t.Fatalf("expected Ada to take the T chair at the interval limit: %+v", plan.Lineups[1])
	}
	if len(plan.Transitions) != 1 || plan.Transitions[0].SingerID != "ada" ||
		plan.Transitions[0].FromVoice != "A" || plan.Transitions[0].ToVoice != "T" ||
		plan.Transitions[0].Required != 3 || plan.Transitions[0].Available != 3 {
		t.Fatalf("boundary transition must come from the actual prefix lineup: %+v", plan.Transitions)
	}
	calls := carry.Calls(program, plan, program.Singers[0])
	if len(calls) != 2 || calls[1].Action != "switch" || calls[1].Required != 3 {
		t.Fatalf("first un-sung call must be a switch anchored to the actual last voice: %+v", calls)
	}
}

func TestFixedPrefixBoundaryConflictLeavesExplainedGap(t *testing.T) {
	program := liveAnchorProgram(2) // move needs 3s but the interval is only 2s
	prefix := []model.Lineup{actualFirstLineup()}

	plan, err := Solve(context.Background(), program, Options{
		Excluded:    []string{"abe"},
		FixedPrefix: prefix,
	})
	if err != nil {
		t.Fatal(err)
	}
	second := plan.Lineups[1].Placements[0]
	if second.SingerID != "" {
		t.Fatalf("the too-short anchored change must not be forced: %+v", second)
	}
	if len(plan.Gaps) != 1 || plan.Gaps[0].Reason != "adjacent_transition_conflict" || plan.Gaps[0].Eligible != 1 {
		t.Fatalf("expected the anchored transition conflict to explain the gap: %+v", plan.Gaps)
	}
}

func TestFixedPrefixCannotCoverWholeProgram(t *testing.T) {
	program := liveAnchorProgram(3)
	prefix := []model.Lineup{
		actualFirstLineup(),
		{SongID: "second", Placements: []model.Placement{{ChairID: "t1", Voice: "T", SingerID: "ada"}}},
	}
	if _, err := Solve(context.Background(), program, Options{FixedPrefix: prefix}); err == nil {
		t.Fatal("a prefix covering every song must be rejected")
	}
}
