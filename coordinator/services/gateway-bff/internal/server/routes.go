// Package server wires the gateway-bff route tree onto the shared chi
// router. The Mount function is the only public entry point — main()
// calls it via shared/server.Run.
//
// Route conventions:
//
//	/api/v1/me                     —  GET   (auth required)
//	/api/v1/account/*              —  POST  (mostly anon — sign-in flows)
//	/api/v1/provide/*              —  GET/POST (auth, provider role)
//	/api/v1/customer/*             —  GET/POST/DELETE (auth, customer role)
//	/api/v1/admin/*                —  any  (auth, ADMIN role)
//	/api/v1/vpn/*                  —  GET/POST (auth)
//	/api/v1/earn/open              —  GET   (anon)
//	/v1/builds*, /v1/xcode-versions — any  (anon — 403, only with BUILDS_OFF)
//
// Cross-cutting middleware (CORS, JWT parse, rate-limit) is layered
// once at the top of the v1 sub-router.
package server

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/clients"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/config"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/cors"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/handlers"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/ratelimit"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

// Deps bundles everything Mount needs. Constructed at boot in main.go.
type Deps struct {
	Config        *config.Config
	Clients       *clients.Set
	Verifier      auth.Verifier
	APIKeyStore   handlers.APIKeyStore
	AuthedLimiter *ratelimit.Limiter
	AnonLimiter   *ratelimit.Limiter
	Logger        *slog.Logger
	// VPNGateway is optional; when present the BFF surfaces
	// /api/v1/vpn/config-for-platform proxying to the vpn-gateway pod.
	VPNGateway *handlers.VPNGatewayProxy
	// Transparency is optional; when present the BFF accepts the
	// antiabuse-svc CronJob's POST at /api/v1/transparency/publish
	// and serves the cached snapshots at /status/transparency/*.
	Transparency handlers.TransparencyStore
	// TransparencyPublishToken, when set, is accepted as a Bearer token
	// on POST /api/v1/transparency/publish, next to Config.ServiceToken
	// (which is what the CronJob sends). No manifest sets it.
	TransparencyPublishToken string
	// Workspaces is the optional client over identity-svc's
	// WorkspaceService. When nil the /api/v1/workspaces tree returns
	// 503 — useful in dev environments where identity-svc isn't up.
	Workspaces handlers.WorkspaceClient
	// OffRamp is the thin HTTP proxy to billing-svc's off-ramp routes.
	// When nil the /api/v1/offramp/* + webhook routes return 503.
	OffRamp *handlers.OffRampProxy
	// TelemetrySvcURL backs the public /status/posture + /status/uptime
	// proxy (#674). When empty those routes return 503.
	TelemetrySvcURL string
	// Callers counts which service names a user or publishes the report.
	Callers *workload.Receiver
	// Transport shows other services which one this is. nil: the default one.
	Transport http.RoundTripper
}

// LargerBodies are the routes that take another size of a body than the usual one.
var LargerBodies = map[string]int64{
	"POST /api/v1/wallet-proofs":                   4 << 10, // less: a proof has 1 KB
	"POST /api/v1/webhooks/offramp/{providerName}": 1 << 20, // as billing-svc
	"POST /api/v1/webhooks/ping":                   1 << 20, // as billing-svc
	// The owner of a home pastes the addresses that it does not serve: 1 MB is 40,000 of them.
	"POST /api/v1/provide/schedule": 1 << 20,
}

