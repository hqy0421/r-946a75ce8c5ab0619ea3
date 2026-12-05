package httpapi

import (
	"net/http"
	"path/filepath"
	"testing"

	"choircarry/internal/brief"
	"choircarry/internal/ledger"
	"choircarry/internal/model"
)

func liveStoreApp(t *testing.T, hash string) (http.Handler, string, model.Program) {
	t.Helper()
	program := fixture(t)
	path := filepath.Join(t.TempDir(), "plans.json")
	store, err := ledger.Open(path, hash)
	if err != nil {
		t.Fatal(err)
	}
	return New(program, store), path, program
}

func songCall(rb brief.Runbook, songID, singerID string) (action string, required int, voice string, ok bool) {
	for _, row := range rb.Songs {
		if row.ID != songID {
			continue
		}
		for _, call := range row.Actions {
			if call.SingerID == singerID {
				return call.Action, call.Required, call.Voice, true
			}
		}
	}
	return "", 0, "", false
}

// The headline mid-concert flow: mark the last song actually sung, then move
// one singer out of the selected first un-sung song. The performed prefix
// stays exactly as sung and the boundary switch is anchored to that actual
// lineup.
func TestLiveCheckpointPartialWithdrawal(t *testing.T) {
	app, path, program := liveStoreApp(t, "live-headline")

	var issued ledger.Entry
	exchange(t, app, "POST", "/plans", `{}`, http.StatusCreated, &issued)
	id := issued.ID
	resource := "/plans/" + id

	var marked ledger.Entry
	exchange(t, app, "POST", resource+"/progress", `{"song_id":"river"}`, http.StatusCreated, &marked)
	if marked.Progress == nil || marked.Progress.LastSongID != "river" || marked.Progress.Revision != 0 {
		t.Fatalf("checkpoint not recorded: %+v", marked.Progress)
	}
	if len(marked.Progress.Actuals) != 2 ||
		marked.Progress.Actuals[0].SongID != "lantern" ||
		marked.Progress.Actuals[0].Placements[0].SingerID != "vera" {
		t.Fatalf("frozen actual prefix is wrong: %+v", marked.Progress.Actuals)
	}

	var progress model.Progress
	exchange(t, app, "GET", resource+"/progress", "", http.StatusOK, &progress)
	if progress.LastSongID != "river" || len(progress.Actuals) != 2 {
		t.Fatalf("progress readback mismatch: %+v", progress)
	}

	var revised ledger.Entry
	exchange(t, app, "POST", resource+"/withdrawals",
		`{"singer_id":"vera","start_song_id":"coda"}`, http.StatusCreated, &revised)
	if len(revised.Withdrawals) != 1 {
		t.Fatalf("expected one revision, got %d", len(revised.Withdrawals))
	}
	report := revised.Withdrawals[0]
	if report.Kind != "withdraw" || report.ThroughSongID != "river" || report.StartSongID != "coda" ||
		len(report.Excluded) != 1 || report.Excluded[0] != "vera" {
		t.Fatalf("segment report metadata wrong: %+v", report)
	}
	lineups := report.Plan.Lineups
	if lineups[0].Placements[0].SingerID != "vera" {
		t.Fatalf("already-sung lantern top was rewritten by the revision: %+v", lineups[0])
	}
	if lineups[1].Placements[0].SingerID != "lina" || lineups[1].Placements[1].SingerID != "ren" {
		t.Fatalf("actual river lineup changed: %+v", lineups[1])
	}
	if lineups[2].Placements[0].SingerID != "lina" {
		t.Fatalf("coda top should be recast to Lina: %+v", lineups[2])
	}
	if len(report.Changes) != 1 || report.Changes[0].SongID != "coda" || report.Changes[0].ChairID != "top" ||
		report.Changes[0].From != "vera" || report.Changes[0].To != "lina" || len(report.NewGaps) != 0 {
		t.Fatalf("segment diff should touch only coda top: %+v %+v", report.Changes, report.NewGaps)
	}
	if len(report.Plan.Transitions) != 1 || report.Plan.Transitions[0].SingerID != "lina" ||
		report.Plan.Transitions[0].FromVoice != "A" || report.Plan.Transitions[0].ToVoice != "S" ||
		report.Plan.Transitions[0].Required != 12 {
		t.Fatalf("boundary switch must follow the actual river lineup: %+v", report.Plan.Transitions)
	}

	var book brief.Runbook
	exchange(t, app, "GET", resource+"/runbook?revision=1", "", http.StatusOK, &book)
	if book.Horizon.ThroughSongID != "river" || book.Horizon.StartSongID != "coda" {
		t.Fatalf("runbook horizon missing: %+v", book.Horizon)
	}
	if !book.Songs[0].Performed || book.Songs[0].Seats[0].Name != "Vera" ||
		!book.Songs[1].Performed || book.Songs[1].Seats[1].Name != "Ren" {
		t.Fatalf("performed prefix must show the original people: %+v", book.Songs)
	}
	if book.Songs[2].Performed || book.Songs[2].Seats[0].Name != "Lina" {
		t.Fatalf("un-sung coda must show the new casting: %+v", book.Songs[2])
	}
	if action, required, voice, ok := songCall(book, "coda", "lina"); !ok || action != "switch" || required != 12 || voice != "S" {
		t.Fatalf("new coda call for Lina wrong: %s %d %s ok=%v", action, required, voice, ok)
	}
	if action, _, _, ok := songCall(book, "lantern", "vera"); !ok || action != "enter" {
		t.Fatalf("historical Vera call should remain visible: %s ok=%v", action, ok)
	}

	var calls callsResponse
	exchange(t, app, "GET", resource+"/calls/lina", "", http.StatusOK, &calls)
	if calls.Revision != 1 || len(calls.Calls) != 3 || calls.Calls[2].Action != "switch" ||
		calls.Calls[2].Required != 12 || calls.Calls[2].Voice != "S" {
		t.Fatalf("Lina call sheet must cross the actual boundary: %+v", calls)
	}

	var comparison struct {
		Comparison struct {
			Songs []struct {
				SongID  string `json:"song_id"`
				Changes []any  `json:"changes"`
			} `json:"songs"`
		} `json:"comparison"`
	}
	exchange(t, app, "GET", resource+"/compare?revision=1&against=0", "", http.StatusOK, &comparison)
	touched := 0
	for _, song := range comparison.Comparison.Songs {
		if len(song.Changes) > 0 {
			touched++
			if song.SongID != "coda" || len(song.Changes) != 1 {
				t.Fatalf("comparison must only touch coda, got %+v", song)
			}
		}
	}
	if touched != 1 {
		t.Fatalf("expected exactly one touched song, got %d", touched)
	}

	// The checkpoint and every edition survive an ordinary process restart.
	reopenedStore, err := ledger.Open(path, "live-headline")
	if err != nil {
		t.Fatal(err)
	}
	reopened := New(program, reopenedStore)
	var restartedProgress model.Progress
	exchange(t, reopened, "GET", resource+"/progress", "", http.StatusOK, &restartedProgress)
	if restartedProgress.LastSongID != "river" || restartedProgress.Actuals[0].Placements[0].SingerID != "vera" {
		t.Fatalf("checkpoint did not survive restart: %+v", restartedProgress)
	}
	var restartedBook brief.Runbook
	exchange(t, reopened, "GET", resource+"/runbook?revision=1", "", http.StatusOK, &restartedBook)
	if restartedBook.Songs[0].Seats[0].Name != "Vera" || restartedBook.Songs[2].Seats[0].Name != "Lina" {
		t.Fatalf("merged stage book did not survive restart: %+v", restartedBook.Songs)
	}
}

