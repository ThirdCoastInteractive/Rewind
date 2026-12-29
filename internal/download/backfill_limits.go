package download

import (
	"math"
	"time"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/ytdlp"
)

// backfillBytesPerSecond estimates a video's size when a flat listing has no
// file size. 8 Mbps is about 1 GB per 15 minutes.
const backfillBytesPerSecond = 1_000_000

// BackfillLimits bounds the first backfill of a follow. A zero field is unset.
type BackfillLimits struct {
	MaxVideos int
	MaxBytes  int64
	Since     time.Time
}

// Any reports whether at least one bound is set.
func (l BackfillLimits) Any() bool {
	return l.MaxVideos > 0 || l.MaxBytes > 0 || !l.Since.IsZero()
}

// selectBackfill keeps the newest entries that pass every set bound.
// Dropped entries are returned so the scan can mark them seen without
// downloading them. Listing order is newest-first; a timestamp breaks ties.
// A video that would pass the storage cap stops the fill. Later, smaller
// videos are not pulled in ahead of that newer one.
func selectBackfill(cands []playlistCandidate, limits BackfillLimits) (keep, drop []playlistCandidate) {
	if !limits.Any() || len(cands) == 0 {
		return cands, nil
	}
	order := make([]int, len(cands))
	for i := range cands {
		order[i] = i
	}
	sortBackfillOrder(cands, order)

	var used int64
	kept := 0
	for n, idx := range order {
		c := cands[idx]
		if !withinBackfillSince(c.Entry, limits.Since) {
			drop = append(drop, c)
			continue
		}
		if limits.MaxVideos > 0 && kept >= limits.MaxVideos {
			drop = append(drop, c)
			continue
		}
		size := estimateEntryBytes(c.Entry)
		if limits.MaxBytes > 0 {
			if size <= 0 {
				drop = append(drop, c)
				continue
			}
			if used+size > limits.MaxBytes {
				drop = append(drop, c)
				for _, rest := range order[n+1:] {
					drop = append(drop, cands[rest])
				}
				return keep, drop
			}
			used += size
		}
		keep = append(keep, c)
		kept++
	}
	return keep, drop
}

func sortBackfillOrder(cands []playlistCandidate, order []int) {
	// Insertion sort keeps the newest-first listing stable when timestamps tie.
	for i := 1; i < len(order); i++ {
		cur := order[i]
		j := i
		for j > 0 && backfillNewer(cands[cur], cur, cands[order[j-1]], order[j-1]) {
			order[j] = order[j-1]
			j--
		}
		order[j] = cur
	}
}

func backfillNewer(a playlistCandidate, ai int, b playlistCandidate, bi int) bool {
	ta, oa := entryUnix(a.Entry)
	tb, ob := entryUnix(b.Entry)
	if oa && ob && ta != tb {
		return ta > tb
	}
	return ai < bi
}

func withinBackfillSince(e ytdlp.FlatEntry, since time.Time) bool {
	if since.IsZero() {
		return true
	}
	ts, ok := entryUnix(e)
	return ok && ts >= since.Unix()
}

func entryUnix(e ytdlp.FlatEntry) (int64, bool) {
	if e.Timestamp == nil || *e.Timestamp <= 0 {
		return 0, false
	}
	return *e.Timestamp, true
}

func backfillLimitsFromWatch(watch *db.WatchedChannel) BackfillLimits {
	var limits BackfillLimits
	if watch == nil {
		return limits
	}
	if watch.BackfillMaxVideos != nil && *watch.BackfillMaxVideos > 0 {
		limits.MaxVideos = int(*watch.BackfillMaxVideos)
	}
	if watch.BackfillMaxBytes != nil && *watch.BackfillMaxBytes > 0 {
		limits.MaxBytes = *watch.BackfillMaxBytes
	}
	if watch.BackfillSince.Valid {
		limits.Since = watch.BackfillSince.Time
	}
	return limits
}

func estimateEntryBytes(e ytdlp.FlatEntry) int64 {
	if e.Duration == nil || *e.Duration <= 0 {
		return 0
	}
	if *e.Duration > float64(math.MaxInt64)/backfillBytesPerSecond {
		return math.MaxInt64
	}
	return int64(*e.Duration * backfillBytesPerSecond)
}
