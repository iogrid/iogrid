package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/handlers"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/server"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/db"
	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
)

const usage = `usage: providers-svc versions                 each machine, its version and how far a new one is
       providers-svc versions log             each order for a version, the newest first
       providers-svc versions order <flags>   which machines should have a version, and how
       providers-svc versions stop <flags>    take back all orders for a version
       providers-svc ai                       each computer that runs our programs for AI natively, and what it measured
       providers-svc ai listen <machine|all> <model,model|->
                                              the models that it has for writing speech down, the first one first; - takes it back
       providers-svc pair-code <flags>        a code that adds one computer, which then does only the work that you name

`

// released asks our releases, or those that PROGRAM_RELEASES names, whether a version is there.
func released() server.Released {
	return server.ReleasedAt(cmp.Or(os.Getenv("PROGRAM_RELEASES"), "https://github.com/iogrid/iogrid/releases/download/provider-v"))
}

// command runs what an operator asks for in the pod of the service, with its settings and its
// database, and returns the exit code (docs/RUNBOOKS.md 11):
//
//	kubectl -n iogrid exec deploy/providers-svc -- /usr/local/bin/providers-svc versions
func command(args []string, out, errs io.Writer) int {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	pool, err := db.Connect(ctx, db.Config{URL: os.Getenv("DATABASE_URL"), MaxConns: 1})
	if err != nil {
		_, _ = fmt.Fprintln(errs, err)
		return 1
	}
	defer pool.Close()
	st := store.NewPostgres(pool)
	if len(args) == 1 && args[0] == "ai" {
		if err := computers(ctx, st, out); err != nil {
			_, _ = fmt.Fprintln(errs, err)
			return 1
		}
		return 0
	}
	if len(args) == 4 && args[0] == "ai" && args[1] == "listen" {
		if err := listen(ctx, st, args[2], args[3], out); err != nil {
			_, _ = fmt.Fprintln(errs, err)
			return 1
		}
		return 0
	}
	if len(args) > 0 && args[0] == "pair-code" {
		return pairCode(ctx, st, args[1:], out, errs)
	}
	return versions(ctx, st, released(), args, out, errs)
}

// pairCode makes a code whose computer does only the kinds of work that it names (docs/RUNBOOKS.md 13).
// Whoever has the code can add a computer to this account, so it goes to out alone.
func pairCode(ctx context.Context, st store.Store, args []string, out, errs io.Writer) int {
	var owner, label string
	var only []string
	minutes := 30
	flags := flag.NewFlagSet("pair-code", flag.ContinueOnError)
	flags.SetOutput(errs)
	flags.StringVar(&owner, "owner", "", "the user id of the account that gets the computer")
	flags.Func("only", "the kinds of work that it may do, with commas: "+strings.Join(providerauth.AllKinds, ", "), func(kinds string) error {
		only = strings.Split(kinds, ",")
		for _, kind := range only {
			if !slices.Contains(providerauth.AllKinds, kind) {
				return fmt.Errorf("there is no kind %q", kind)
			}
		}
		return nil
	})
	flags.IntVar(&minutes, "minutes", minutes, "how long the code is good, 1 to 60")
	flags.StringVar(&label, "label", "", "whose account it is, in words that the computer shows")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	id, noID := uuid.Parse(owner)
	switch {
	case flags.NArg() > 0:
		_, _ = fmt.Fprintf(errs, "not known: %q\n", flags.Args())
		return 2
	case noID != nil:
		_, _ = fmt.Fprintln(errs, "-owner: a user id is needed")
		return 2
	case len(only) == 0:
		_, _ = fmt.Fprintln(errs, "-only: say which work it may do. A code without a limit comes from the website")
		return 2
	case minutes < 1 || minutes > int(handlers.MaxPairingTTL.Minutes()):
		_, _ = fmt.Fprintf(errs, "-minutes: 1 to %d\n", int(handlers.MaxPairingTTL.Minutes()))
		return 2
	case len(label) > handlers.MaxOwnerLabel:
		_, _ = fmt.Fprintf(errs, "-label: at most %d bytes\n", handlers.MaxOwnerLabel)
		return 2
	}
	ttl := time.Duration(minutes) * time.Minute
	until := time.Now().Add(ttl)
	code, err := st.IssuePairingToken(ctx, id.String(), label, ttl, only...)
	if err == nil {
		// There is no computer yet to which the entry could belong. The account is found by the
		// pairing id, as long as there is that account.
		err = st.AppendAuditEvent(ctx, store.AuditEvent{
			ProviderID: uuid.Nil.String(),
			Kind:       "EVENT_KIND_SCHEDULER_TRANSITION",
			Metadata: map[string]string{
				"transition": "code_made", "only_kinds": strings.Join(only, ","),
				"pairing_id": store.LimitedPairingID(code), "until": until.UTC().Format(time.RFC3339),
			},
		})
	}
	if err != nil {
		_, _ = fmt.Fprintln(errs, err)
		return 1
	}
	_, _ = fmt.Fprintf(errs, "for one computer, until %s, only for: %s\n", minute(until), strings.Join(only, ", "))
	_, _ = fmt.Fprintln(out, code)
	return 0
}

