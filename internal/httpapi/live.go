package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"choircarry/internal/brief"
	"choircarry/internal/ledger"
	"choircarry/internal/recovery"
)

// Request field aliases accepted for the mid-concert workflow. The canonical
// contract uses the first name in each list; the aliases let desk integrations
// and the studio speak the same vocabulary.
var (
	singerFields     = []string{"singer_id", "singer"}
	kindFields       = []string{"kind", "action", "type", "change", "change_type", "event", "mode", "op", "operation"}
	startFields      = []string{"start_song_id", "start", "from_song_id", "from_song", "effective_song_id", "begin_song_id", "start_song"}
	checkpointFields = []string{"last_song_id", "song_id", "song", "last_song", "through_song_id", "performed_through",
		"last_performed_song_id", "last_sung_song_id", "last_completed_song_id"}
	progressSongFields = []string{"song_id", "song", "last_song_id", "last_song", "through_song_id", "performed_through",
		"last_performed_song_id", "last_sung_song_id"}
	horizonFields = append(append([]string{}, startFields...), checkpointFields...)
)

type changeBody map[string]json.RawMessage

func decodeChangeBody(w http.ResponseWriter, r *http.Request) (changeBody, error) {
	body := http.MaxBytesReader(w, r.Body, 64<<10)
	defer body.Close()
	decoder := json.NewDecoder(body)
	var fields map[string]json.RawMessage
	if err := decoder.Decode(&fields); err != nil {
		return nil, fmt.Errorf("invalid JSON request: %w", err)
	}
	if fields == nil {
		return nil, errors.New("request must be a JSON object")
	}
	var trailing json.RawMessage
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return nil, errors.New("request must contain exactly one JSON object")
		}
		return nil, fmt.Errorf("invalid JSON request: %w", err)
	}
	return changeBody(fields), nil
}

func (b changeBody) stringField(names ...string) string {
	for _, name := range names {
		raw, ok := b[name]
		if !ok {
			continue
		}
		var value string
		if err := json.Unmarshal(raw, &value); err == nil {
			if trimmed := strings.TrimSpace(value); trimmed != "" {
				return trimmed
			}
		}
	}
	return ""
}

func (b changeBody) hasField(names ...string) bool {
	for _, name := range names {
		if _, ok := b[name]; ok {
			return true
		}
	}
	return false
}

func (b changeBody) intField(name string) (int, bool, error) {
	raw, ok := b[name]
	if !ok {
		return 0, false, nil
	}
	var number int
	if err := json.Unmarshal(raw, &number); err != nil {
		return 0, true, fmt.Errorf("%s must be an integer", name)
	}
	return number, true, nil
}

func (s service) returnSinger(w http.ResponseWriter, r *http.Request) {
	s.handleChange(w, r, recovery.KindReturn)
}

