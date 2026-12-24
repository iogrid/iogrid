package db

import (
	"errors"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

// Refused says that the database will never take these values, however often it is
// tried: they are not possible (class 22) or not allowed (class 23). The reason names
// the rule and no value; the message of the database has the value in it.
func Refused(err error) (reason string, forGood bool) {
	var refused *pgconn.PgError
	if !errors.As(err, &refused) || !strings.HasPrefix(refused.Code, "22") && !strings.HasPrefix(refused.Code, "23") {
		return "", false
	}
	parts := []string{"the database refuses it, SQLSTATE", refused.Code}
	for _, name := range []string{refused.TableName, refused.ColumnName, refused.ConstraintName} {
		if name != "" {
			parts = append(parts, name)
		}
	}
	return strings.Join(parts, " "), true
}
