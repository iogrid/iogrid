package computer

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// paid is a month at the server of these tests, as vpn-svc keeps it.
type paid struct {
	on, off  []string // numbers of computers
	next     bool     // nobody knows whether one more is paid
	wornOut  bool
	isClosed bool // it has ended
}

const fourOthers = "1 2 3 4"

func (o *ours) hasPaid(number string) bool {
	return slices.ContainsFunc(slices.Collect(maps.Values(o.months)), func(m *paid) bool { return !m.isClosed && slices.Contains(m.on, number) })
}

func (o *ours) plan(w http.ResponseWriter, number string, month map[string]any) {
	out := map[string]any{"used_bytes": 5, "free_bytes": 2 << 30}
	if o.hasPaid(number) {
		out["paid_until"] = "2999-02-01T00:00:00Z"
	}
	maps.Copy(out, month)
	_ = json.NewEncoder(w).Encode(out)
}

func (o *ours) month(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Number string `json:"api_key"`
		Secret string `json:"secret"`
		Kind   string `json:"kind"`
		Device string `json:"device"`
		Back   bool   `json:"back"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	say := func(status int, what map[string]any) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(what)
	}
	m := o.months[in.Secret]
	if m == nil {
		say(404, map[string]any{"code": "not_found", "message": "this month is not paid"})
		return
	}
	name := func(number string) string { return fingerprint("device", number)[:16] }
	if strings.HasSuffix(r.URL.Path, "/take-off") {
		out := []string{}
		for _, n := range m.on {
			if n == in.Number && in.Device == "" || name(n) == in.Device {
				out = append(out, n)
			}
		}
		if len(out) == 0 {
			say(404, map[string]any{"code": "not_found", "message": "this device is not on this month"})
			return
		}
		m.on = slices.DeleteFunc(m.on, func(n string) bool { return slices.Contains(out, n) })
		m.off = append(m.off, out...)
		w.WriteHeader(204)
		return
	}
	list := func() (all []Device) {
		for _, n := range m.on {
			all = append(all, Device{name(n), "iphone", n == in.Number})
		}
		return all
	}
	switch isOn := slices.Contains(m.on, in.Number); {
	case slices.Contains(m.off, in.Number) && !in.Back:
		say(409, map[string]any{"code": "taken_off", "message": "", "devices": list()})
		return
	case m.isClosed:
		o.plan(w, in.Number, map[string]any{"months": 1, "complete": !m.next, "devices": []Device{}})
		return
	case m.wornOut:
		say(409, map[string]any{"code": "month_worn_out", "message": "", "devices": list()})
		return
	case !isOn && len(m.on) == 5:
		say(409, map[string]any{"code": "month_full", "message": "", "devices": list()})
		return
	case !isOn:
		m.on = append(m.on, in.Number)
		m.off = slices.DeleteFunc(m.off, func(n string) bool { return n == in.Number })
	}
	o.plan(w, in.Number, map[string]any{"months": 1, "complete": !m.next, "devices": list()})
}

const (
	codeOne = "0123456789ABCDEFGHJK"
	codeTwo = "ZYXWVTSRQPNMKJHGFEDC"
)

func TestTheCodeOfAMonth(t *testing.T) {
	for typed, want := range map[string]string{
		codeOne:                       codeOne,
		"0123-4567-89ab-cdef-ghjk":    codeOne,
		" ol23 4567 89AB CDEF GHJK\n": codeOne,
		"iogrid-month:" + codeOne:     codeOne,
		"0123456789ABCDEFGHJ":         "",
		codeOne + "0":                 "",
		"0123456789ABCDEFGHJU":        "",
		"0123456789/../etc/GHJ":       "",
		"":                            "",
		"ЀЁЂЃЄЅІЇЈЉ":                  "",
	} {
		if got, ok := monthCode(typed); ok != (want != "") || ok && got != want {
			t.Errorf("%q: %q %t", typed, got, ok)
		}
	}
	// The value that the contract gives to check a program.
	if got := fingerprint("code", codeOne); got != "86e286c9f691e82c03ff0058b133cf503db7865f552633f83fbf2caa1bcdae0e" {
		t.Error(got)
	}
}

// What the real server answers stands in a file: web/tests/journey/iphone-app-buys.journey.ts writes it, and looks that it is
// still so. The server of these tests can be wrong about it.
func TestTheRefusalsOfTheRealServer(t *testing.T) {
	said, err := os.ReadFile("../../mobile/iphone/tests/answers/refusals.json")
	if err != nil {
		t.Fatal(err)
	}
	var all map[string]struct {
		Status int
		Answer json.RawMessage
	}
	if err := json.Unmarshal(said, &all); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]Problem{"no_month": NoMonth, "month_full": MonthFull, "taken_off": TakenOff, "month_worn_out": MonthWornOut} {
		web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(all[name].Status)
			_, _ = w.Write(all[name].Answer)
		}))
		defer web.Close()
		s := &server{base: web.URL, web: web.Client()}
		if _, err := s.month(t.Context(), who{}, codeOne, true); !errors.Is(err, want) {
			t.Errorf("%s: %v, not %v", name, err, want)
		}
		if name != "no_month" {
			continue
		}
		if err := s.takeOff(t.Context(), who{}, codeOne, ""); err != nil {
			t.Errorf("to take off what is not on it: %v", err)
		}
	}
}

// monthWorld has nothing paid but what the test says.
func monthWorld(t *testing.T, months map[string]*paid) *world {
	w := newWorld(t)
	w.ours.mu.Lock()
	defer w.ours.mu.Unlock()
	w.months = map[string]*paid{}
	for code, m := range months {
		w.months[fingerprint("code", code)] = m
	}
	return w
}

// MonthWorld is for the test of the panel, which cannot be in this package: five others use the month of this code.
func MonthWorld(t *testing.T) (c Client, code string) {
	return monthWorld(t, map[string]*paid{codeOne: {on: strings.Fields(fourOthers + " 5")}}).client, codeOne
}

// kept is what the file of the service says about months.
func (w *world) kept(t *testing.T) (month string, before []string) {
	t.Helper()
	m, err := remember(memoryOf(w.folder))
	if err != nil {
		t.Fatal(err)
	}
	return m.Month, m.Before
}

// again is what the service asks an hour later.
func (w *world) again(t *testing.T) Status {
	t.Helper()
	w.engine.asking.Lock()
	w.engine.joined = time.Time{}
	w.engine.asking.Unlock()
	w.engine.look(t.Context())
	s, err := w.client.Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestAMonthOfAnotherDevice(t *testing.T) {
	t.Parallel()
	one := &paid{on: strings.Fields(fourOthers), next: true}
	w := monthWorld(t, map[string]*paid{codeOne: one})
	if _, err := w.client.Month(t.Context(), codeTwo); !errors.Is(err, NoMonth) {
		t.Error(err)
	}
	s, err := w.client.Month(t.Context(), "0123-4567-89ab-cdef-ghjk")
	if err != nil || s.Devices != 5 || s.PaidUntil == "" {
		t.Fatalf("%+v %v", s, err)
	}
	// Our server is away, or something before it answers: the code stays.
	for _, status := range []int{500, 404, 409, 200} {
		w.ours.mu.Lock()
		w.status = status
		w.ours.mu.Unlock()
		if _, err := w.client.Month(t.Context(), codeTwo); !errors.Is(err, ServiceDown) {
			t.Error(status, err)
		}
		if _, err := w.client.MonthOff(t.Context(), ""); !errors.Is(err, ServiceDown) {
			t.Error(status, err)
		}
		w.again(t)
		if code, _ := w.kept(t); code != codeOne {
			t.Fatalf("%d: the code is gone", status)
		}
	}
	// Too many others from this network have begun just now. That is not its fault.
	w.ours.mu.Lock()
	w.status, w.says = 503, `{"code":"too_many_new","message":"x"}`
	w.ours.mu.Unlock()
	if _, err := w.client.Month(t.Context(), codeTwo); !errors.Is(err, ManyNew) {
		t.Error(err)
	}
	if code, _ := w.kept(t); code != codeOne {
		t.Fatal("many are new: the code is gone")
	}
	w.ours.mu.Lock()
	w.status, w.says = 0, ""
	w.ours.mu.Unlock()
	// The service starts again, as after an update.
	w.end()
	w.start(t)
	if s := w.again(t); s.Devices != 5 || s.PaidUntil == "" {
		t.Errorf("%+v", s)
	}
	// A second code. The first one is kept as long as something more may be paid with it.
	w.ours.mu.Lock()
	w.months[fingerprint("code", codeTwo)] = &paid{}
	w.ours.mu.Unlock()
	if s, err := w.client.Month(t.Context(), codeTwo); err != nil || s.Devices != 1 {
		t.Errorf("%+v %v", s, err)
	}
	w.again(t)
	if code, before := w.kept(t); code != codeTwo || !slices.Equal(before, []string{codeOne}) {
		t.Error("the code before is not kept")
	}
	w.ours.mu.Lock()
	one.next = false
	w.ours.mu.Unlock()
	w.again(t)
	if code, before := w.kept(t); code != codeTwo || len(before) != 0 {
		t.Error("the code before is asked for ever")
	}
	// Somebody takes this computer off. It does not come back by itself.
	w.ours.mu.Lock()
	two := w.months[fingerprint("code", codeTwo)]
	two.on, two.off = nil, two.on
	one.on = strings.Fields(fourOthers)
	w.ours.mu.Unlock()
	w.engine.look(t.Context()) // nothing is paid any more, so it asks at once why
	if s := w.again(t); s.MonthReason != TakenOff || s.Devices != 0 || s.PaidUntil != "" {
		t.Errorf("%+v", s)
	}
	if code, _ := w.kept(t); code != "" {
		t.Error("the code is still there")
	}
	// The person enters the code again, and takes this computer off here.
	if s, err := w.client.Month(t.Context(), codeTwo); err != nil || s.MonthReason != "" || s.PaidUntil == "" {
		t.Errorf("%+v %v", s, err)
	}
	if s, err := w.client.MonthOff(t.Context(), ""); err != nil || s.PaidUntil != "" || s.Devices != 0 || s.MonthReason != "" {
		t.Errorf("%+v %v", s, err)
	}
	if code, _ := w.kept(t); code != "" || len(two.on) != 0 {
		t.Error("it is still on the month")
	}
	w.end()
	said, err := os.ReadFile(w.folder + "/log")
	if err != nil || strings.Contains(string(said), codeOne) || strings.Contains(string(said), codeTwo) {
		t.Error("the code stands in the log", err)
	}
}

func TestAMonthWithFiveDevices(t *testing.T) {
	t.Parallel()
	one := &paid{on: strings.Fields(fourOthers + " 5")}
	w := monthWorld(t, map[string]*paid{codeOne: one, codeTwo: {wornOut: true}})
	if _, err := w.client.Month(t.Context(), codeTwo); !errors.Is(err, MonthWornOut) {
		t.Error(err)
	}
	// Nobody has named a device yet.
	if _, err := w.client.MonthOff(t.Context(), "0123456789abcdef"); !errors.Is(err, NotUnderstood) {
		t.Error(err)
	}
	_, err := w.client.Month(t.Context(), codeOne)
	var full Refusal
	if !errors.As(err, &full) || full.Why != MonthFull || len(full.Devices) != 5 || full.Devices[0].Kind != "iphone" {
		t.Fatalf("%+v", err)
	}
	if _, err := w.client.MonthOff(t.Context(), full.Devices[2].ID); err != nil {
		t.Error(err)
	}
	if s, err := w.client.Month(t.Context(), codeOne); err != nil || s.Devices != 5 || slices.Contains(one.on, "3") {
		t.Errorf("%+v %v %q", s, err, one.on)
	}
	// In the next month five others were faster. The code is still there and can be asked with.
	w.ours.mu.Lock()
	one.on = strings.Fields(fourOthers + " 5")
	w.ours.mu.Unlock()
	if s := w.again(t); s.MonthReason != MonthFull || s.Devices != 0 {
		t.Errorf("%+v", s)
	}
	if _, err := w.client.Month(t.Context(), ""); !errors.As(err, &full) || len(full.Devices) != 5 {
		t.Errorf("%+v", err)
	}
}

func TestAMonthThatIsOver(t *testing.T) {
	t.Parallel()
	one, two := &paid{isClosed: true}, &paid{isClosed: true}
	w := monthWorld(t, map[string]*paid{codeOne: one, codeTwo: two})
	closes := func(m *paid, is bool) {
		w.ours.mu.Lock()
		defer w.ours.mu.Unlock()
		m.isClosed, m.on = is, nil
	}
	if _, err := w.client.Month(t.Context(), codeOne); !errors.Is(err, MonthOver) {
		t.Error(err)
	}
	if s := w.again(t); s.MonthReason != MonthOver || s.Devices != 0 || s.PaidUntil != "" {
		t.Errorf("%+v", s)
	}
	// The other device pays the next one with the same code. Nobody has to enter it again.
	closes(one, false)
	if s := w.again(t); s.MonthReason != "" || s.Devices != 1 || s.PaidUntil == "" {
		t.Errorf("%+v", s)
	}
	// An old code does not take the place of a month that is paid.
	if _, err := w.client.Month(t.Context(), codeTwo); !errors.Is(err, MonthOver) {
		t.Error(err)
	}
	if code, before := w.kept(t); code != codeOne || len(before) != 0 {
		t.Error("the month in use is not the one any more")
	}
	if s := w.again(t); s.MonthReason != "" || s.Devices != 1 {
		t.Errorf("%+v", s)
	}
	// It ends while it is in use.
	closes(one, true)
	if s := w.again(t); s.MonthReason != MonthOver || s.Devices != 0 || s.PaidUntil != "" {
		t.Errorf("%+v", s)
	}
	if s, err := w.client.MonthOff(t.Context(), ""); err != nil || s.MonthReason != "" {
		t.Errorf("%+v %v", s, err)
	}
	if code, _ := w.kept(t); code != "" {
		t.Error("the code is still there")
	}
}

// The month has ended, and our server could not ask whether the next one is paid. So nobody knows that it is over.
func TestNobodyKnowsWhetherTheNextMonthIsPaid(t *testing.T) {
	t.Parallel()
	one, older := &paid{isClosed: true, next: true}, &paid{}
	w := monthWorld(t, map[string]*paid{codeOne: one, codeTwo: older})
	if _, err := w.client.Month(t.Context(), codeTwo); err != nil {
		t.Fatal(err)
	}
	if _, err := w.client.Month(t.Context(), codeOne); !errors.Is(err, ServiceDown) {
		t.Error("it is entered: ", err)
	}
	if code, _ := w.kept(t); code != codeTwo {
		t.Error("the code is kept")
	}
	is := func(closed, next bool) {
		w.ours.mu.Lock()
		defer w.ours.mu.Unlock()
		one.isClosed, one.next, older.isClosed = closed, next, closed
	}
	is(false, false)
	if _, err := w.client.Month(t.Context(), codeOne); err != nil {
		t.Fatal(err)
	}
	is(true, true)
	if s := w.again(t); s.MonthReason != "" || s.Devices != 1 {
		t.Errorf("it is in use: %+v", s)
	}
	if code, before := w.kept(t); code != codeOne || len(before) != 0 {
		t.Error("only the older code is over: ", code, before)
	}
	is(true, false)
	if s := w.again(t); s.MonthReason != MonthOver {
		t.Errorf("now our server knows it: %+v", s)
	}
}

// The person chooses from the devices of one month while another one is in use. Only what they have seen can be taken
// off, and it is taken off there.
func TestADeviceOfAnotherMonth(t *testing.T) {
	t.Parallel()
	one, two := &paid{on: strings.Fields(fourOthers)}, &paid{on: []string{"6", "7", "8", "9", "10"}}
	w := monthWorld(t, map[string]*paid{codeOne: one, codeTwo: two})
	if _, err := w.client.Month(t.Context(), codeOne); err != nil {
		t.Fatal(err)
	}
	if _, err := w.client.Month(t.Context(), codeTwo); !errors.Is(err, MonthFull) {
		t.Fatal(err)
	}
	// It is on the month in use, and nobody has shown it.
	if _, err := w.client.MonthOff(t.Context(), fingerprint("device", "1")[:16]); !errors.Is(err, NotUnderstood) {
		t.Error(err)
	}
	// Somebody asks with the one in use once more, and then takes off what they have seen before.
	if _, err := w.client.Month(t.Context(), ""); err != nil {
		t.Error(err)
	}
	if _, err := w.client.MonthOff(t.Context(), fingerprint("device", "7")[:16]); err != nil {
		t.Error(err)
	}
	w.ours.mu.Lock()
	defer w.ours.mu.Unlock()
	if len(one.on) != 5 || len(two.on) != 4 || slices.Contains(two.on, "7") {
		t.Errorf("%q %q", one.on, two.on)
	}
}

// The service asks our server already, and that is slow. Whoever enters a code hears all the same how it went.
func TestAnAnswerThatTakesLong(t *testing.T) {
	t.Parallel()
	w := monthWorld(t, map[string]*paid{codeOne: {}})
	w.engine.asking.Lock()
	go func() {
		time.Sleep(quiet + time.Second)
		w.engine.asking.Unlock()
	}()
	if s, err := w.client.Month(t.Context(), codeOne); err != nil || s.PaidUntil == "" {
		t.Errorf("%+v %v", s, err)
	}
}

// The free amount is used up, and since then another device has paid one more month.
func TestTheNextMonthIsPaidByAnotherDevice(t *testing.T) {
	t.Parallel()
	one := &paid{}
	w := monthWorld(t, map[string]*paid{codeOne: one})
	if _, err := w.client.Month(t.Context(), codeOne); err != nil {
		t.Fatal(err)
	}
	w.ours.mu.Lock()
	one.isClosed, w.spent = true, true
	w.ours.mu.Unlock()
	w.again(t)
	w.on(t, "de-frankfurt")
	if s := w.until(t, Failed, "de-frankfurt", 5*time.Second); s.Reason != ShareUsed {
		t.Errorf("%+v", s)
	}
	w.ours.mu.Lock()
	one.isClosed, one.on = false, nil // it has to ask before it has a place on the new one
	w.ours.mu.Unlock()
	w.engine.asking.Lock()
	w.engine.joined = time.Now().Add(-2 * time.Minute)
	w.engine.asking.Unlock()
	w.on(t, "de-frankfurt")
	w.until(t, On, "de-frankfurt", 20*time.Second)
}

// A new computer in a network from which no new free share is open: with a month the VPN works there.
func TestAMonthWhereNoNewShareIsOpen(t *testing.T) {
	t.Parallel()
	w := monthWorld(t, map[string]*paid{codeOne: {}})
	w.network(func(o *ours) { o.closed = true })
	w.on(t, "de-frankfurt")
	if s := w.until(t, Failed, "de-frankfurt", 5*time.Second); s.Reason != NetworkStopped {
		t.Errorf("%+v", s)
	}
	if _, err := w.client.Month(t.Context(), codeOne); err != nil {
		t.Fatal(err)
	}
	if s := w.until(t, Off, "de-frankfurt", 5*time.Second); s.Reason != "" {
		t.Errorf("it still says that none is open: %+v", s)
	}
	w.on(t, "de-frankfurt")
	w.until(t, On, "de-frankfurt", 20*time.Second)
}

// It was on, the free amount is used up, and now a month is there: it goes on at once.
func TestAMonthWhileItWaits(t *testing.T) {
	t.Parallel()
	w := monthWorld(t, map[string]*paid{codeOne: {}})
	w.on(t, "de-frankfurt")
	w.until(t, On, "de-frankfurt", 20*time.Second)
	w.network(func(o *ours) { o.spent = true })
	w.pretend.mu.Lock()
	mine := w.tunnels[w.now.tunnel]
	w.pretend.mu.Unlock()
	_ = mine.Close()
	w.waits(t, ShareUsed, 5*time.Second)
	time.Sleep(12 * time.Second) // the pauses grow
	if _, err := w.client.Month(t.Context(), codeOne); err != nil {
		t.Fatal(err)
	}
	w.until(t, On, "de-frankfurt", 3*time.Second)
}