// A return brings a previously excluded singer back into the un-sung suffix
// (here filling the T chairs the withdrawal emptied), while the performed
// history — including an empty chair that was actually open — stays frozen.
func TestLiveReturnRejoinsAfterWithdrawal(t *testing.T) {
	app, _, _ := liveStoreApp(t, "live-return")
	resource := "/plans/plan-0001"
	exchange(t, app, "POST", "/plans", `{}`, http.StatusCreated, &ledger.Entry{})

	exchange(t, app, "POST", resource+"/progress", `{"song_id":"lantern"}`, http.StatusCreated, &ledger.Entry{})
	var withdrawn ledger.Entry
	exchange(t, app, "POST", resource+"/withdrawals",
		`{"singer_id":"ren","start_song_id":"river"}`, http.StatusCreated, &withdrawn)
	first := withdrawn.Withdrawals[0]
	if first.Kind != "withdraw" || len(first.Excluded) != 1 || first.Excluded[0] != "ren" {
		t.Fatalf("ren withdrawal metadata wrong: %+v", first)
	}
	if first.Plan.Lineups[1].Placements[1].SingerID != "" || first.Plan.Lineups[2].Placements[1].SingerID != "" {
		t.Fatalf("expected Ren's T chairs to be empty in the suffix: %+v", first.Plan.Lineups)
	}
	if len(first.NewGaps) != 2 {
		t.Fatalf("expected two newly empty T chairs, got %+v", first.NewGaps)
	}

	// The concert reaches river under the revised edition; freeze that actual
	// state (river's T chair is genuinely open) before the return message.
	exchange(t, app, "POST", resource+"/progress", `{"song_id":"river"}`, http.StatusCreated, &ledger.Entry{})

	var returned ledger.Entry
	exchange(t, app, "POST", resource+"/returns",
		`{"singer_id":"ren","start_song_id":"coda"}`, http.StatusCreated, &returned)
	if len(returned.Withdrawals) != 2 {
		t.Fatalf("expected a second revision, got %d", len(returned.Withdrawals))
	}
	second := returned.Withdrawals[1]
	if second.Kind != "return" || len(second.Excluded) != 0 ||
		second.ThroughSongID != "river" || second.StartSongID != "coda" {
		t.Fatalf("return metadata wrong: %+v", second)
	}
	if second.Plan.Lineups[2].Placements[1].SingerID != "ren" {
		t.Fatalf("Ren should rejoin the coda T chair: %+v", second.Plan.Lineups[2])
	}

	var book brief.Runbook
	exchange(t, app, "GET", resource+"/runbook?revision=2", "", http.StatusOK, &book)
	if book.Horizon.ThroughSongID != "river" {
		t.Fatalf("return edition lost its horizon: %+v", book.Horizon)
	}
	riverAnswer := book.Songs[1].Seats[1]
	if !book.Songs[1].Performed || riverAnswer.SingerID != "" || riverAnswer.Gap == "" {
		t.Fatalf("actually-open river T chair must remain frozen history: %+v", riverAnswer)
	}
	if book.Songs[2].Seats[1].Name != "Ren" {
		t.Fatalf("coda must show Ren back: %+v", book.Songs[2].Seats)
	}
	if action, _, voice, ok := songCall(book, "coda", "ren"); !ok || action != "enter" || voice != "T" {
		t.Fatalf("returning Ren needs an enter call at coda: %s %s ok=%v", action, voice, ok)
	}
}

