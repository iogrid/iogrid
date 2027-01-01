// iogrid — customer-facing CLI: builds of iPhone and Android apps, phones for a program, programs on other
// people's computers, and the P2P VPN.
//
// Customers download the binary (installer/install-cli.sh, or the newest
// GitHub release), then:
//
//	iogrid build --command "xcodebuild ..."  # build the present folder, see build.go
//	iogrid phone open "My Android phone"     # a phone in the cloud, see phone.go
//	iogrid up IMAGE --port 8080              # an own program that stays, see programs.go
//	iogrid login --api-key=KEY --customer-id=ID  # stores the key for the VPN
//	iogrid vpn connect                      # bring tunnel up, until Ctrl-C
//	iogrid vpn status                       # show current session
//	iogrid logout
//
// All state lives in ~/.config/iogrid/. The binary talks to
// https://api.iogrid.org by default; --coordinator overrides for dev.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/iogrid/iogrid/sdks/go/vpn"
)

// Set by the release build (.github/workflows/cli-ci.yml).
var version, commit = "dev", "unknown"

const (
	defaultCoordinator = "https://api.iogrid.org"
	configDirName      = "iogrid"
	credsFileName      = "credentials.json"
)

type credentials struct {
	CustomerID  string `json:"customer_id"`
	APIKey      string `json:"api_key"`
	Coordinator string `json:"coordinator"`
}

type sessionState struct {
	SessionID     string    `json:"session_id"`
	Region        string    `json:"region"`
	InterfaceName string    `json:"interface_name"`
	ConnectedAt   time.Time `json:"connected_at"`
}

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	switch os.Args[1] {
	case "build":
		os.Exit(cmdBuild(os.Args[2:]))
	case "phone":
		os.Exit(cmdPhone(os.Args[2:]))
	case "up", "run", "ls", "logs", "stop":
		os.Exit(cmdProgram(os.Args[1], os.Args[2:]))
	case "login":
		cmdLogin(os.Args[2:])
	case "logout":
		cmdLogout(os.Args[2:])
	case "vpn":
		if len(os.Args) < 3 {
			fmt.Fprintln(os.Stderr, "usage: iogrid vpn <connect|regions|doctor|status|disconnect>")
			os.Exit(1)
		}
		switch os.Args[2] {
		case "connect", "run": // "run" is what the README said when only that one held the tunnel
			cmdVPNConnect(os.Args[3:])
		case "disconnect":
			cmdVPNDisconnect(os.Args[3:])
		case "status":
			cmdVPNStatus(os.Args[3:])
		case "doctor":
			cmdVPNDoctor(os.Args[3:])
		case "regions":
			cmdVPNRegions(os.Args[3:])
		default:
			fmt.Fprintf(os.Stderr, "unknown vpn subcommand: %s\n", os.Args[2])
			os.Exit(1)
		}
	case "version":
		fmt.Printf("iogrid %s (%s)\n", version, commit)
		fmt.Println("Coordinator:", coordinatorFromEnvOrDefault())
	case "--help", "-h", "help":
		printUsage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n", os.Args[1])
		printUsage()
		os.Exit(1)
	}
}

// vpnPage has the VPN of today: a program of its own on each system, without a key.
const vpnPage = "https://iogrid.org/vpn"

func printUsage() { fmt.Fprintln(os.Stderr, usage) }

const usage = `iogrid — builds of iPhone and Android apps, phones to test them on, and your programs on other people's computers

Usage:
  iogrid build --command CMD      # build the app in this folder ("iogrid build --help")
  iogrid build --test SCHEME      # run its tests on a simulated iPhone, with a film
  iogrid build testflight BUILD   # send its app to TestFlight in your own Apple account
  iogrid phone new|open|look|tap  # use a phone in the cloud ("iogrid phone --help")
  iogrid up IMAGE --port 8080     # your program on somebody's computer, it stays ("iogrid up --help")
  iogrid run IMAGE -- ARGUMENTS   # the same, and it ends by itself
  iogrid ls | logs PROGRAM | stop PROGRAM
  iogrid version
  iogrid help

Your key for them stands in IOGRID_API_KEY. You make one for builds at https://iogrid.org/builds

The VPN for your computer is another program, and needs no key: ` + vpnPage + `

Before that program there was a VPN in this tool. It works on Linux, for somebody who has a key and a customer ID for it:
  iogrid login --api-key=KEY --customer-id=ID
  iogrid vpn connect              # VPN on, until you press Ctrl-C. It takes the region with the most machines online
  iogrid vpn connect --region R   # the same through the region R
  iogrid vpn regions              # the regions that have a machine online
  iogrid vpn disconnect
  iogrid vpn status
  iogrid vpn doctor               # connectivity self-check
  iogrid logout                   # forgets the login, and ends the VPN if it is on`

