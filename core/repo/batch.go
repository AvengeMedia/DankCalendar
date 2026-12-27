package repo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/duxlabs-dev/dux-calendar/core/ent"
)

// batchSize bounds a write transaction: nothing else can read or write the
// table until it ends.
const batchSize = 200

// inBatches hands in to store piece by piece. A UID that comes twice starts a
// new batch, so that the second one is compared with the first.
func inBatches[T any](in []T, uid func(T) string, store func([]T) (int, error)) (int, error) {
	stored := 0
	for len(in) > 0 {
		seen := make(map[string]struct{}, batchSize)
		n := 0
		for n < min(len(in), batchSize) {
			if _, ok := seen[uid(in[n])]; ok {
				break
			}
			seen[uid(in[n])] = struct{}{}
			n++
		}
		k, err := store(in[:n])
		stored += k
		if err != nil {
			return stored, err
		}
		in = in[n:]
	}
	return stored, nil
}

// writeAll writes in one transaction. If an item fails, the ones before it are
// kept and its error is returned.
func writeAll[T any](ctx context.Context, r *Repo, items []T, write func(*Repo, T) error) (int, error) {
	if len(items) == 0 {
		return 0, nil
	}
	written := 0
	var failed error
	err := r.WithTx(ctx, func(tx *ent.Tx) error {
		inTx := New(tx.Client())
		for _, item := range items {
			if failed = write(inTx, item); failed != nil {
				return nil
			}
			written++
		}
		return nil
	})
	if err != nil {
		return 0, errors.Join(failed, err)
	}
	return written, failed
}

func named(uid string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%q: %w", uid, err)
}

// madeSince tells whether a row was made after a snapshot began, which then says
// nothing about it. A time to come is from a clock that was wrong.
func madeSince(began, created time.Time) bool {
	return !created.Before(began) && !created.After(time.Now())
}

// deleteGone deletes the stored rows, given as UID to id, whose UID isn't in
// keep. SQLite takes at most 32766 values in one statement, so keep can't go
// into the query.
func deleteGone(stored map[string]string, keep []string, del func(ids []string) (int, error)) (int, error) {
	for _, uid := range keep {
		delete(stored, uid)
	}
	deleted := 0
	for ids := range slices.Chunk(slices.Collect(maps.Values(stored)), batchSize) {
		n, err := del(ids)
		deleted += n
		if err != nil {
			return deleted, err
		}
	}
	return deleted, nil
}

// changesRow reports whether an update would change the row it was built from.
func changesRow(ctx context.Context, m ent.Mutation) (bool, error) {
	for _, name := range slices.Concat(m.Fields(), m.ClearedFields()) {
		next, set := m.Field(name)
		if !set {
			next = nil
		}
		stored, err := m.OldField(ctx, name)
		if err != nil {
			return false, err
		}
		if !sameValue(stored, next) {
			return true, nil
		}
	}
	return false, nil
}

func sameValue(stored, next any) bool {
	if t, ok := stored.(*time.Time); ok {
		if t == nil || next == nil {
			return t == nil && next == nil
		}
		stored = *t
	}
	switch s := stored.(type) {
	case string, bool, int:
		return stored == next
	case time.Time:
		n, ok := next.(time.Time)
		return ok && s.Equal(n)
	}
	// JSON columns come back with other Go types than they were stored with.
	a, errA := json.Marshal(stored)
	b, errB := json.Marshal(next)
	return errA == nil && errB == nil && string(a) == string(b)
}
