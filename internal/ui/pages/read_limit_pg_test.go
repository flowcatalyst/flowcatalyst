//go:build integration

package pages

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/go-sdk/usecase"
)

// Against Postgres: a query that outlives the limit is refused promptly as too
// broad, and the database stops running it (the statement is cancelled, not
// left to finish behind an abandoned request).
func TestBoundedReadStopsTheQueryInPostgres(t *testing.T) {
	pool := testpg.Pool(t)
	ctx := context.Background()

	started := time.Now()
	_, err := boundedRead(ctx, 200*time.Millisecond, func(ctx context.Context) (int, error) {
		var n int
		// The comment tags the statement so the check below can find it.
		err := pool.QueryRow(ctx, `SELECT 1 /* bounded-read-probe */ FROM pg_sleep(20)`).Scan(&n)
		return n, err
	})
	var uc *usecase.Error
	require.ErrorAs(t, err, &uc)
	assert.Equal(t, tooBroadCode, uc.Code)
	assert.Less(t, time.Since(started), 5*time.Second, "the page is answered at the limit, not when the query ends")

	require.Eventually(t, func() bool {
		var running int
		if err := pool.QueryRow(ctx,
			`SELECT count(*) FROM pg_stat_activity
			  WHERE state = 'active' AND pid <> pg_backend_pid()
			    AND query LIKE '%bounded-read-probe%pg_sleep%'`).Scan(&running); err != nil {
			return false
		}
		return running == 0
	}, 5*time.Second, 100*time.Millisecond, "the statement is no longer running in the database")
}
