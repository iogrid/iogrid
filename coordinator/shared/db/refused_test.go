package db

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestRefused(t *testing.T) {
	const mark = "someone@example.org"
	for code, want := range map[string]string{
		"22021": "the database refuses it, SQLSTATE 22021 usage_event workload_type",
		"23514": "the database refuses it, SQLSTATE 23514 usage_event workload_type",
		"40001": "", // two transactions met
		"42P01": "", // the table comes with a migration
		"53100": "", // the disk is full
		"57P01": "", // the server stops
	} {
		reason, forGood := Refused(fmt.Errorf("insert: %w", &pgconn.PgError{
			Code: code, Message: mark, Detail: "Failing row contains (" + mark + ")", TableName: "usage_event", ColumnName: "workload_type",
		}))
		if reason != want || forGood != (want != "") || strings.Contains(reason, mark) {
			t.Errorf("%s: %v %q", code, forGood, reason)
		}
	}
	for _, err := range []error{nil, context.DeadlineExceeded} {
		if reason, forGood := Refused(err); forGood || reason != "" {
			t.Errorf("%v: %q", err, reason)
		}
	}
}
