// Package kept says what a service keeps about one person, for the file that they get when they ask to
// see it. A service names its tables and whose a row is; the whole row goes in, so a column that somebody
// adds later is in the file by itself. erasetest.Shows finds a table that is not named.
package kept

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/shared/fault"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

// Path is the door of every service that keeps something about people.
const Path = "/internal/v1/people/kept"

// Most is how many rows of one table go into a file, the newest. The file says of how many.
const Most = 10_000

// Person is whom it is about.
type Person struct {
	ID         uuid.UUID   `json:"user_id"`
	Workspaces []uuid.UUID `json:"workspace_ids"`
	Mails      []string    `json:"mails"`
}

// Table is one table, or some of its rows: a table may be named twice.
type Table struct {
	Name string
	// What it is, in words for the person.
	What string
	// Whose is the condition for a row x: the_person is a uuid, the_workspaces a uuid[], the_mails a
	// text[] in small letters.
	Whose string
	// Without are the columns that stay out, with blanks between them, because they are a secret, the hash
	// of one, or somebody else. "column.field" is a field within JSON.
	Without string
	// Instead is for columns, or fields within JSON, that not every row shows as they are: what stands in
	// the file is this expression for a row x, as text. Where it is NULL there is nothing.
	Instead map[string]string
	// Newest is the column to sort by where a person may have many rows.
	Newest string
}

// Part is what the file has of one table.
type Part struct {
	Name string            `json:"name"`
	What string            `json:"what"`
	Rows []json.RawMessage `json:"rows"`
	Of   int64             `json:"of"`
}

// Answer is what a service says. Not has sentences about what it has and does not show, and why.
type Answer struct {
	Tables []Part   `json:"tables"`
	Not    []string `json:"not"`
}

// DB is a pool.
type DB interface {
	BeginTx(ctx context.Context, o pgx.TxOptions) (pgx.Tx, error)
}

// Read reads them all as they were at one moment. A table that is not there yet has nothing.
func Read(ctx context.Context, db DB, tables []Table, of Person) ([]Part, error) {
	if of.Workspaces == nil {
		of.Workspaces = []uuid.UUID{}
	}
	mails := []string{}
	for _, m := range of.Mails {
		if m = strings.ToLower(strings.TrimSpace(m)); m != "" {
			mails = append(mails, m)
		}
	}
	tx, err := db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	all := []Part{}
	for _, t := range tables {
		var there bool
		if err := tx.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, t.Name).Scan(&there); err != nil {
			return nil, err
		}
		if !there {
			continue
		}
		rows, err := tx.Query(ctx, t.query(), of.ID, of.Workspaces, mails)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", t.Name, err)
		}
		p := Part{Name: t.Name, What: t.What, Rows: []json.RawMessage{}}
		var row []byte
		if _, err := pgx.ForEachRow(rows, []any{&row, &p.Of}, func() error {
			p.Rows = append(p.Rows, append(json.RawMessage(nil), row...))
			return nil
		}); err != nil {
			return nil, fmt.Errorf("%s: %w", t.Name, err)
		}
		if len(p.Rows) > 0 {
			all = append(all, p)
		}
	}
	return all, nil
}

// path is a name of Without or Instead as jsonb wants it.
func path(name string) string { return "'{" + strings.ReplaceAll(name, ".", ",") + "}'" }

// OnlyTheirs is an Instead for columns with the id of a user, in a workspace that has several people: the
// file has the id of its person, and of nobody else.
func OnlyTheirs(columns ...string) map[string]string {
	out := map[string]string{}
	for _, name := range columns {
		out[name] = "CASE WHEN to_jsonb(x) #>> " + path(name) + " = the_person::text THEN the_person END"
	}
	return out
}

func (t Table) query() string {
	row := "to_jsonb(x)"
	for _, out := range strings.Fields(t.Without) {
		row += " #- " + path(out)
	}
	for _, name := range slices.Sorted(maps.Keys(t.Instead)) {
		row = "jsonb_set(" + row + ", " + path(name) + ", COALESCE(to_jsonb((" + t.Instead[name] + ")::text), 'null'))"
	}
	sorted := ""
	if t.Newest != "" {
		sorted = " ORDER BY x." + t.Newest + " DESC"
	}
	return `WITH who AS (SELECT $1::uuid AS the_person, $2::uuid[] AS the_workspaces, $3::text[] AS the_mails)
		SELECT jsonb_strip_nulls(` + row + `)::text, count(*) OVER () FROM ` + t.Name + ` x, who WHERE (` + t.Whose + `)` +
		sorted + fmt.Sprintf(" LIMIT %d", Most)
}

// Keeper is a store that keeps something about people. One in memory is none.
type Keeper interface{ Kept() http.HandlerFunc }

// Handler answers POST Path {"user_id","workspace_ids","mails"}. Who may ask is for the service to say.
func Handler(db DB, tables []Table, not ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var of Person
		if err := json.NewDecoder(r.Body).Decode(&of); err != nil || of.ID == uuid.Nil {
			svcauth.Error(w, http.StatusBadRequest, "invalid_argument", `the body is {"user_id": "…", "workspace_ids": ["…"], "mails": ["…"]}`)
			return
		}
		parts, err := Read(r.Context(), db, tables, of)
		if err != nil {
			f := fault.New(r, err, fault.TryAgain)
			svcauth.Error(w, f.Status, f.Code, f.Message)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(Answer{Tables: parts, Not: append([]string{}, not...)})
	}
}
