package updater

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"proxmox-helper/internal/pve"
)

// SnapshotPrefix marks snapshots taken automatically before an update.
// Only snapshots with this prefix are ever pruned.
const SnapshotPrefix = "preupd_"

// SnapshotName is the name of a pre-update snapshot taken at t.
func SnapshotName(t time.Time) string {
	return SnapshotPrefix + t.Format("20060102_150405")
}

// SnapshotBeforeUpdate takes a pre-update snapshot of g, then deletes the
// oldest pre-update snapshots so at most keep remain (keep <= 0 keeps all).
// A failed prune is logged but not an error: the update may go ahead.
func SnapshotBeforeUpdate(ctx context.Context, b pve.Backend, g pve.Guest, keep int, log func(string)) error {
	name := SnapshotName(time.Now())
	log("creating snapshot " + name + " …")
	if err := b.CreateSnapshot(ctx, g, name, "before update by proxmox-helper", false); err != nil {
		return fmt.Errorf("snapshot failed: %w", err)
	}
	if keep <= 0 {
		return nil
	}
	snaps, err := b.Snapshots(ctx, g)
	if err != nil {
		log("could not list snapshots to prune: " + err.Error())
		return nil
	}
	for _, s := range PruneList(snaps, keep) {
		log("deleting old snapshot " + s.Name + " …")
		if err := b.DeleteSnapshot(ctx, g, s.Name); err != nil {
			log("could not delete " + s.Name + ": " + err.Error())
		}
	}
	return nil
}

// PruneList returns the pre-update snapshots beyond the newest keep, oldest first.
func PruneList(snaps []pve.Snapshot, keep int) []pve.Snapshot {
	var auto []pve.Snapshot
	for _, s := range snaps {
		if !s.Current && strings.HasPrefix(s.Name, SnapshotPrefix) {
			auto = append(auto, s)
		}
	}
	if len(auto) <= keep {
		return nil
	}
	sort.Slice(auto, func(i, j int) bool { return auto[i].Time.Before(auto[j].Time) })
	return auto[:len(auto)-keep]
}
