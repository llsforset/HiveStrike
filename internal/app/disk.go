package app

import (
	"context"
	"os"
	"time"
)

// What the engine does when the disk its data is on is nearly full: the
// artifacts of the challenges that are solved, that nothing on the board
// rests on any more, are emptied until there is room again.

const (
	// trimKeepRecent is how many of the latest artifacts of a challenge
	// stay, whatever the disk. The flag gate searches the recent artifacts
	// of a challenge for the proof of a flag, and the graph names an
	// artifact by the time in its file name.
	trimKeepRecent = 40
	// trimOlderThan is how old an artifact must be before it may be
	// emptied: a operator that wrote one a moment ago may still be reading it.
	trimOlderThan = time.Hour
	// trimEvery is how often the disk is looked at.
	trimEvery = time.Minute
	// trimBatch is how many artifacts one pass empties at the most, so that
	// one tick of the engine does not spend all its time on the disk.
	trimBatch = 200
	// trimNote is what the file of an emptied artifact holds instead.
	trimNote = "This artifact was emptied: the disk was nearly full. The board still names it.\n"
)

// trimArtifacts empties artifacts while the disk under the data directory
// has less than minFree bytes left. An artifact is emptied by replacing what
// its file holds with one line: the file stays where it was, and the board
// keeps its row, so that nothing that names the artifact by its path or its
// id is left pointing at nothing. Which artifacts may be emptied is the
// board's say (TrimmableArtifacts). A file that cannot be rewritten is left
// as it is and named in the log; the pass goes on.
func (a *App) trimArtifacts(ctx context.Context, minFree int64, keepRecent int, batch int) (emptied int, freed int64, err error) {
	if minFree <= 0 || a.cfg == nil || a.cfg.DataDir == "" {
		return 0, 0, nil
	}
	free, err := freeOnDisk(a.cfg.DataDir)
	if err != nil || free >= minFree {
		return 0, 0, err
	}
	list, err := a.board.TrimmableArtifacts(ctx, keepRecent, time.Now().Add(-trimOlderThan))
	if err != nil {
		return 0, 0, err
	}
	for _, art := range list {
		if emptied >= batch || free >= minFree {
			break
		}
		// The size on the disk is what the file holds now, not what the board
		// was told when it was written.
		info, err := os.Stat(art.FilePath)
		if err != nil || info.IsDir() {
			a.logf("[disk] %s is not a file to empty, so it is left as it is: %v", art.ID, err)
			continue
		}
		size := info.Size()
		if size <= int64(len(trimNote)) {
			continue
		}
		if err := os.WriteFile(art.FilePath, []byte(trimNote), 0o644); err != nil {
			a.logf("[disk] %s could not be rewritten, so it is left as it is: %v", art.ID, err)
			continue
		}
		emptied++
		freed += size - int64(len(trimNote))
		free += size - int64(len(trimNote))
	}
	if emptied > 0 {
		a.logf("[disk] nearly full: %d artifacts of solved challenges emptied, %d bytes freed, %d bytes free now", emptied, freed, free)
	}
	return emptied, freed, nil
}

// trimDue reports whether the disk should be looked at on this tick.
func (a *App) trimDue(now time.Time) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if now.Sub(a.lastTrim) < trimEvery {
		return false
	}
	a.lastTrim = now
	return true
}

// watchTheDisk is what the engine does about a nearly full disk on a tick.
func (a *App) watchTheDisk(ctx context.Context, now time.Time) {
	if a.cfg.DiskMinFreeMB <= 0 || !a.trimDue(now) {
		return
	}
	if _, _, err := a.trimArtifacts(ctx, a.cfg.DiskMinFreeMB<<20, trimKeepRecent, trimBatch); err != nil {
		a.logf("[disk] the disk could not be looked at: %v", err)
	}
}