// Mount builds the routes from the supplied Deps. Pass the returned
// function as shared.server.Options.Mount.
func Mount(deps Deps) func(chi.Router) {
	if deps.Logger == nil {
		deps.Logger = slog.Default()
	}
	api := handlers.New(deps.Clients, deps.APIKeyStore, deps.Logger)
	api.VPNGateway = deps.VPNGateway
	api.Transparency = deps.Transparency
	if api.Transparency == nil {
		// Default in-memory store so the CronJob POST never 503s in
		// the dev-mode boot path. Production main.go can override
		// with a Redis/DB-backed implementation.
		api.Transparency = handlers.NewMemoryTransparencyStore()
	}
	api.Workspaces = deps.Workspaces
	api.OffRamp = deps.OffRamp
	api.HTTPClient.Transport = deps.Transport
	api.TelemetrySvcURL = deps.TelemetrySvcURL
	api.BuildsOff = deps.Config.BuildsOff
	api.ProxyEndpoint = deps.Config.ProxyEndpoint
	// Phase 0: default to an in-memory customer-onboard store so
	// POST /api/v1/onboard/customer works end-to-end without further
	// wiring. Phase 1 swaps this for the identity-svc-backed impl.
	if api.CustomerOnboardStore == nil {
		api.CustomerOnboardStore = handlers.NewMemoryCustomerOnboardStore()
	}
	// Ten install commands per user and hour, on each replica.
	pairingLimiter := ratelimit.NewPer(10, time.Hour)
	// Whoever guesses the code of a program that waits has so many tries. One yes takes two calls.
	connectLimiter := ratelimit.NewPer(20, 10*time.Minute)
	// Keys of the VPN, one for each device that somebody signs in.
	deviceLimiter := ratelimit.NewPer(20, time.Hour)
	// The proofs of Ping, on each replica: many phones may share the address of one carrier, and
	// one ask needs one proof, or a few when an answer was lost.
	proofsOfCaller, proofsOfAsk := ratelimit.NewPer(60, 10*time.Minute), ratelimit.NewPer(10, time.Minute)

	return func(r chi.Router) {
		// Index lives under /v1 for symmetry with the other services
		// (it predates the BFF's customer-facing /api/v1/* tree).
		r.Route("/v1", func(r chi.Router) {
			r.Get("/", indexHandler)
			if deps.Config.BuildsOff { // the paths of build-gateway, which is not there
				for _, path := range []string{"/xcode-versions", "/builds", "/builds/*"} {
					r.HandleFunc(path, buildsOff)
				}
			}
		})

		// Public transparency endpoints — unauthenticated by design
		// (the docs/LEGAL.md commitment is to publish these).
		r.Route("/status/transparency", func(r chi.Router) {
			r.Get("/", api.ListTransparencyReports)
			r.Get("/{year}/{quarter}", api.GetTransparencyReport)
		})

		// Public status-page feeds (#674) — unauthenticated by design: a
		// status page must answer while sign-in (or anything else) is
		// down. Read-only proxies onto telemetry-svc's pinned paths.
		r.Get("/status/posture", api.StatusPosture)
		r.Get("/status/uptime", api.StatusUptime)

		r.Route("/api/v1", func(r chi.Router) {
			r.Use(handlers.NoStore)
			if len(deps.Config.CORSAllowedOrigins) > 0 {
				r.Use(cors.Middleware(cors.Options{
					AllowedOrigins: deps.Config.CORSAllowedOrigins,
				}))
			}
			r.Use(auth.Middleware(deps.Verifier, deps.Logger, deps.Callers))
			// Bridge auth.Claims → clients.CallerClaims so every
			// outbound Connect-RPC call automatically forwards the
			// caller's identity through the header-forwarding
			// interceptor (issue #321). MUST sit directly after
			// auth.Middleware so the claims it set are visible.
			r.Use(clients.PropagateClaimsMiddleware)
			if deps.AuthedLimiter != nil && deps.AnonLimiter != nil {
				// It has one bucket only, so nothing has to reap it.
				unknown := ratelimit.New(deps.Config.AnonymousUnknownIPRatePerSec, deps.Config.AnonymousUnknownIPBurst, 0)
				limit := ratelimit.Middleware(deps.AuthedLimiter, deps.AnonLimiter, unknown, deps.Logger)
				r.Use(exceptOurServices(limit, deps.Config.ServiceToken, deps.TransparencyPublishToken))
			}
			r.Use(api.StillHere)

			// /me ---------------------------------------------------------
			r.Get("/me", api.GetMe)
			// DELETE /me only points to /me/leaving. DELETE
			// /me/identifiers/{id} unbinds one identifier without
			// orphaning the account (closes #196).
			r.Delete("/me", api.DeleteMyAccount)
			// EnsureMyIdentifier takes the e-mail or wallet it stores as
			// verified from the body, so only the web's server may call it.
			r.With(serviceTokenOnly(deps.Config.ServiceToken)).Post("/me/identifiers", api.EnsureMyIdentifier)
			r.Delete("/me/identifiers/{id}", api.RemoveMyIdentifier)
			for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodDelete} {
				r.Method(method, "/me/leaving", http.HandlerFunc(api.Leaving))
			}
			r.Get("/me/wishes", api.MyWishes)
			r.Delete("/me/wishes/{what}", api.MyWishes)
			// PUT /me/preferred-landing-role — EPIC #422 /welcome
			// picker. JSON forward to identity-svc's chi route via the
			// service-token shim. Identity-svc owns the enum-cast
			// validation; gateway-bff is a thin transparent proxy.
			r.Put("/me/preferred-landing-role", api.SetMyPreferredLandingRole)

			// /account ----------------------------------------------------
			r.Route("/account", func(r chi.Router) {
				r.Post("/sign-in/google", api.StartGoogleSignIn)
				r.Post("/sign-in/google/complete", api.CompleteGoogleSignIn)
				r.Post("/sign-in/magic", api.RequestMagicLink)
				r.Post("/sign-in/magic/complete", api.CompleteMagicLink)
				r.Post("/sign-out", api.SignOut)
				// Sessions surface (issue #322). GET lists every active
				// session for the caller (with is_current on the row
				// matching this browser's session id). DELETE revokes
				// one. The caller's own current session is refused —
				// the user must sign out via /sign-out so the refresh
				// cookie clears alongside the server-side revocation.
				r.Get("/sessions", api.ListSessionsForAccount)
				r.Delete("/sessions/{id}", api.RevokeAccountSession)

				// Wallets surface (issue #326). Real backing for the
				// /account/wallets page — the $GRID payout target.
				// Replaces the Phase 0 stubs that used to live under
				// /identity/wallets in this same router. Auth gate is
				// inherited from the outer /api/v1 group; the inner
				// chi router does not add a separate RequireAuth so
				// the surface keeps a single response shape on 401.
				r.Route("/wallets", func(r chi.Router) {
					r.Use(auth.RequireAuth)
					r.Get("/", api.ListWallets)
					r.Post("/", api.BindWallet)
					r.Post("/challenge", api.IssueWalletChallenge)
					r.Delete("/{address}", api.UnbindWallet)
				})

				// Notification-preferences surface (#631). GET reads the
				// caller's stored channel toggles; POST persists them.
				// Both forward to identity-svc's notification-prefs routes
				// via the service-token shim (durable, server-side).
				r.Route("/notifications", func(r chi.Router) {
					r.Use(auth.RequireAuth)
					r.Get("/", api.GetNotificationPrefs)
					r.Post("/", api.SaveNotificationPrefs)
				})
			})

			// What somebody leaves who has no invitation, and who may be anybody: identity-svc
			// limits it by the address and the caller, and mails nothing.
			r.Post("/ask", api.Ask)
			r.Post("/tell-me", api.TellMe)

			// The application on a computer asks it before anybody has signed in.
			r.Get("/earn/open", handlers.EarnOpen(deps.Config.EarnOpen))

			// /onboard ----------------------------------------------------
			// /customer is the self-service B2B customer signup endpoint —
			// docs/ROADMAP.md Phase 0 deliverable B. Reserves a workspace
			// handle + mints the first API key + returns the proxy entry
			// point. Plaintext API key returned ONCE.
			// A provider's machine is added with /provide/pairing-tokens.
			r.With(auth.RequireAuth).Post("/onboard/customer", api.OnboardCustomer)

			// /provide ----------------------------------------------------
			r.Route("/provide", func(r chi.Router) {
				r.Use(auth.RequireAuth)
				r.Get("/dashboard", api.GetProviderDashboard)
				r.Get("/schedule", api.GetProviderSchedule)
				r.Post("/schedule", api.UpdateProviderSchedule)
				r.Get("/audit/stream", api.StreamProviderAudit)
				// What he earned with all his Macs, from the ledger (ADR 0009).
				r.Get("/earnings", api.Earnings(""))
				r.Get("/earnings/builds", api.Earnings("/builds"))
				// Where it goes: his balance or his wallet.
				r.Get("/earnings/choice", api.Earnings("/choice"))
				r.Put("/earnings/choice", api.ChooseEarnings)
				// The wallet his share is paid to.
				r.Get("/earnings/wallet", api.Earnings("/wallet"))
				r.Post("/earnings/wallet", api.SetWallet)
				r.Post("/earnings/wallet/ask", api.AskForWallet)
				r.Post("/earnings/wallet/undo", api.UndoWallet)
				// The same wallet, connected with Ping, and taken off again.
				r.Post("/earnings/wallet/connect", api.ConnectPing)
				r.Get("/earnings/wallet/connect/{id}", api.ConnectingPing)
				r.Post("/earnings/wallet/connect/{id}", api.ConnectingPing)
				r.Delete("/earnings/wallet/connect/{id}", api.ConnectingPing)
				r.Post("/earnings/wallet/disconnect", api.DisconnectWallet)
				// payout-method is the user's election
				// (CASH_USDC | FREE_VPN | CHARITY | UNSPECIFIED).
				r.Get("/payout-method", api.GetProviderPayoutMethod)
				r.Put("/payout-method", api.SetProviderPayoutMethod)
				// Per-owner primary-daemon picker (#325). Used by the
				// schedule editor when the caller owns ≥2 paired
				// daemons. PUT body: {"provider_id":"<UUID>"} —
				// providers-svc validates ownership in SQL.
				r.Put("/primary-provider", api.SetPrimaryProvider)
				// Yes or no to a version of the terms for owners.
				r.Post("/terms", api.AnswerTerms)
				// What an owner does with one of his machines; providers-svc
				// checks that it is his.
				r.Post("/machines/{id}/build-check", api.AskForBuildCheck)
				r.Post("/machines/{id}/switch-off", api.SwitchOff)
				r.Post("/machines/{id}/pause", api.PauseMachine)
				r.Post("/machines/{id}/program", api.WantProgram)
				r.Post("/machines/{id}/other-computer", api.OtherComputer)
				r.Delete("/machines/{id}", api.RemoveMachine)
				// The token inside the install command on /onboard, and what
				// became of it (#859).
				r.With(ratelimit.PerUser(pairingLimiter)).
					Post("/pairing-tokens", api.IssuePairingToken)
				r.Get("/pairing-tokens/{id}", api.PairingState)
			})

			// /customer ---------------------------------------------------
			r.Route("/customer", func(r chi.Router) {
				r.Use(auth.RequireAuth)
				r.Post("/api-keys", api.CreateAPIKey)
				r.Get("/api-keys", api.ListAPIKeys)
				r.Delete("/api-keys/{id}", api.DeleteAPIKey)
				// A program asks for a key, and a person answers (ADR 0023).
				r.With(ratelimit.PerUser(connectLimiter)).Post("/connect/look", api.LookAtProgram)
				r.With(ratelimit.PerUser(connectLimiter)).Post("/connect", api.AnswerProgram)
				r.Get("/usage", api.GetCustomerUsage)
				r.Post("/workloads", api.SubmitWorkload)
				r.Get("/workloads", api.ListWorkloads)
				r.Get("/workloads/{id}/events", api.StreamWorkloadEvents)
				// /customer/vpn/sessions (#541) — active VPN sessions for
				// the signed-in customer. Forwards customer_id from the
				// authenticated session (NOT a wire param) to prevent
				// cross-customer reads.
				r.Get("/vpn/sessions", api.ListCustomerVPNSessions)
				// What a workspace has, what runs now holds of it, and what
				// changed it. For every member.
				r.Get("/billing/balance", api.Balance)
				// Tokens, bought through Ping (ADR 0004, section 7). Only an
				// owner or admin of the workspace.
				r.Get("/billing/topups", api.TopUps)
				r.Post("/billing/topups", api.BuyTopUp)
				r.Post("/billing/topups/{id}/cancel", api.CancelTopUp)
				// A month of the VPN without a limit, paid from the balance (ADR 0004, section 10).
				r.Post("/billing/vpn-months", api.BuyVPNMonth)
				r.Post("/billing/vpn-months/paid", api.VPNMonthPaid)
				// Tokens to the wallet of the owner or admin who asks (ADR 0004, section 9).
				r.Get("/billing/sends", api.Sends)
				r.Post("/billing/sends", api.SendToWallet)
				// The prepaid credit that builds and phones draw on (ADR 0004).
				r.Get("/credit", api.CustomerCredit)
				r.Get("/builds", api.Builds)
				// The page of one build, and the way of its app to the customer's own TestFlight (ADR 0031).
				r.Get("/builds/{id}", api.OneBuild)
				r.Get("/builds/{id}/shown/{name}", api.BuildShown)
				r.Get("/builds/{id}/testflight", api.BuildUploads)
				r.Post("/builds/{id}/testflight", api.SendToTestFlight)
				r.Get("/apple-key", api.AppleKey)
				r.Put("/apple-key", api.SetAppleKey)
				r.Delete("/apple-key", api.AppleKey)
				// The links that install the app of a build on an iPhone (ADR 0005).
				r.Post("/builds/{id}/install-links", api.CreateInstallLink)
				r.Get("/builds/{id}/install-links", api.InstallLinks)
				r.Delete("/builds/{id}/install-links", api.InstallLinks)
				r.Delete("/builds/{id}/install-links/{link}", api.WithdrawInstallLink)
				r.Get("/phones", api.Phones)
				r.Post("/phones", api.MakePhone)
				r.Get("/phones/apps", api.PhoneApps)
				r.Post("/phones/apps", api.SendPhoneApp)
				r.Get("/phones/{id}", api.Phone)
				r.Patch("/phones/{id}", api.ChangePhone)
				r.Delete("/phones/{id}", api.Phone)
				r.Post("/phones/{id}/open", api.OpenPhone)
				r.Post("/phones/{id}/apps", api.AddPhoneApp)
				r.Delete("/phones/{id}/apps/{app}", api.RemovePhoneApp)
				r.Post("/phones/{id}/pause", api.PhoneStep("pause"))
				r.Post("/phones/{id}/tell", api.TellPhone)
				r.Post("/phones/{id}/bring-back", api.PhoneStep("bring-back"))
				// The links with which a workspace shows an app to others.
				r.Get("/links", api.Links)
				r.Post("/links", api.MakeLink)
				r.Delete("/links/{id}", api.EndLink)
				r.Delete("/links/{id}/visits/{visit}", api.EndLink)
				// Its programs on other people's computers (ADR 0014).
				r.Get("/programs", api.ListPrograms)
				r.Post("/programs", api.StartProgram)
				r.Get("/programs/{id}", api.OneProgram)
				r.Delete("/programs/{id}", api.OneProgram)
				r.Get("/programs/{id}/logs", api.ProgramLog)
			})

			// /admin ------------------------------------------------------
			r.Route("/admin", func(r chi.Router) {
				r.Use(auth.RequireRole("ADMIN"), api.Acts())
				// What administrators have done and whom they have looked at.
				r.Get("/acts", api.OfIdentity("/internal/v1/acts"))
				// The VPN: its computers, its customers, which goes over which, and how much.
				r.Get("/network", api.Network("network"))
				r.Get("/network/connections", api.Network("connections"))
				r.Get("/network/traffic", api.Network("traffic"))
				r.Get("/network/health", api.Network("health"))
				r.Get("/network/used-up", api.Network("used-up"))
				// No new free numbers from a network for a time.
				r.Put("/network/stops", api.Network("network-stops"))
				// Whether the VPN of a customer is stopped: he gets no connection until it is lifted.
				r.Get("/vpn/customers/{id}/stop", api.StopVPN)
				r.Put("/vpn/customers/{id}/stop", api.StopVPN)
				// The rest of the work: what each computer does, who has ordered what, how much.
				r.Get("/work/offers", api.Work("offers"))
				r.Get("/work/orders", api.Work("orders"))
				r.Get("/work/days", api.Work("days"))
				r.Get("/work/health", api.Work("health"))
				r.Get("/ai/health", api.AIHealth)
				r.Get("/abuse-queue", api.ListAbuseQueue)
				// Operator earnings lookup (#758): the headline earnings
				// + settled on-chain $GRID for ANY provider by UUID — the
				// cross-provider visibility an operator needs to SEE a
				// provider's grids when their own account owns a
				// different daemon. Not
				// ownership-gated; ADMIN is the gate. Reuses
				// billing-svc.GetEarningsSummary.
				r.Get("/providers/{id}/earnings", api.GetAdminProviderEarnings)
				r.Get("/providers/{id}/audit/stream", api.StreamAdminProviderAudit)
				r.Post("/providers/list", api.Computers)
				// Whether a Mac may get builds with private code or secrets
				// (ADR 0003). Only here: its owner cannot change it.
				r.Get("/providers/{id}/build-trust", api.BuildTrust)
				r.Put("/providers/{id}/build-trust", api.BuildTrust)
				r.Post("/providers/{id}/removal", api.RemoveComputer)
				// It gets nothing new. What becomes of what runs there: store.Provider.Held of providers-svc.
				r.Put("/providers/{id}/stop", api.StopComputer)
				// Which version of iogridd the machines have and should have.
				r.Get("/programs", api.Programs)
				r.Post("/programs/orders", api.Programs)
				// The ledger of billing-svc (ADR 0004).
				r.Get("/credit", api.Ledger("/v1/credit"))
				r.Post("/credit/grants", api.Ledger("/v1/credit/grants"))
				r.Post("/credit/holds/{id}/refund", api.Ledger("/v1/credit/holds/{id}/refund"))
				r.Post("/credit/accounts/{id}/freeze", api.Ledger("/v1/credit/accounts/{id}/freeze"))
				r.Get("/credit/accounts/{id}/balance", api.History)
				r.Get("/credit/money", api.Ledger("/v1/credit/money"))
				r.Post("/credit/money", api.Ledger("/v1/credit/money"))
				r.Post("/credit/money/{id}/book", api.Ledger("/v1/credit/money/{id}/book"))
				r.Post("/credit/money/{id}/close", api.Ledger("/v1/credit/money/{id}/close"))
				r.Post("/credit/takebacks", api.Ledger("/v1/credit/takebacks"))
				r.Get("/credit/receipts", api.Ledger("/v1/credit/receipts"))
				r.Post("/credit/receipts/{id}/book", api.Ledger("/v1/credit/receipts/{id}/book"))
				r.Post("/credit/receipts/{id}/close", api.Ledger("/v1/credit/receipts/{id}/close"))
				r.Get("/alarms", api.Ledger("/v1/alarms"))
				r.Post("/alarms/{id}/close", api.Ledger("/v1/alarms/{id}/close"))
				r.Get("/earnings/{id}", api.Ledger("/v1/earnings/{id}"))
				r.Get("/earnings/{id}/builds", api.Ledger("/v1/earnings/{id}/builds"))
				r.Post("/earnings/{id}/stop", api.Ledger("/v1/earnings/{id}/stop"))
				// Who has asked for an invitation, or wants to hear when something opens.
				r.Get("/wishes", api.Wishes(""))
				r.Post("/wishes/invite", api.Wishes("/invite"))
				r.Post("/wishes/forget", api.Wishes("/forget"))
				// Who is behind an address.
				r.Post("/people/find", api.FindPerson)
				// The customers.
				r.Get("/people/accounts", api.OfIdentity("/internal/v1/people/accounts"))
				// Who wants to see what we keep about them, or that we erase it.
				r.Get("/requests", api.OfIdentity("/internal/v1/requests"))
				r.Get("/people/{id}/requests", api.RequestsOf)
				r.Post("/people/{id}/requests", api.RequestsOf)
				r.Post("/people/{id}/requests/{request}/file", api.DataFile)
				r.Post("/people/{id}/requests/{request}/erase", api.ErasePerson)
				r.Post("/people/{id}/requests/{request}/keep", api.KeepPerson)
				r.Post("/people/{id}/requests/{request}/end", api.EndRequest)
				// Who has told us that ioGrid was misused, over which computer, and what was done.
				r.Get("/misuse", api.OfIdentity("/internal/v1/misuse"))
				r.Post("/misuse", api.NoteMisuse)
				r.Get("/misuse/{id}", api.OneMisuse)
				r.Get("/misuse/{id}/exit", api.MisuseExit)
				r.Post("/misuse/{id}/computers/{machine}/stop", api.StopComputerFor())
				r.Post("/misuse/{id}/customers/{workspace}/stop", api.StopCustomerFor())
				r.Post("/misuse/{id}/vpn/{customer}/stop", api.StopVPNFor())
				r.Post("/misuse/{id}/end", api.EndMisuse)
				r.Post("/misuse/{id}/forget", api.ForgetWhoTold)
			})

			// /transparency ----------------------------------------------
			// POST is the antiabuse-svc CronJob ingest hook. The report is
			// published under our name, and this host is public, so the
			// call needs the service token, which the CronJob takes from the
			// same Secret as this service (cronjob-transparency.yaml), or
			// TransparencyPublishToken. With neither set it is refused.
			r.With(serviceTokenOnly(deps.Config.ServiceToken, deps.TransparencyPublishToken), deps.Callers.From(workload.TransparencyReport)).
				Post("/transparency/publish", api.PublishTransparencyReport)

			// /workspaces ---------------------------------------------
			// Workspace bounded-context (#146). Auth-required; proxies
			// to identity-svc WorkspaceService.
			r.Route("/workspaces", func(r chi.Router) {
				r.Use(auth.RequireAuth)
				r.Get("/", api.ListWorkspaces)
				r.Post("/", api.CreateWorkspace)
				r.Get("/{id}", api.GetWorkspace)
				r.Patch("/{id}", api.UpdateWorkspace)
				r.Delete("/{id}", api.DeleteWorkspace)
				r.Get("/{id}/members", api.ListMembers)
				r.Post("/{id}/members", api.AddMember)
				r.Patch("/{id}/members/{userID}", api.UpdateMemberRole)
				r.Delete("/{id}/members/{userID}", api.RemoveMember)
				r.Get("/{id}/invitations", api.Invitations)
				r.Post("/{id}/invitations", api.Invitations)
				r.Delete("/{id}/invitations/{invitation}", api.Invitations)
			})
			r.Get("/invitations", api.Invitations)
			r.Post("/invitations/{invitation}", api.Invitations)
			r.Delete("/invitations/{invitation}", api.Invitations)

			// /offramp ----------------------------------------------------
			// Off-ramp adapter surface (issue #167 / #169 / #170).
			// /start + /status + /providers require auth. The webhook
			// receiver is unauthed — partners cannot carry our bearer;
			// their signature header is the auth (validated by
			// billing-svc's adapter).
			r.Route("/offramp", func(r chi.Router) {
				r.Get("/providers", api.ListOffRampProviders)
				r.Group(func(r chi.Router) {
					r.Use(auth.RequireAuth)
					r.Post("/start", api.StartOffRamp)
					r.Get("/status/{requestID}", api.GetOffRampStatus)
				})
			})
			r.Route("/webhooks", func(r chi.Router) {
				r.Post("/offramp/{providerName}", api.HandleOffRampWebhook)
				r.Post("/ping", api.PingEvent)
			})
			r.Get("/payments/{id}", api.Payment)

			// Ping brings what a wallet has signed. Without a login: see WalletProof.
			r.With(ratelimit.PerCaller(proofsOfCaller)).Post("/wallet-proofs", api.WalletProof(proofsOfAsk))

			// /vpn --------------------------------------------------------
			r.Route("/vpn", func(r chi.Router) {
				r.Use(auth.RequireAuth)
				r.Get("/account", api.GetVPNAccount)
				// config-for-platform proxies to vpn-gateway and streams
				// the per-platform artefact (.conf | .mobileconfig | QR
				// payload) straight to the browser.
				r.Get("/config-for-platform", api.GetVPNConfigForPlatform)
				api.MountVPNHome(r)
				api.MountVPNAccount(r, ratelimit.PerUser(deviceLimiter))
			})
		})
	}
}

