/*
Copyright 2026 The Clustarr Authors.

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU General Public License for more details.

You should have received a copy of the GNU General Public License
along with this program.  If not, see <https://www.gnu.org/licenses/>.
*/

package library_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/test/librarytest"
)

func nativeStore(t *testing.T) *library.Store {
	t.Helper()
	return librarytest.Start(t).StoreWith(t, library.Options{Storage: library.StorageNative})
}

type change struct {
	seq int64
	op  string
	uid string
}

func changes(t *testing.T, db *sql.DB) []change {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), `SELECT seq, op::text, uid::text FROM library.change WHERE kind = 'Issue' ORDER BY seq`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var out []change
	for rows.Next() {
		var c change
		require.NoError(t, rows.Scan(&c.seq, &c.op, &c.uid))
		out = append(out, c)
	}
	require.NoError(t, rows.Err())
	return out
}

const issueUID = "0b7f6a2e-8f4c-4d1e-9a57-2c1d3e4f5a6b"

// TestTheNativeTriggerStampsEveryWrite: on the native layout an insert is
// an A and an update an M, each with the kind's next sequence as the row's
// version; setting deleted_seq is the delete (a D, deleted_seq the
// delete's sequence); a write to a deleted row is refused; a hard delete
// of a live row is refused; and the purge of a deleted row writes no
// change.
func TestTheNativeTriggerStampsEveryWrite(t *testing.T) {
	st := nativeStore(t)
	db := st.DB()
	ctx := t.Context()
	exec := func(q string, args ...any) error {
		_, err := db.ExecContext(ctx, q, args...)
		return err
	}
	require.NoError(t, exec(`INSERT INTO library.issue (uid, namespace, name) VALUES ($1, 'media', 'saga-1')`, issueUID))
	require.NoError(t, exec(`UPDATE library.issue SET spec_number = '1' WHERE uid = $1`, issueUID))
	require.NoError(t, exec(`UPDATE library.issue SET deleted_seq = 0 WHERE uid = $1`, issueUID))
	assert.Equal(t, []change{{1, "A", issueUID}, {2, "M", issueUID}, {3, "D", issueUID}}, changes(t, db))
	var version, deleted int64
	require.NoError(t, db.QueryRowContext(ctx, `SELECT version, deleted_seq FROM library.issue WHERE uid = $1`, issueUID).Scan(&version, &deleted))
	assert.Equal(t, int64(3), version)
	assert.Equal(t, int64(3), deleted, "deleted_seq is the delete's sequence")

	err := exec(`UPDATE library.issue SET spec_number = '2' WHERE uid = $1`, issueUID)
	require.Error(t, err, "a deleted row takes no write")
	assert.Contains(t, err.Error(), "is deleted")

	const live = "1b7f6a2e-8f4c-4d1e-9a57-2c1d3e4f5a6b"
	require.NoError(t, exec(`INSERT INTO library.issue (uid, namespace, name) VALUES ($1, 'media', 'saga-1')`, live), "a new object under the deleted one's name")
	err = exec(`DELETE FROM library.issue WHERE uid = $1`, live)
	require.Error(t, err, "a live row is deleted by setting deleted_seq")

	require.NoError(t, exec(`DELETE FROM library.issue WHERE uid = $1`, issueUID), "the purge")
	assert.Len(t, changes(t, db), 4, "the re-create's A and nothing for the purge")
}

// TestNativeWritesCommitInSequenceOrder: a write holds its kind's head row
// until it commits, so a second write waits for it and the feed has no
// entry below one a reader has passed.
func TestNativeWritesCommitInSequenceOrder(t *testing.T) {
	st := nativeStore(t)
	db := st.DB()
	ctx := t.Context()
	first, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	_, err = first.ExecContext(ctx, `INSERT INTO library.issue (uid, namespace, name) VALUES ($1, 'media', 'a')`, issueUID)
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() {
		_, err := db.ExecContext(context.Background(), `INSERT INTO library.issue (uid, namespace, name) VALUES ('1b7f6a2e-8f4c-4d1e-9a57-2c1d3e4f5a6b', 'media', 'b')`)
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("the second write committed while the first held its sequence: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	require.NoError(t, first.Commit())
	require.NoError(t, <-done)
	got := changes(t, db)
	require.Len(t, got, 2)
	assert.Equal(t, issueUID, got[0].uid, "the first write has the first sequence")
}
