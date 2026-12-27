package auth

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/iogrid/iogrid/coordinator/shared/fault"
)

// WhileOpen lets a key through only while its workspace is open: when the owner has deleted the
// account, its keys are refused like unknown ones.
//
// closed is asked at every request, so a key that inner remembers, or that is one of our settings,
// ends with the workspace too. While it cannot be answered no request passes: a key that may have
// ended does nothing. The question has a time of its own: a request whose body is late is over
// already, and its handler says so.
func WhileOpen(inner Validator, closed func(ctx context.Context, workspaceID string) (bool, error)) Validator {
	return whileOpen{inner, closed}
}

type whileOpen struct {
	Validator
	closed func(ctx context.Context, workspaceID string) (bool, error)
}

// cannotTell: the key is good, and nobody could say whether its workspace is still open.
type cannotTell struct{ error }

func (e cannotTell) Unwrap() error { return e.error }

// Validate implements Validator.
func (v whileOpen) Validate(ctx context.Context, key string) (Identity, error) {
	id, err := v.Validator.Validate(ctx, key)
	if err != nil {
		return Identity{}, err
	}
	ctx, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer stop()
	over, err := v.closed(ctx, id.WorkspaceID)
	switch {
	case err != nil:
		return Identity{}, cannotTell{fmt.Errorf("auth: is the workspace still open: %w", err)}
	case over:
		return Identity{}, ErrInvalidKey
	}
	return id, nil
}

// answerCannotTell says that a key could not be checked, with the number of the fault.
func answerCannotTell(w http.ResponseWriter, r *http.Request, err error, writeErr func(http.ResponseWriter, int, string, string)) {
	a := fault.New(r, err, fault.TryAgain)
	code := "internal_error" // as the routes of this service say it
	if a.Code == fault.Unavailable {
		code = a.Code
		w.Header().Set("Retry-After", "10")
	}
	writeErr(w, a.Status, code, a.Message)
}