// --- login / logout ---------------------------------------------------------

func cmdLogin(args []string) {
	fs := flag.NewFlagSet("login", flag.ExitOnError)
	apiKey := fs.String("api-key", "", "your key for the VPN of this tool (iog_...)")
	customerID := fs.String("customer-id", "", "the customer ID that the key belongs to")
	coordinator := fs.String("coordinator", defaultCoordinator, "Coordinator base URL")
	_ = fs.Parse(args)

	// Trim whitespace — a common footgun is feeding the values from
	// `echo "$IOGRID_API_KEY" | gh secret set …` which appends a newline,
	// then the trailing \n in customer_id makes uuid.Parse 400 on the
	// next vpn connect call. Trim eagerly so the CLI does the right thing
	// whether the operator pasted, used heredoc, or piped.
	*apiKey = strings.TrimSpace(*apiKey)
	*customerID = strings.TrimSpace(*customerID)
	if *apiKey == "" || *customerID == "" {
		fmt.Fprintln(os.Stderr, "ERROR: --api-key and --customer-id are required.")
		fmt.Fprintln(os.Stderr, "       They are for the VPN of this tool only. Without them, take the program for the VPN, which needs no key:")
		fmt.Fprintln(os.Stderr, "       "+vpnPage)
		fmt.Fprintln(os.Stderr, "       \"iogrid build\" needs no login, but a key in IOGRID_API_KEY:")
		fmt.Fprintln(os.Stderr, "       "+keyHelp)
		os.Exit(1)
	}

	creds := credentials{
		CustomerID:  *customerID,
		APIKey:      *apiKey,
		Coordinator: *coordinator,
	}
	if err := writeCredentials(creds); err != nil {
		die("write credentials: %v", err)
	}
	fmt.Printf("✓ Logged in as %s (coordinator: %s)\n", *customerID, *coordinator)
	fmt.Println("Now run: iogrid vpn connect")
}

func cmdLogout(args []string) {
	// The tunnel belongs to another process, and would go on without a login.
	open := endSession(40 * time.Second)
	if open == nil {
		fmt.Println("✓ VPN tunnel closed.")
	}
	// Best-effort: tell coordinator to yank any active VPN sessions BEFORE
	// we drop local creds. If the user's key was compromised this is the
	// only window where we can authenticate the terminate call. A non-OK
	// response (network, bad creds, no active session) is logged in
	// verbose mode and otherwise silent — we don't block local logout on it.
	if creds, err := readCredentials(); err == nil {
		terminateRemoteSessions(creds)
	}
	path := credsPath()
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		die("logout: %v", err)
	}
	fmt.Println("✓ Logged out — credentials removed from", path)
	if open != nil && !errors.Is(open, errNoSession) {
		die("the VPN may still be on: %v", open)
	}
}

