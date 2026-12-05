package model

import "slices"

// Progress is the conductor's checkpoint for a live concert. LastSongID is the
// last song that has actually finished. Actuals freezes the lineups that were
// really sung for every song up to and including LastSongID, in program
// order. Later revisions anchor their boundary continuity to these frozen
// placements instead of to a freshly re-prearranged prefix.
type Progress struct {
	LastSongID string   `json:"last_song_id"`
	Revision   int      `json:"revision"`
	Actuals    []Lineup `json:"actuals"`
}

// SongIndex returns the zero-based position of songID in the program, or -1.
func (p Program) SongIndex(songID string) int {
	for i, song := range p.Songs {
		if song.ID == songID {
			return i
		}
	}
	return -1
}

// CloneLineup returns a copy of lineup whose placement slice does not alias the
// original backing array.
func CloneLineup(lineup Lineup) Lineup {
	return Lineup{SongID: lineup.SongID, Placements: slices.Clone(lineup.Placements)}
}

// CloneProgress returns a copy of the checkpoint record with its lineups
// detached from the original slices.
func CloneProgress(progress Progress) Progress {
	actuals := make([]Lineup, len(progress.Actuals))
	for i, lineup := range progress.Actuals {
		actuals[i] = CloneLineup(lineup)
	}
	return Progress{LastSongID: progress.LastSongID, Revision: progress.Revision, Actuals: actuals}
}