// listen says which models a computer, or every one without a list of its own, has for writing speech down. It
// asks for that every few minutes, fetches what it does not have, measures it and deletes what is not in the list.
func listen(ctx context.Context, st store.Store, machine, list string, out io.Writer) error {
	id, models := machine, []string(nil)
	if machine == "all" {
		id = ""
	}
	if list != "-" {
		var err error
		if models, err = server.Listeners(list); err != nil {
			return err
		}
	}
	if err := st.SetAIListeners(ctx, id, models); err != nil {
		return fmt.Errorf("%s: %w", machine, err)
	}
	says := "iogridd decides"
	if len(models) > 0 {
		says = strings.Join(models, ", ")
	}
	_, _ = fmt.Fprintf(out, "%s: %s\n", machine, says)
	return nil
}

// notAgreed is why a computer gets no calls, whatever it reports itself.
const notAgreed = "its owner has not said yes on the website to the terms of " + store.TermsForPrograms

func agreed(ctx context.Context, st store.Store, computer string) (bool, error) {
	p, err := st.GetProvider(ctx, computer)
	if err != nil {
		return false, err
	}
	terms, err := st.OwnerTerms(ctx, p.OwnerUserID)
	return terms.ForPrograms(), err
}

// computers lists the reports about AI (docs/operator/ai-models.md): a line for each model that a computer has
// measured, for each version of iogridd, the newest first. Times are in milliseconds.
func computers(ctx context.Context, st store.Store, out io.Writer) error {
	all, err := st.AIComputers(ctx)
	if err != nil {
		return err
	}
	table := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(table, "MACHINE\tNAME\tVERSION\tAT\tCHIP\tMACOS\tMEMORY\tFOR GRAPHICS\tMODEL\tON\tMIDDLE\tSLOWEST\tFIRST\tLOADED\tSPEED\tLONGEST SOUND\tWRONG\tWHY NOT")
	computer := ""
	for _, c := range all {
		if c.ProviderID != computer {
			computer = c.ProviderID
			agreed, err := agreed(ctx, st, computer)
			if err != nil {
				return err
			}
			if !agreed {
				c.Missing = append([]string{notAgreed}, c.Missing...)
			}
		}
		about := fmt.Sprintf("%s\t%s\t%s\t%s\t%s, %d+%d cores, %d for graphics\t%s\t%d MiB\t%d MiB",
			c.ProviderID, oneLine(c.Name), oneLine(c.Version), minute(c.SaidAt), oneLine(c.Chip), c.FastCores, c.Cores-c.FastCores, c.GraphicsCores,
			oneLine(c.MacOS), c.MemoryMiB, c.GraphicsMiB)
		for _, m := range c.Measured {
			on, wrong, speed, longest := "graphics", "-", "-", "-"
			if m.Neural {
				on = "neural engine"
			}
			if m.LongestSoundS > 0 {
				longest = (time.Duration(m.LongestSoundS) * time.Second).String()
			}
			if m.WrongPercent != nil {
				wrong = fmt.Sprintf("%d %%", *m.WrongPercent)
			}
			if per := float64(m.Work) / float64(max(m.MiddleMS, 1)); m.Kind == "chat" {
				speed = fmt.Sprintf("%.0f tokens a second", per*1000)
			} else if m.Work > 0 {
				speed = fmt.Sprintf("%.1f times real time", per)
			}
			_, _ = fmt.Fprintf(table, "%s\t%s\t%s\t%d\t%d\t%d\t%d\t%s\t%s\t%s\t%s\n",
				about, oneLine(m.Model), on, m.MiddleMS, m.SlowMS, m.FirstMS, m.LoadedMS, speed, longest, wrong, oneLine(m.Why))
		}
		for _, why := range c.Missing {
			_, _ = fmt.Fprintf(table, "%s\t-\t-\t-\t-\t-\t-\t-\t-\t-\t%s\n", about, oneLine(why))
		}
		if len(c.Measured)+len(c.Missing) == 0 {
			_, _ = fmt.Fprintf(table, "%s\t-\t-\t-\t-\t-\t-\t-\t-\t-\t-\n", about)
		}
	}
	return table.Flush()
}

