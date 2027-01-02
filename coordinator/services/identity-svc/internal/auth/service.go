// Package auth is the brain of identity-svc: it stitches the Google OAuth
// flow + the magic-link flow + auto-merge + JWT issuance + session
// rotation into a single coherent API that the HTTP handlers call.
//
// All policy decisions (when to auto-merge, when to require step-up,
// how long tokens live) live here so handlers stay thin.
package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/mail"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/oauth/google"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/ratelimit"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/siws"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/tokens"
	sharedmail "github.com/iogrid/iogrid/coordinator/shared/mail"
	"github.com/iogrid/iogrid/coordinator/shared/server"
)

// Service orchestrates sign-in flows. Construct one per process; methods
// are safe for concurrent use.
type Service struct {
	Store   *store.Store
	Google  *google.Client
	Mail    sharedmail.Sender
	Signer  *tokens.Signer
	Limiter ratelimit.Limiter
	Logger  *slog.Logger

	BaseURL            string
	AllowedReturnHosts map[string]struct{}
	// InvitedOnly closes the installation: only an address on the list of the
	// invited signs in (invited.go).
	InvitedOnly bool

	MagicLinkTTL              time.Duration
	RefreshTokenTTL           time.Duration
	StepUpTTL                 time.Duration
	MagicLinkPerEmailPerHour  int
	MagicLinkPerIPPerHour     int
	MagicLinkUnknownIPPerHour int

	unknown server.UnknownCallers
	mails   sync.WaitGroup // those that leave after the answer

	// Notices mails the sign-in codes. Without it nobody signs in with one.
	Notices Notices

	// TellInvited is that of the Options.
	TellInvited func(ctx context.Context, tx pgx.Tx, address string) error

	// SiwsChallenges persists outstanding SIWS challenges with a 5-minute
	// TTL. Production wires the Redis-backed implementation; dev / tests
	// fall back to an in-memory store on first use.
	SiwsChallenges siws.ChallengeStore

	// Apple is the Sign-in-with-Apple identity-token validator. nil when
	// the deployment hasn't opted into Apple sign-in (tests / dev). The
	// CompleteAppleSignIn helper rejects with "not configured" rather
	// than panicking when nil.
	Apple *AppleValidator

	// AppleSubSalt is the per-deployment salt mixed into SHA-256 when
	// hashing the Apple `sub` claim for the `users.apple_sub_hash`
	// lookup column. Sourced from env APPLE_SUB_SALT at boot time.
	AppleSubSalt []byte
}

// Options bundles the constructor inputs.
type Options struct {
	Store              *store.Store
	Google             *google.Client
	Mail               sharedmail.Sender
	Signer             *tokens.Signer
	Limiter            ratelimit.Limiter
	Logger             *slog.Logger
	BaseURL            string
	AllowedReturnHosts []string
	InvitedOnly        bool
	Notices            Notices
	// TellInvited writes the mail to an address that an operator has just invited, in the transaction
	// of the invitation. Without it none is written.
	TellInvited func(ctx context.Context, tx pgx.Tx, address string) error

	MagicLinkTTL              time.Duration
	RefreshTokenTTL           time.Duration
	StepUpTTL                 time.Duration
	MagicLinkPerEmailPerHour  int
	MagicLinkPerIPPerHour     int
	MagicLinkUnknownIPPerHour int

	// Apple Sign-in collaborators. Apple may be nil in dev / unit tests
	// where the iOS path isn't exercised; CompleteAppleSignIn returns
	// "not configured" rather than panicking.
	Apple        *AppleValidator
	AppleSubSalt []byte
}