func terminateRemoteSessions(creds credentials) {
	url := strings.TrimRight(creds.Coordinator, "/") +
		"/v1/vpn/customers/" + creds.CustomerID + "/sessions/terminate-all"
	req, err := http.NewRequest("POST", url,
		strings.NewReader(`{"reason":"user_logout"}`))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+creds.APIKey)
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		if os.Getenv("IOGRID_VERBOSE") != "" {
			fmt.Fprintln(os.Stderr, "logout: terminate-all skipped:", err)
		}
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK && os.Getenv("IOGRID_VERBOSE") != "" {
		var body struct {
			Terminated int `json:"terminated"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&body)
		if body.Terminated > 0 {
			fmt.Printf("  → %d active session(s) terminated server-side\n", body.Terminated)
		}
	}
}

// --- vpn connect / disconnect / status -------------------------------------

// cmdVPNConnect opens the tunnel and holds it until SIGINT or SIGTERM. It must not return before: the tunnel's
// interface ends with this process.
func cmdVPNConnect(args []string) {
	fs := flag.NewFlagSet("connect", flag.ExitOnError)
	asked := fs.String("region", "", "Region to connect to, see \"iogrid vpn regions\" (default: the one with the most machines online)")
	coordinatorOverride := fs.String("coordinator", "", "Override coordinator URL (debug only)")
	refreshInterval := fs.Duration("refresh-interval", 30*time.Second, "Heartbeat interval")
	_ = fs.Parse(args)

	creds, err := readCredentials()
	if err != nil {
		fmt.Fprintln(os.Stderr, "ERROR: not logged in. Run `iogrid login` first.")
		os.Exit(1)
	}

	coordinator := creds.Coordinator
	if *coordinatorOverride != "" {
		coordinator = *coordinatorOverride
	}

	if state, err := openSession(); err == nil {
		die("the VPN is on already (region %s). `iogrid vpn disconnect` ends it.", state.Region)
	}

	// Sanity-check the coordinator is reachable before starting tunnel setup
	if err := pingCoordinator(coordinator); err != nil {
		die("coordinator unreachable at %s: %v", coordinator, err)
	}

	region, err := chooseRegion(coordinator, *asked)
	if err != nil {
		die("%v", err)
	}
	fmt.Printf("Connecting to iogrid VPN (region=%s, coordinator=%s)...\n", region, coordinator)

	client := vpn.NewBastionClient(coordinator, creds.CustomerID, creds.APIKey)
	if os.Getenv("IOGRID_VERBOSE") != "" {
		client.Verbose = true
	}
	ctx, cancel := signalContext()
	defer cancel()

	if err := client.Connect(ctx, region); err != nil {
		// Map common failure modes to actionable hints.
		msg := err.Error()
		switch {
		case strings.Contains(msg, "401"):
			die("api key rejected. The program for the VPN needs none: %s", vpnPage)
		case strings.Contains(msg, "503"):
			die("no providers in region %q. Try `iogrid vpn regions` to see what's online.", region)
		case strings.Contains(msg, "no candidates to check"):
			die("provider returned 0 ICE candidates. The provider may be unreachable behind NAT — try a different --region.")
		case strings.Contains(msg, "create tun") && strings.Contains(msg, "operation not permitted"):
			die("WireGuard interface creation needs CAP_NET_ADMIN. Try: sudo setcap cap_net_admin+eip $(command -v iogrid) && iogrid vpn connect …")
		default:
			die("vpn connect failed: %v", err)
		}
	}

	fmt.Println()
	fmt.Println("✓ VPN tunnel established. It stays open until you press Ctrl-C here, or run `iogrid vpn disconnect` in another terminal.")
	fmt.Println("  To see your new address, in another terminal: curl ifconfig.me")

	id, ifName := client.Session()
	holdTunnel(ctx, client, sessionState{SessionID: id, Region: region, InterfaceName: ifName, ConnectedAt: time.Now()}, *refreshInterval)
}

func cmdVPNDisconnect(args []string) {
	// Longer than the coordinator may take to hear of it, which comes after the tunnel is closed.
	switch err := endSession(40 * time.Second); {
	case errors.Is(err, errNoSession):
		fmt.Println("no active VPN session")
	case err != nil:
		die("disconnect: %v", err)
	default:
		fmt.Println("✓ VPN tunnel closed.")
	}
}

// vpnRegion is a region with its machines, as GET /v1/vpn/regions lists them.
type vpnRegion struct {
	Region           string `json:"region"`
	HealthyProviders int    `json:"healthy_providers"`
	TotalProviders   int    `json:"total_providers"`
}

func vpnRegions(coordinator string) ([]vpnRegion, error) {
	c := &http.Client{Timeout: 5 * time.Second}
	resp, err := c.Get(coordinator + "/v1/vpn/regions")
	if err != nil {
		return nil, fmt.Errorf("coordinator unreachable: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d from coordinator", resp.StatusCode)
	}
	var out struct {
		Regions []vpnRegion `json:"regions"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	return out.Regions, nil
}

// chooseRegion returns the region that was asked for, or else the one with the most machines online. Of several
// with as many it is the first in the coordinator's list.
func chooseRegion(coordinator, asked string) (string, error) {
	if asked != "" {
		return asked, nil
	}
	regions, err := vpnRegions(coordinator)
	if err != nil {
		return "", err
	}
	var best vpnRegion
	for _, r := range regions {
		if r.HealthyProviders > best.HealthyProviders {
			best = r
		}
	}
	if best.Region == "" {
		return "", errors.New("no VPN machine is online in any region right now. Try again in a few minutes")
	}
	return best.Region, nil
}

// cmdVPNRegions lists every region with at least one healthy provider
// + provider counts. Customers use it to pick --region for vpn connect.
func cmdVPNRegions(args []string) {
	regions, err := vpnRegions(coordinatorFromEnvOrDefault())
	if err != nil {
		die("%v", err)
	}
	if len(regions) == 0 {
		fmt.Println("no regions with healthy providers right now — try again in a few minutes")
		return
	}
	fmt.Printf("%-20s %-10s %-10s\n", "REGION", "HEALTHY", "TOTAL")
	for _, r := range regions {
		fmt.Printf("%-20s %-10d %-10d\n", r.Region, r.HealthyProviders, r.TotalProviders)
	}
}

// cmdVPNDoctor runs end-to-end self-checks the customer can paste into
// a support thread when "vpn connect" misbehaves. Outputs one line per
// check with ✓/✗ + remediation hint.
func cmdVPNDoctor(args []string) {
	fmt.Println("iogrid vpn doctor — connectivity self-check")
	coordinator := coordinatorFromEnvOrDefault()
	creds, credsErr := readCredentials()
	_ = creds

	check := func(name string, ok bool, hint string) {
		if ok {
			fmt.Printf("  ✓ %s\n", name)
		} else {
			fmt.Printf("  ✗ %s\n      → %s\n", name, hint)
		}
	}

	// 1. credentials present
	check("local credentials", credsErr == nil,
		"run: iogrid login --api-key=KEY --customer-id=ID")

	// 2. coordinator reachable
	c := &http.Client{Timeout: 5 * time.Second}
	hresp, herr := c.Get(coordinator + "/healthz")
	if hresp != nil {
		hresp.Body.Close()
	}
	check(fmt.Sprintf("coordinator reachable (%s)", coordinator),
		herr == nil && hresp != nil && hresp.StatusCode == 200,
		"check internet connectivity + DNS resolution for api.iogrid.org")

	// 3. a region to connect to, chosen as "vpn connect" does it
	region, rerr := chooseRegion(coordinator, "")
	if rerr != nil {
		check("a VPN machine is online", false, rerr.Error())
	} else {
		check(fmt.Sprintf("a VPN machine is online (region %s)", region), true, "")
	}

	// 4. STUN reachable (UDP)
	stun, sterr := firstSTUN(stunServers, 3*time.Second)
	if sterr != nil {
		stun = "tried " + strings.Join(stunServers, ", ")
	}
	check(fmt.Sprintf("STUN server reachable (%s)", stun), sterr == nil,
		"outbound UDP or DNS may be blocked by your firewall")

	// 5. existing session state
	if state, err := openSession(); err == nil {
		fmt.Printf("  ⓘ  local session_id: %s (region=%s)\n", state.SessionID, state.Region)
	}

	fmt.Println()
	fmt.Println("If a check failed, paste the full output to https://github.com/iogrid/iogrid/issues")
}

func cmdVPNStatus(args []string) {
	state, err := openSession()
	if errors.Is(err, errNoSession) {
		fmt.Println("status: no active VPN session")
		return
	}
	if err != nil {
		die("status: %v", err)
	}
	creds, err := readCredentials()
	if err != nil {
		die("not logged in")
	}

	// The coordinator has the traffic and the provider (#538). Without its answer there is still what is known here.
	c := &http.Client{Timeout: 5 * time.Second}
	req, err := http.NewRequest(http.MethodGet, creds.Coordinator+"/v1/vpn/sessions/"+state.SessionID, nil)
	if err != nil {
		die("status: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+creds.APIKey)
	resp, err := c.Do(req)
	if err != nil {
		fmt.Printf("status: local view only (coordinator unreachable: %v)\n", err)
		printLocalStatus(state)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		fmt.Println("status: the coordinator has ended this session, and the tunnel is still open here. `iogrid vpn disconnect` closes it.")
		printLocalStatus(state)
		return
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		fmt.Printf("status: coordinator returned %d: %s\n", resp.StatusCode, body)
		printLocalStatus(state)
		return
	}
	var server map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&server); err != nil {
		fmt.Printf("status: failed to decode coordinator response: %v\n", err)
		printLocalStatus(state)
		return
	}
	fmt.Println("status: connected")
	fmt.Printf("  session_id:   %s\n", server["session_id"])
	fmt.Printf("  state:        %s\n", server["state"])
	fmt.Printf("  region:       %s\n", server["region"])
	fmt.Printf("  provider_id:  %s\n", server["current_provider_id"])
	if pubkey, _ := server["provider_wg_public_key"].(string); pubkey != "" {
		fmt.Printf("  provider_wg:  %s…\n", truncate(pubkey, 12))
	}
	if bIn, ok := server["bytes_in"].(float64); ok {
		fmt.Printf("  bytes_in:     %d\n", int64(bIn))
	}
	if bOut, ok := server["bytes_out"].(float64); ok {
		fmt.Printf("  bytes_out:    %d\n", int64(bOut))
	}
	fmt.Printf("  connected:    %s ago (locally)\n", time.Since(state.ConnectedAt).Round(time.Second))
}

func printLocalStatus(state sessionState) {
	fmt.Printf("  region:     %s\n", state.Region)
	fmt.Printf("  session_id: %s\n", state.SessionID)
	fmt.Printf("  connected:  %s (%s ago)\n", state.ConnectedAt.Format(time.RFC3339), time.Since(state.ConnectedAt).Round(time.Second))
	fmt.Printf("  interface:  %s\n", state.InterfaceName)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// --- helpers ---------------------------------------------------------------

func coordinatorFromEnvOrDefault() string {
	if v := os.Getenv("IOGRID_COORDINATOR"); v != "" {
		return v
	}
	if creds, err := readCredentials(); err == nil && creds.Coordinator != "" {
		return creds.Coordinator
	}
	return defaultCoordinator
}

func pingCoordinator(base string) error {
	c := &http.Client{Timeout: 5 * time.Second}
	resp, err := c.Get(base + "/healthz")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return nil
}

func signalContext() (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigCh
		fmt.Fprintln(os.Stderr, "\nsignal received, cleaning up...")
		cancel()
	}()
	return ctx, cancel
}

func configDir() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = filepath.Join(os.Getenv("HOME"), ".config")
	}
	return filepath.Join(dir, configDirName)
}

func credsPath() string        { return filepath.Join(configDir(), credsFileName) }
func sessionStatePath() string { return filepath.Join(configDir(), "session.json") }

func writeCredentials(c credentials) error {
	if err := os.MkdirAll(configDir(), 0700); err != nil {
		return err
	}
	data, _ := json.MarshalIndent(c, "", "  ")
	return os.WriteFile(credsPath(), data, 0600)
}

func readCredentials() (credentials, error) {
	var c credentials
	data, err := os.ReadFile(credsPath())
	if err != nil {
		return c, err
	}
	return c, json.Unmarshal(data, &c)
}

func writeSessionState(s sessionState) error {
	if err := os.MkdirAll(configDir(), 0700); err != nil {
		return err
	}
	data, _ := json.MarshalIndent(s, "", "  ")
	return os.WriteFile(sessionStatePath(), data, 0600)
}

func readSessionState() (sessionState, error) {
	var s sessionState
	data, err := os.ReadFile(sessionStatePath())
	if err != nil {
		return s, err
	}
	return s, json.Unmarshal(data, &s)
}

func die(format string, args ...interface{}) {
	fmt.Fprintf(os.Stderr, "ERROR: "+format+"\n", args...)
	os.Exit(1)
}