func versions(ctx context.Context, st store.Store, there server.Released, args []string, out, errs io.Writer) int {
	what := "list"
	if len(args) > 1 {
		what = args[1]
	}
	if len(args) == 0 || args[0] != "versions" || len(args) > 2 && what != "order" && what != "stop" {
		what = ""
	}
	var err error
	switch what {
	case "list":
		err = list(ctx, st, out)
	case "log":
		err = orders(ctx, st, out)
	case "order", "stop":
		var in []store.ProgramOrder
		if in, err = readOrder(what, args[2:], errs); errors.Is(err, errUsage) {
			return 2
		}
		for _, o := range in {
			var reached int
			if reached, err = server.OrderProgram(ctx, st, there, o); err != nil {
				if no := (server.NoOrder{}); errors.As(err, &no) && no.Code == "insist" {
					err = fmt.Errorf("not ordered: %w. With -insist it is done all the same", err)
				}
				break
			}
			if what == "order" {
				_, _ = fmt.Fprintf(out, "%s, %s: %d machines have an older version and are meant\n", o.Version, o.Way, reached)
			}
		}
		if err == nil && what == "stop" {
			_, _ = fmt.Fprintf(out, "%s is not wanted anywhere any more\n", in[0].Version)
		}
	default:
		_, _ = fmt.Fprint(errs, usage)
		return 2
	}
	if err != nil {
		_, _ = fmt.Fprintln(errs, err)
		return 1
	}
	return 0
}

var errUsage = errors.New("usage")

func readOrder(what string, args []string, errs io.Writer) ([]store.ProgramOrder, error) {
	var o store.ProgramOrder
	flags := flag.NewFlagSet(what, flag.ContinueOnError)
	flags.SetOutput(errs)
	flags.StringVar(&o.By, "by", "", "your user id: it stands in the log")
	flags.StringVar(&o.Reason, "reason", "", "why, for the log")
	flags.StringVar(&o.Version, "version", "", "for example 0.1.8")
	if what == "order" {
		flags.StringVar(&o.Way, "way", store.WayOffer, "offer: its owner decides; self: it comes by itself; must: from -due on no orders without it")
		flags.IntVar(&o.Share, "share", 0, "0 to 100: of all Macs, always the same ones")
		flags.Func("machines", "ids of machines that get it whatever the share is, with commas", func(ids string) error {
			o.Machines = strings.Split(ids, ",")
			return nil
		})
		flags.StringVar(&o.What, "what", "", "what is new, for the owner: one or two sentences")
		flags.Func("due", "for must: from this time on, like 2026-12-28T09:00:00+04:00", func(s string) error {
			due, err := time.Parse(time.RFC3339, s)
			o.Due = &due
			return err
		})
		flags.BoolVar(&o.Now, "now", false, "for must: at -due it also ends what runs there")
		flags.BoolVar(&o.Insist, "insist", false, "also when something is against it: the answer without it says what")
		flags.BoolVar(&o.EverySystem, "every-system", false, "also Linux and Windows; where nothing comes by itself, the owner reads the command")
	}
	if err := flags.Parse(args); err != nil {
		return nil, errUsage
	}
	if flags.NArg() > 0 {
		_, _ = fmt.Fprintf(errs, "not known: %q\n", flags.Args())
		return nil, errUsage
	}
	if what == "order" {
		return []store.ProgramOrder{o}, nil
	}
	var all []store.ProgramOrder
	for _, way := range []string{store.WayMust, store.WaySelf, store.WayOffer} {
		o.Way = way
		all = append(all, o)
	}
	return all, nil
}