// handleChange serves POST /withdrawals (legacy whole-program contract plus
// the extended live contract), POST /revisions and POST /returns.
func (s service) handleChange(w http.ResponseWriter, r *http.Request, forcedKind string) {
	body, err := decodeChangeBody(w, r)
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	id := r.PathValue("id")
	entry, err := s.ledger.Get(id)
	if err != nil {
		storageError(w, err)
		return
	}

	singerID := body.stringField(singerFields...)
	kindRaw := forcedKind
	if kindRaw == "" {
		kindRaw = body.stringField(kindFields...)
	}
	kind, err := recovery.NormalizeKind(kindRaw)
	if err != nil {
		fail(w, http.StatusUnprocessableEntity, err)
		return
	}
	live := body.hasField(horizonFields...) || kind == recovery.KindReturn

	// No horizon and no return intent: preserve the original whole-program
	// withdrawal behavior exactly.
	if !live {
		current, absent := entry.Current()
		report, err := recovery.Withdraw(r.Context(), s.program, current, entry.Pins, absent, singerID)
		if err != nil {
			fail(w, http.StatusUnprocessableEntity, err)
			return
		}
		updated, err := s.ledger.Append(entry.ID, len(entry.Withdrawals), report)
		if err != nil {
			storageError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, updated)
		return
	}

	progress := entry.Progress
	if progress == nil {
		through := body.stringField(checkpointFields...)
		if through == "" {
			if start := body.stringField(startFields...); start != "" {
				if index := s.program.SongIndex(start); index > 0 {
					through = s.program.Songs[index-1].ID
				}
			}
		}
		if through == "" {
			fail(w, http.StatusUnprocessableEntity, errors.New(
				"mark the last song actually sung with POST /plans/{id}/progress before arranging a live withdrawal or return"))
			return
		}
		current, _ := entry.Current()
		frozen, err := recovery.FreezeProgress(s.program, current, len(entry.Withdrawals), through)
		if err != nil {
			fail(w, http.StatusUnprocessableEntity, err)
			return
		}
		entry, err = s.ledger.SetProgress(entry.ID, frozen)
		if err != nil {
			storageError(w, err)
			return
		}
		progress = entry.Progress
	} else if through := body.stringField(checkpointFields...); through != "" && through != progress.LastSongID {
		fail(w, http.StatusUnprocessableEntity, fmt.Errorf(
			"checkpoint is already marked after %q; advance it with POST /plans/{id}/progress before choosing %q",
			progress.LastSongID, through))
		return
	}

	current, absent := entry.Current()
	resolvedKind := kind
	if resolvedKind == "" {
		resolvedKind = recovery.KindWithdraw
	}
	report, err := recovery.ReviseLive(r.Context(), s.program, recovery.LiveRequest{
		SingerID:    singerID,
		Kind:        resolvedKind,
		StartSongID: body.stringField(startFields...),
		Progress:    *progress,
		Current:     current,
		Pins:        entry.Pins,
		Absent:      absent,
	})
	if err != nil {
		fail(w, http.StatusUnprocessableEntity, err)
		return
	}
	updated, err := s.ledger.Append(entry.ID, len(entry.Withdrawals), report)
	if err != nil {
		storageError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, updated)
}

func (s service) getProgress(w http.ResponseWriter, r *http.Request) {
	entry, err := s.ledger.Get(r.PathValue("id"))
	if err != nil {
		storageError(w, err)
		return
	}
	if entry.Progress == nil {
		fail(w, http.StatusNotFound, errors.New("performance checkpoint not recorded"))
		return
	}
	writeJSON(w, http.StatusOK, entry.Progress)
}

func (s service) markProgress(w http.ResponseWriter, r *http.Request) {
	body, err := decodeChangeBody(w, r)
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	entry, err := s.ledger.Get(r.PathValue("id"))
	if err != nil {
		storageError(w, err)
		return
	}
	songID := body.stringField(progressSongFields...)
	if songID == "" {
		fail(w, http.StatusBadRequest, errors.New("song_id is required"))
		return
	}
	if _, ok := s.program.Song(songID); !ok {
		fail(w, http.StatusUnprocessableEntity, errors.New("choose a song in the current program"))
		return
	}
	revision := len(entry.Withdrawals)
	if number, supplied, err := body.intField("revision"); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	} else if supplied {
		if number < 0 || number > len(entry.Withdrawals) {
			fail(w, http.StatusNotFound, errors.New("published revision not found"))
			return
		}
		revision = number
	}
	edition, _, err := entry.At(revision)
	if err != nil {
		storageError(w, err)
		return
	}
	progress, err := recovery.FreezeProgress(s.program, edition, revision, songID)
	if err != nil {
		fail(w, http.StatusUnprocessableEntity, err)
		return
	}
	updated, err := s.ledger.SetProgress(entry.ID, progress)
	if err != nil {
		storageError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, updated)
}

// horizonFor derives the stage-book boundary metadata for a requested edition.
func (s service) horizonFor(entry ledger.Entry, revision int) brief.Horizon {
	if revision > 0 && revision <= len(entry.Withdrawals) {
		report := entry.Withdrawals[revision-1]
		if report.ThroughSongID != "" {
			return brief.Horizon{
				ThroughSongID: report.ThroughSongID,
				StartSongID:   report.StartSongID,
				BaseRevision:  report.BaseRevision,
			}
		}
	}
	if entry.Progress != nil && revision == len(entry.Withdrawals) && entry.Progress.Revision == revision {
		horizon := brief.Horizon{
			ThroughSongID: entry.Progress.LastSongID,
			BaseRevision:  entry.Progress.Revision,
		}
		if through := s.program.SongIndex(entry.Progress.LastSongID); through >= 0 && through+1 < len(s.program.Songs) {
			horizon.StartSongID = s.program.Songs[through+1].ID
		}
		return horizon
	}
	return brief.Horizon{}
}