// New builds a Service from Options. Defaults are filled in for any zero
// duration so tests can omit them.
func New(o Options) *Service {
	if o.MagicLinkTTL == 0 {
		o.MagicLinkTTL = 10 * time.Minute
	}
	if o.RefreshTokenTTL == 0 {
		o.RefreshTokenTTL = 30 * 24 * time.Hour
	}
	if o.StepUpTTL == 0 {
		o.StepUpTTL = 5 * time.Minute
	}
	if o.MagicLinkPerEmailPerHour == 0 {
		o.MagicLinkPerEmailPerHour = 3
	}
	if o.MagicLinkPerIPPerHour == 0 {
		o.MagicLinkPerIPPerHour = 30
	}
	if o.MagicLinkUnknownIPPerHour == 0 {
		o.MagicLinkUnknownIPPerHour = 300
	}
	hosts := make(map[string]struct{}, len(o.AllowedReturnHosts))
	for _, h := range o.AllowedReturnHosts {
		hosts[strings.ToLower(strings.TrimSpace(h))] = struct{}{}
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	return &Service{
		Store:                     o.Store,
		Google:                    o.Google,
		Mail:                      o.Mail,
		Signer:                    o.Signer,
		Limiter:                   o.Limiter,
		Logger:                    o.Logger,
		BaseURL:                   o.BaseURL,
		AllowedReturnHosts:        hosts,
		InvitedOnly:               o.InvitedOnly,
		Notices:                   o.Notices,
		TellInvited:               o.TellInvited,
		MagicLinkTTL:              o.MagicLinkTTL,
		RefreshTokenTTL:           o.RefreshTokenTTL,
		StepUpTTL:                 o.StepUpTTL,
		MagicLinkPerEmailPerHour:  o.MagicLinkPerEmailPerHour,
		MagicLinkPerIPPerHour:     o.MagicLinkPerIPPerHour,
		MagicLinkUnknownIPPerHour: o.MagicLinkUnknownIPPerHour,
		Apple:                     o.Apple,
		AppleSubSalt:              o.AppleSubSalt,
	}
}

// --- shared types --------------------------------------------------------

// Bundle is the post-sign-in payload returned to the client. Mirrors the
// AuthBundle proto.
type Bundle struct {
	AccessToken           string
	AccessTokenExpiresAt  time.Time
	RefreshToken          string
	RefreshTokenExpiresAt time.Time
	User                  *store.User
	NewUser               bool
	Merged                bool
}

// --- Google flow --------------------------------------------------------

// StartGoogle returns the authorize URL + state token.
func (s *Service) StartGoogle(ctx context.Context, returnTo string) (string, string, error) {
	if err := s.checkReturnTo(returnTo); err != nil {
		return "", "", Refusal{err}
	}
	r, err := s.Google.Start(ctx, returnTo)
	if err != nil {
		return "", "", err
	}
	return r.AuthorizeURL, r.State, nil
}

// CompleteGoogle exchanges the code, fetches verified-secondaries, and
// mints a session (creating a User or auto-merging as needed).
func (s *Service) CompleteGoogle(ctx context.Context, code, state string, req *http.Request) (*Bundle, error) {
	id, err := s.Google.Complete(ctx, code, state)
	if errors.Is(err, google.ErrUnavailable) || errors.Is(err, google.ErrNotConfigured) {
		return nil, err
	}
	if err != nil {
		return nil, Refusal{err}
	}
	return s.signInWithGoogle(ctx, id, req)
}

func (s *Service) signInWithGoogle(ctx context.Context, id *google.Identity, req *http.Request) (*Bundle, error) {
	if !id.EmailVerified {
		return nil, Refusal{errors.New("auth: Google email not verified")}
	}
	var bundle *Bundle
	var found signedIn
	err := s.Store.WithTx(ctx, func(tx pgx.Tx) (err error) {
		found, err = s.userForSignIn(ctx, tx, SignIn{
			Kind:         store.KindGoogle,
			Email:        id.Email,
			OtherEmails:  id.VerifiedSecondaries,
			Subject:      id.Subject,
			HostedDomain: id.HostedDomain,
			Name:         id.Name,
			Picture:      id.Picture,
		})
		if err != nil {
			return err
		}
		bundle, err = s.issueBundleTx(ctx, tx, found.user, id.Email, req, found.created, found.joinedBy != "")
		return err
	})
	if err != nil {
		return nil, err
	}
	s.notifyJoined(found, id.Email)
	return bundle, nil
}

// --- Magic-link flow ----------------------------------------------------

// MagicLinkResponse is returned to the requester. accepted is always true
// when we accepted the request (anti-enumeration); errors only fire on
// malformed input and on a mailbox that has had its mails.
type MagicLinkResponse struct {
	Accepted  bool
	ExpiresIn time.Duration
}

// lastMail is how long a mail may take that leaves after the answer. The pod gives
// the service at least 30 seconds to end, and Wait waits for it.
const lastMail = 25 * time.Second

// RequestMagicLink generates a fresh token. Its hash is stored and the raw token
// mailed once the answer is given: whether a mail leaves can depend on whether
// the address has an account, and nobody who asks may see that.
func (s *Service) RequestMagicLink(ctx context.Context, email, returnTo, sourceIP string, intent store.MagicLinkIntent) (MagicLinkResponse, error) {
	// Read once: the count, the table, the mail and the log all have this value.
	email, err := plainAddress(email)
	if err != nil {
		return MagicLinkResponse{}, fmt.Errorf("auth: %w", err)
	}
	if err := s.checkReturnTo(returnTo); err != nil {
		return MagicLinkResponse{}, err
	}
	rawToken, err := tokens.Random32()
	if err != nil {
		return MagicLinkResponse{}, err
	}
	link := s.buildMagicLinkURL(rawToken, returnTo)
	subject, htmlBody, textBody, err := mail.RenderMagicLink(mail.LinkData{
		URL:       link,
		ExpiresIn: humanDuration(s.MagicLinkTTL),
		Intent:    string(intent),
	})
	if err != nil {
		return MagicLinkResponse{}, err
	}
	door := DoorAPI
	if intent == store.IntentStepUp {
		door = DoorStepUp
	}
	counted, err := s.CountMail(ctx, door, email, sourceIP)
	if err != nil {
		return MagicLinkResponse{}, err
	}
	token := &store.MagicLinkToken{
		TokenHash: tokens.SHA256Hex(rawToken),
		Email:     email,
		Intent:    intent,
		ReturnTo:  returnTo,
		ExpiresAt: time.Now().Add(s.MagicLinkTTL),
	}
	message := sharedmail.Message{To: email, Subject: subject, HTMLBody: htmlBody, TextBody: textBody}
	s.mails.Go(func() { s.mailLink(context.WithoutCancel(ctx), door, sourceIP, counted, token, message) })
	return MagicLinkResponse{Accepted: true, ExpiresIn: s.MagicLinkTTL}, nil
}

// mailLink stores the link of RequestMagicLink and sends its mail, if it may leave.
func (s *Service) mailLink(ctx context.Context, door Door, sourceIP string, counted bool, token *store.MagicLinkToken, message sharedmail.Message) {
	ctx, cancel := context.WithTimeout(ctx, lastMail)
	defer cancel()
	leaves, err := counted, error(nil)
	if !counted {
		leaves, err = s.MailLeaves(ctx, door, token.Email)
	}
	if leaves {
		if err = s.Store.CreateMagicLinkToken(ctx, nil, token); err == nil {
			err = s.Mail.Send(ctx, message)
		}
		if err != nil {
			err = errors.Join(err, s.MailFailed(ctx, door, token.Email, sourceIP, counted))
		}
	}
	if err != nil {
		s.Logger.Error("magic-link send failed", slog.String("email", token.Email), slog.String("error", err.Error()))
	}
}

// Wait returns when no mail is on its way any more.
func (s *Service) Wait() { s.mails.Wait() }

// CompleteMagicLink redeems the raw token, mints a session, and applies
// auto-merge in the magic-link → Google direction when applicable.
func (s *Service) CompleteMagicLink(ctx context.Context, rawToken string, req *http.Request) (*Bundle, error) {
	if rawToken == "" {
		return nil, Refusal{errors.New("auth: missing token")}
	}
	hash := tokens.SHA256Hex(rawToken)
	var bundle *Bundle
	var found signedIn
	var email string
	err := s.Store.WithTx(ctx, func(tx pgx.Tx) error {
		m, err := s.Store.ConsumeMagicLinkToken(ctx, tx, hash)
		if errors.Is(err, store.ErrNotFound) {
			return Refusal{errors.New("auth: token invalid or expired")}
		}
		if err != nil {
			return fmt.Errorf("auth: redeem the link: %w", err)
		}
		if m.Intent == store.IntentStepUp {
			return s.completeStepUpTx(ctx, tx, m)
		}
		email = m.Email
		if found, err = s.userForSignIn(ctx, tx, SignIn{Kind: store.KindMagicLink, Email: email}); err != nil {
			return err
		}
		bundle, err = s.issueBundleTx(ctx, tx, found.user, email, req, found.created, found.joinedBy != "")
		return err
	})
	if err != nil {
		return nil, err
	}
	s.notifyJoined(found, email)
	return bundle, nil
}

// --- Session lifecycle --------------------------------------------------

// Refresh rotates the refresh token. Each call mints a fresh access +
// refresh pair; the old refresh token ends when the new one is used, because
// the answer can be lost: a phone that changes its network keeps its sign-in.
func (s *Service) Refresh(ctx context.Context, refreshToken string, req *http.Request) (*Bundle, error) {
	if refreshToken == "" {
		return nil, Refusal{errors.New("auth: missing refresh token")}
	}
	hash := tokens.SHA256Hex(refreshToken)
	var bundle *Bundle
	err := s.Store.WithTx(ctx, func(tx pgx.Tx) error {
		sess, err := s.Store.FindSessionByRefreshHash(ctx, tx, hash)
		if errors.Is(err, store.ErrNotFound) {
			return Refusal{errors.New("auth: invalid refresh token")}
		}
		if err != nil {
			return fmt.Errorf("auth: find the session: %w", err)
		}
		if err := s.mayEnter(ctx, tx, sess.Address); err != nil {
			return err
		}
		user, err := s.Store.GetUser(ctx, tx, sess.UserID)
		if err != nil {
			return err
		}
		newToken, err := tokens.Random32()
		if err != nil {
			return err
		}
		newHash := tokens.SHA256Hex(newToken)
		newExpiry := time.Now().Add(s.RefreshTokenTTL)
		if err := s.Store.RotateSession(ctx, tx, sess.ID, hash, newHash, newExpiry); err != nil {
			return err
		}
		identifiers, err := s.Store.ListIdentifiersForUser(ctx, tx, user.ID)
		if err != nil {
			return err
		}
		access, accessExp, err := s.Signer.IssueAccessToken(user.ID, sess.ID, user.PrimaryEmail,
			user.Roles, identifierKindsToStrings(identifiers),
			sess.StepUpUntil != nil && sess.StepUpUntil.After(time.Now()),
			solanaAddressesFrom(identifiers))
		if err != nil {
			return err
		}
		bundle = &Bundle{
			AccessToken:           access,
			AccessTokenExpiresAt:  accessExp,
			RefreshToken:          newToken,
			RefreshTokenExpiresAt: newExpiry,
			User:                  user,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return bundle, nil
}

// SignOut revokes the session attached to the refresh token. Idempotent: a token
// without a live session is signed out already.
func (s *Service) SignOut(ctx context.Context, refreshToken string) error {
	hash := tokens.SHA256Hex(refreshToken)
	sess, err := s.Store.FindSessionByRefreshHash(ctx, nil, hash)
	if err == nil {
		err = s.Store.RevokeSession(ctx, nil, sess.ID)
	}
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	return err
}

// ListSessions returns every live session for the user.
func (s *Service) ListSessions(ctx context.Context, userID uuid.UUID) ([]store.Session, error) {
	return s.Store.ListSessionsForUser(ctx, nil, userID)
}

// RevokeSession revokes a single session id (must belong to the user).
func (s *Service) RevokeSession(ctx context.Context, userID, sessionID uuid.UUID) error {
	sessions, err := s.Store.ListSessionsForUser(ctx, nil, userID)
	if err != nil {
		return err
	}
	for _, sess := range sessions {
		if sess.ID == sessionID {
			return s.Store.RevokeSession(ctx, nil, sessionID)
		}
	}
	return Refusal{errors.New("auth: session not found")}
}

// --- Step-up ------------------------------------------------------------

// RequestStepUp sends step-up magic links to every primary email bound to
// the user.
func (s *Service) RequestStepUp(ctx context.Context, userID uuid.UUID, sourceIP string) error {
	user, err := s.Store.GetUser(ctx, nil, userID)
	if err != nil {
		return err
	}
	_, err = s.RequestMagicLink(ctx, user.PrimaryEmail, "", sourceIP, store.IntentStepUp)
	return err
}

// completeStepUpTx executes inside the WithTx of CompleteMagicLink when
// the token had intent=step_up. Returns an error to roll back if the
// session-bind cannot be persisted; we don't issue a fresh access token
// (the existing access token is still valid, only step_up_until changes).
func (s *Service) completeStepUpTx(ctx context.Context, tx pgx.Tx, m *store.MagicLinkToken) error {
	if m.UserID == nil {
		return Refusal{errors.New("auth: step-up token missing user binding")}
	}
	// Step-up applies to the user's most-recent live session. Real-world
	// UX should pass the session id explicitly, but the proto contract
	// only carries the token, so we fall back to "freshest session".
	sessions, err := s.Store.ListSessionsForUser(ctx, tx, *m.UserID)
	if err != nil {
		return err
	}
	if len(sessions) == 0 {
		return Refusal{errors.New("auth: no live session to step-up")}
	}
	until := time.Now().Add(s.StepUpTTL)
	return s.Store.MarkSessionStepUp(ctx, tx, sessions[0].ID, until)
}

// --- helpers ------------------------------------------------------------

// issueBundleTx creates a session row, signs an access token, and returns
// the bundle. Must be called inside the same tx as the user/identifier
// inserts so partial sign-ins never leak. `address` is what this very sign-in has
// proven, empty when it proves none: it decides whether the person may come in.
func (s *Service) issueBundleTx(ctx context.Context, tx pgx.Tx, user *store.User, address string, req *http.Request, newUser, merged bool) (*Bundle, error) {
	if err := s.mayEnter(ctx, tx, address); err != nil {
		return nil, err
	}
	if err := s.Store.UpdateLastLogin(ctx, tx, user.ID); err != nil {
		return nil, err
	}
	rawRefresh, err := tokens.Random32()
	if err != nil {
		return nil, err
	}
	refreshHash := tokens.SHA256Hex(rawRefresh)
	refreshExpiry := time.Now().Add(s.RefreshTokenTTL)
	ip, ua := requestMetadata(req)
	sess := &store.Session{
		UserID:           user.ID,
		RefreshTokenHash: refreshHash,
		IP:               ip,
		UserAgent:        ua,
		ExpiresAt:        refreshExpiry,
		Address:          address,
	}
	if err := s.Store.CreateSession(ctx, tx, sess); err != nil {
		return nil, err
	}
	identifiers, err := s.Store.ListIdentifiersForUser(ctx, tx, user.ID)
	if err != nil {
		return nil, err
	}
	access, accessExp, err := s.Signer.IssueAccessToken(user.ID, sess.ID, user.PrimaryEmail,
		user.Roles, identifierKindsToStrings(identifiers), false,
		solanaAddressesFrom(identifiers))
	if err != nil {
		return nil, err
	}
	return &Bundle{
		AccessToken:           access,
		AccessTokenExpiresAt:  accessExp,
		RefreshToken:          rawRefresh,
		RefreshTokenExpiresAt: refreshExpiry,
		User:                  user,
		NewUser:               newUser,
		Merged:                merged,
	}, nil
}

// notifyJoined tells the owner of a user that a sign-in of a new kind now leads
// to it: at the addresses that the sign-in has proven, and at the primary one
// when it is proven too. Best effort, after the commit: a mail server that is
// down must never block a sign-in.
func (s *Service) notifyJoined(found signedIn, email string) {
	if s.Mail == nil || found.joinedBy == "" {
		return
	}
	email, _ = sharedmail.Forms(email)
	primaryEmail, _ := sharedmail.Forms(found.user.PrimaryEmail)
	s.mails.Go(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		to := []string{found.joinedBy, email}
		identifiers, err := s.Store.ListIdentifiersForUser(ctx, nil, found.user.ID)
		if err != nil {
			s.Logger.Warn("merge notice goes to the addresses of the sign-in alone", slog.String("error", err.Error()))
		}
		if slices.ContainsFunc(identifiers, func(known store.Identifier) bool {
			address, _ := sharedmail.Forms(known.Email)
			return known.Verified && strings.EqualFold(address, primaryEmail)
		}) {
			to = append(to, primaryEmail)
		}
		for _, addr := range dedup(to) {
			subject, htmlBody, textBody, err := mail.RenderMergeNotice(mail.MergeNoticeData{
				MatchedEmail: found.joinedBy,
				PrimaryEmail: primaryEmail,
			})
			if err != nil {
				continue
			}
			if err := s.Mail.Send(ctx, sharedmail.Message{To: addr, Subject: subject, HTMLBody: htmlBody, TextBody: textBody}); err != nil {
				s.Logger.Warn("merge notice send failed", slog.String("to", addr), slog.String("error", err.Error()))
			}
		}
	})
}

// buildMagicLinkURL builds the public URL the user will click. We put the
// raw token in the path so server-side referrer-leakage risks are limited
// (browsers don't send query strings as Referer to off-origin links, but
// some user-agents log them in history).
func (s *Service) buildMagicLinkURL(token, returnTo string) string {
	u, _ := url.Parse(s.BaseURL)
	q := url.Values{"token": {token}}
	if returnTo != "" {
		q.Set("return_to", returnTo)
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/v1/auth/magic-link/complete"
	u.RawQuery = q.Encode()
	return u.String()
}

// checkReturnTo defends against open-redirect by requiring return_to's
// host to be in the allowlist (or empty, which means "use default").
func (s *Service) checkReturnTo(returnTo string) error {
	if returnTo == "" {
		return nil
	}
	u, err := url.Parse(returnTo)
	if err != nil {
		// Not the error of net/url: package fault does not know it as one about the request.
		return errors.New("auth: return_to is no address that can be read")
	}
	if u.Host == "" {
		// Relative URL — safe.
		return nil
	}
	host := strings.ToLower(u.Hostname())
	if _, ok := s.AllowedReturnHosts[host]; !ok {
		return fmt.Errorf("auth: return_to host %q not allowed", host)
	}
	return nil
}

// requestMetadata extracts source IP + user-agent. Defensive against nil
// requests (CLI tests).
func requestMetadata(req *http.Request) (net.IP, string) {
	if req == nil {
		return nil, ""
	}
	// PostgreSQL takes UTF-8 only, and a header can hold any byte.
	return net.ParseIP(server.ClientIP(req.Header, req.RemoteAddr)), strings.ToValidUTF8(req.UserAgent(), "?")
}

func identifierKindsToStrings(idents []store.Identifier) []string {
	out := make([]string, 0, len(idents))
	for _, i := range idents {
		out = append(out, string(i.Kind))
	}
	return out
}

// solanaAddressesFrom extracts the base58 addresses of every KindSolana
// identifier in the slice. Returns nil (not an empty slice) when none
// exist so the JWT claim is omitted by `omitempty` rather than encoded
// as an empty array — downstream JS / Go deserializers handle nil
// uniformly but `[]` triggers a "no wallet" branch in some clients.
func solanaAddressesFrom(idents []store.Identifier) []string {
	var out []string
	for _, i := range idents {
		if i.Kind == store.KindSolana && i.Subject != "" {
			out = append(out, i.Subject)
		}
	}
	return out
}

func dedup(in []string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(in))
	for _, v := range in {
		if v == "" {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

func humanDuration(d time.Duration) string {
	if d >= time.Hour {
		return fmt.Sprintf("%d hours", int(d/time.Hour))
	}
	if d >= time.Minute {
		return fmt.Sprintf("%d minutes", int(d/time.Minute))
	}
	return d.String()
}

// isUniqueViolation reports whether err is a Postgres unique constraint
// violation. Used to convert race losses into idempotent successes.
func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}