// serviceTokenOnly lets a request through only with one of the given tokens as
// its bearer token; an empty one admits nobody. A user's login is not enough.
func serviceTokenOnly(tokens ...string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if hasToken(r, tokens) {
				next.ServeHTTP(w, r)
				return
			}
			svcauth.Error(w, http.StatusUnauthorized, "unauthenticated", "not callable with a user's login")
		})
	}
}

func hasToken(r *http.Request, tokens []string) bool {
	return slices.ContainsFunc(tokens, func(t string) bool { return svcauth.Allowed(r, t) })
}

// exceptOurServices puts a limit in front of everybody but a service of ours
// that calls for itself and shows its token: it comes from inside, and is not one
// of the callers without an address.
func exceptOurServices(limit func(http.Handler) http.Handler, tokens ...string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		limited := limit(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, user := auth.FromContext(r.Context()); !user && hasToken(r, tokens) {
				next.ServeHTTP(w, r)
				return
			}
			limited.ServeHTTP(w, r)
		})
	}
}

// buildsOff answers as build-gateway does when it refuses, so that `iogrid build`
// shows the message and does not try again.
func buildsOff(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"error":   "builds_off",
		"message": "iOS builds are not switched on at this installation",
	})
}

// indexHandler returns a stable JSON envelope identifying the service.
// Kept for backwards-compat with smoke tests + service-discovery probes.
func indexHandler(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"service": "gateway-bff",
		"status":  "ok",
	})
}