func TestLiveChangeValidationAndAliases(t *testing.T) {
	app, _, _ := liveStoreApp(t, "live-validation")
	resource := "/plans/plan-0001"
	exchange(t, app, "POST", "/plans", `{}`, http.StatusCreated, &ledger.Entry{})

	// A return without any checkpoint or start boundary is rejected.
	exchange(t, app, "POST", resource+"/returns", `{"singer_id":"ren"}`, http.StatusUnprocessableEntity, nil)
	// Progress body validation.
	exchange(t, app, "POST", resource+"/progress", `{}`, http.StatusBadRequest, nil)
	exchange(t, app, "POST", resource+"/progress", `{"song_id":"ghost"}`, http.StatusUnprocessableEntity, nil)
	exchange(t, app, "POST", resource+"/progress", `{not-json`, http.StatusBadRequest, nil)
	exchange(t, app, "GET", resource+"/progress", "", http.StatusNotFound, nil)

	exchange(t, app, "POST", resource+"/progress", `{"song_id":"lantern"}`, http.StatusCreated, &ledger.Entry{})
	// The selected start must be the first un-sung song after the checkpoint.
	exchange(t, app, "POST", resource+"/withdrawals",
		`{"singer_id":"vera","start_song_id":"coda"}`, http.StatusUnprocessableEntity, nil)

	var entry ledger.Entry
	exchange(t, app, "GET", resource, "", http.StatusOK, &entry)
	if len(entry.Withdrawals) != 0 {
		t.Fatalf("failed validation must not append a revision: %d", len(entry.Withdrawals))
	}

	// Canonical generic revision route with explicit kind.
	exchange(t, app, "POST", resource+"/revisions",
		`{"singer_id":"vera","kind":"withdraw","start_song_id":"river"}`, http.StatusCreated, &entry)
	if len(entry.Withdrawals) != 1 || entry.Withdrawals[0].StartSongID != "river" {
		t.Fatalf("/revisions did not create the segment revision: %+v", entry.Withdrawals)
	}

	// Field and vocabulary aliases work on a fresh plan.
	exchange(t, app, "POST", "/plans", `{}`, http.StatusCreated, &ledger.Entry{})
	resource2 := "/plans/plan-0002"
	var marked ledger.Entry
	exchange(t, app, "POST", resource2+"/progress", `{"last_song_id":"lantern"}`, http.StatusCreated, &marked)
	if marked.Progress == nil || marked.Progress.LastSongID != "lantern" {
		t.Fatalf("checkpoint alias not accepted: %+v", marked.Progress)
	}
	var aliased ledger.Entry
	exchange(t, app, "POST", resource2+"/withdrawals",
		`{"singer":"kai","action":"withdrawal","from_song":"river"}`, http.StatusCreated, &aliased)
	rep := aliased.Withdrawals[0]
	if rep.SingerID != "kai" || rep.Kind != "withdraw" || rep.ThroughSongID != "lantern" || rep.StartSongID != "river" {
		t.Fatalf("aliased live request not normalized: %+v", rep)
	}

	// Unknown singers and unknown kinds are 422.
	exchange(t, app, "POST", resource2+"/revisions",
		`{"singer_id":"nobody","start_song_id":"river"}`, http.StatusUnprocessableEntity, nil)
	exchange(t, app, "POST", resource2+"/revisions",
		`{"singer_id":"kai","kind":"teleport","start_song_id":"river"}`, http.StatusUnprocessableEntity, nil)
}

func TestLegacyWholeProgramWithdrawalStillWorksWithoutCheckpoint(t *testing.T) {
	app, _, _ := liveStoreApp(t, "live-legacy")
	resource := "/plans/plan-0001"
	exchange(t, app, "POST", "/plans", `{}`, http.StatusCreated, &ledger.Entry{})
	var entry ledger.Entry
	exchange(t, app, "POST", resource+"/withdrawals", `{"singer_id":"vera"}`, http.StatusCreated, &entry)
	report := entry.Withdrawals[0]
	if len(report.Changes) != 2 || len(report.NewGaps) != 1 || report.NewGaps[0].SongID != "lantern" ||
		report.Kind != "" || report.ThroughSongID != "" {
		t.Fatalf("legacy contract changed: %+v", report)
	}
	if report.Plan.Lineups[0].Placements[0].SingerID != "" {
		t.Fatalf("legacy withdrawal must still re-plan the whole program, emptying lantern top")
	}
}
