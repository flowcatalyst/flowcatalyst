package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOutboxSourceKind(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"postgres://app@db/app":            "postgres",
		"postgresql://app@db/app":          "postgres",
		"host=db user=app dbname=app":      "postgres",
		"mysql://app:pw@db:3306/app":       "mysql",
		"MariaDB://app@db/app":             "mysql",
		"app:pw@tcp(db:3306)/app":          "mysql",
		"app:pw@unix(/tmp/mysql.sock)/app": "mysql",
	} {
		got, err := outboxSourceKind(in, "")
		require.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}
	got, err := outboxSourceKind("postgres://app@db/app", "mariadb")
	require.NoError(t, err)
	assert.Equal(t, "mysql", got, "FC_OUTBOX_DB_TYPE decides")
	_, err = outboxSourceKind("postgres://app@db/app", "mongo")
	require.Error(t, err)
}