// list shows the machines that need a look first.
func list(ctx context.Context, st store.Store, out io.Writer) error {
	view, err := server.ViewPrograms(ctx, st, "")
	if err != nil {
		return err
	}
	last := []string{"current", "old"}
	slices.SortStableFunc(view.Machines, func(a, b server.MachineProgram) int {
		return cmp.Or(cmp.Compare(slices.Index(last, a.State), slices.Index(last, b.State)), strings.Compare(a.Version, b.Version))
	})
	table := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(table, "MACHINE\tNAME\tSYSTEM\tVERSION\tWANTED\tSTATE\tSINCE\tSEEN\tWHY")
	for _, m := range view.Machines {
		wanted, since := "-", "-"
		if m.Wanted != nil {
			wanted = m.Wanted.Version + " " + m.Wanted.Way
			if m.Wanted.By != nil {
				wanted += " " + minute(*m.Wanted.By)
			}
		}
		if m.Since != nil {
			since = minute(*m.Since)
		}
		_, _ = fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			m.ProviderID, oneLine(m.Name), strings.ToLower(m.Platform), m.Version, wanted, words(m), since, minute(m.SeenAt), oneLine(m.Why))
	}
	_, _ = fmt.Fprintln(table)
	for _, version := range slices.Sorted(maps.Keys(view.Versions)) {
		_, _ = fmt.Fprintf(table, "%s:\t%d\n", cmp.Or(version, "no version"), view.Versions[version])
	}
	return table.Flush()
}

// words says how far a machine is.
func words(m server.MachineProgram) string {
	out := m.State
	switch m.State {
	case "old":
		out = "needs the command once"
	case "waiting":
		out = fmt.Sprintf("waits for %d", m.Customers)
	}
	if m.Pressed {
		out += ", owner said yes"
	}
	if m.Always {
		out += ", always by itself"
	}
	if m.Refused {
		out += ", gets no orders"
	}
	if m.Silent {
		out += ", not there"
	}
	return out
}

func orders(ctx context.Context, st store.Store, out io.Writer) error {
	view, err := server.ViewPrograms(ctx, st, "")
	if err != nil {
		return err
	}
	table := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(table, "AT\tVERSION\tWAY\tSHARE\tNAMED\tDUE\tBY\tREASON\tWHAT")
	for _, o := range view.Log {
		due := "-"
		if o.Due != nil {
			due = minute(*o.Due)
			if o.Now {
				due += " now"
			}
		}
		way := o.Way
		if o.Insist {
			way += ", insisted"
		}
		_, _ = fmt.Fprintf(table, "%s\t%s\t%s\t%d\t%d\t%s\t%s\t%s\t%s\n",
			minute(o.At), o.Version, way, o.Share, len(o.Machines), due, o.By, oneLine(o.Reason), oneLine(o.What))
	}
	return table.Flush()
}

func minute(t time.Time) string { return t.UTC().Format("2006-01-02T15:04Z") }

// oneLine keeps the words of a machine, which can be anything, out of the terminal's control.
func oneLine(s string) string {
	clean := strings.Map(func(r rune) rune {
		if r < ' ' || r >= 0x7f && r < 0xa0 {
			return ' '
		}
		return r
	}, s)
	return cmp.Or(strings.Join(strings.Fields(clean), " "), "-")
}
