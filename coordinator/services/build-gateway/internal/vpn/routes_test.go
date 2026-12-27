package vpn

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

const token = "a-service-token-that-is-long-enough"

const ownerPath = "/internal/v1/owners/" + owner + "/vpn"

func call(t *testing.T, s *Routes, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	s.ServiceToken = token
	r := chi.NewRouter()
	s.Mount(r)
	req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Error("it may be kept")
	}
	return w
}

func refusedWith(t *testing.T, w *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	var is struct{ Error, Message string }
	if err := json.Unmarshal(w.Body.Bytes(), &is); err != nil || w.Code != status || is.Error != code || is.Message == "" {
		t.Errorf("%d %s, not %d %s", w.Code, w.Body, status, code)
	}
}

const order = `{"computer":"` + home + `","computer_name":"Study","name":"My iPhone"}`

func (w *world) routes() *Routes {
	return &Routes{Door: w.Door, Passes: w.table, Logger: w.Logger, Address: "home.example", NotOfferedIn: NotOffered}
}

func TestWhileItIsOff(t *testing.T) {
	table := &inMemory{}
	s := &Routes{Passes: table, NotOfferedIn: NotOffered}
	w := call(t, s, "GET", ownerPath+"?computer="+home, "")
	var is State
	if err := json.Unmarshal(w.Body.Bytes(), &is); err != nil || is.On || is.Lines == nil || is.Devices == nil || !slices.Contains(is.NotOfferedIn, "OM") {
		t.Errorf("%s, %v", w.Body, err)
	}
	refusedWith(t, call(t, s, "POST", ownerPath+"/devices", order), 503, "vpn_off")
	refusedWith(t, call(t, s, "DELETE", ownerPath+"/devices/x", ""), 503, "vpn_off")
	// Whoever leaves us leaves nothing behind, also not from the time when it was on.
	_, _, _ = table.Make(t.Context(), owner, home, "Study", "iPhone")
	if w := call(t, s, "DELETE", ownerPath, ""); w.Code != http.StatusNoContent || len(table.has) != 0 {
		t.Errorf("%d %s, %d are left", w.Code, w.Body, len(table.has))
	}
}

func TestAllDevicesOfAPersonEnd(t *testing.T) {
	w := newWorld(t)
	w.its.connect(t, w.line)
	_, one := w.device(t)
	_, two := w.device(t)
	other, _, _ := w.table.Make(t.Context(), "somebody else", home, "Study", "iPhone")
	var open []*tunnel
	for _, pass := range []string{one, two} {
		conn := w.phone(pass).mustConnect(t, "shop.example:443")
		conn.says(t, "hello")
		open = append(open, conn)
	}
	s := w.routes()
	w.table.fails = errors.New("the database is away")
	refusedWith(t, call(t, s, "DELETE", ownerPath, ""), 503, "try_again")
	w.table.fails = nil
	for range 2 { // the one who asks may ask again
		if gone := call(t, s, "DELETE", ownerPath, ""); gone.Code != http.StatusNoContent {
			t.Error(gone.Code, gone.Body)
		}
	}
	for _, conn := range open {
		conn.breaksOff(t)
	}
	if left, _ := w.table.Of(t.Context(), "somebody else"); len(w.table.has) != 1 || len(left) != 1 || left[0].ID != other.ID {
		t.Errorf("%+v is left", w.table.has)
	}
}

func TestOnlyOurServices(t *testing.T) {
	r := chi.NewRouter()
	(&Routes{ServiceToken: token}).Mount(r)
	for _, path := range []string{"GET " + ownerPath, "DELETE " + ownerPath, "POST " + ownerPath + "/devices", "DELETE " + ownerPath + "/devices/x"} {
		method, path, _ := strings.Cut(path, " ")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), method, path, nil))
		if w.Code != http.StatusUnauthorized {
			t.Errorf("%s: %d", path, w.Code)
		}
	}
}

func TestADeviceIsAddedAndEnded(t *testing.T) {
	w := newWorld(t)
	s := w.routes()
	devices := ownerPath + "/devices"
	refusedWith(t, call(t, s, "POST", devices, order), 409, "no_line")
	w.its.yes = false
	w.its.connect(t, w.line)
	// It has a line, for something else.
	refusedWith(t, call(t, s, "POST", devices, order), 409, "no_line")
	w.its.yes = true

	// Only providers-svc says where a computer stands. What the caller says of it counts for nothing.
	for _, country := range []string{"OM", "", "de", "Germany"} {
		w.stands(owner, country, nil)
		refusedWith(t, call(t, s, "POST", devices, strings.Replace(order, "{", `{"country":"DE",`, 1)), 403, "not_offered")
	}
	w.stands(owner, "DE", nil)
	for _, wrong := range []string{"", "{}", strings.Replace(order, home, "x", 1), strings.Replace(order, "My iPhone", " \\n ", 1)} {
		refusedWith(t, call(t, s, "POST", devices, wrong), 400, "bad_request")
	}
	refusedWith(t, call(t, s, "GET", "/internal/v1/owners/me/vpn", ""), 400, "bad_request")
	w.stands("somebody else", "DE", nil)
	refusedWith(t, call(t, s, "POST", devices, order), 403, "not_yours")
	w.stands("", "", errors.New("no answer"))
	refusedWith(t, call(t, s, "POST", devices, order), 503, "try_again")
	w.stands(owner, "DE", nil)
	if len(w.table.has) != 0 {
		t.Fatal("a pass was made")
	}

	made := call(t, s, "POST", devices, strings.Replace(order, "My iPhone", "Mum & Dad's <iPad>", 1))
	if made.Code != http.StatusCreated || made.Header().Get("Content-Type") != fileType {
		t.Fatal(made.Code, made.Body)
	}
	file := made.Body.String()
	pass := regexp.MustCompile(`<key>Iogrid-Pass</key>\s*<string>([a-z]{43})</string>`).FindStringSubmatch(file)
	if pass == nil {
		t.Fatal(file)
	}
	// With what stands in the file a device gets out.
	conn := w.phone(pass[1]).mustConnect(t, "shop.example:443")
	conn.says(t, "hello")

	shown := call(t, s, "GET", ownerPath+"?computer="+home+"&computer="+owner, "")
	var is State
	if err := json.Unmarshal(shown.Body.Bytes(), &is); err != nil {
		t.Fatal(err)
	}
	if !is.On || is.GBADay != 10 || !slices.Equal(is.Lines, []string{home}) || len(is.Devices) != 1 || is.Devices[0].Name != "Mum & Dad's <iPad>" {
		t.Errorf("%+v", is)
	}
	if strings.Contains(shown.Body.String(), pass[1]) || strings.Contains(w.log.String(), pass[1]) {
		t.Error("the pass is shown again")
	}
	id := is.Devices[0].ID
	other := strings.Replace(devices, owner, home, 1)
	refusedWith(t, call(t, s, "DELETE", other+"/"+id, ""), 404, "not_found")
	conn.says(t, "still here")
	if gone := call(t, s, "DELETE", devices+"/"+id, ""); gone.Code != http.StatusNoContent {
		t.Error(gone.Code, gone.Body)
	}
	conn.breaksOff(t)
	refusedWith(t, call(t, s, "DELETE", devices+"/"+id, ""), 404, "not_found")

	for range maxDevices {
		if one := call(t, s, "POST", devices, order); one.Code != http.StatusCreated {
			t.Error(one.Code, one.Body)
		}
	}
	refusedWith(t, call(t, s, "POST", devices, order), 409, "too_many")
}

func TestTheSettingsFile(t *testing.T) {
	s := settings{
		Device:  Device{ID: "d1", Name: `Mum & Dad's "<iPad>"`, ComputerName: "</string>"},
		Address: "https://home.example/", Pass: "the-pass", Around: []string{"iogrid.example", "a&b"},
	}
	raw, err := s.write()
	if err != nil {
		t.Fatal(err)
	}
	// It is XML, and what people have written stays text.
	var texts []string
	for in := xml.NewDecoder(strings.NewReader(string(raw))); ; {
		piece, err := in.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if text, ok := piece.(xml.CharData); ok && strings.TrimSpace(string(text)) != "" {
			texts = append(texts, string(text))
		}
	}
	for _, want := range [][]string{
		{"HTTP2RelayURL", "https://home.example/"},
		{"Iogrid-Pass", "the-pass"},
		{"ExcludedDomains", "iogrid.example", "a&b"},
		{"PayloadType", "com.apple.relay.managed"},
		{"PayloadDisplayName", "ioGrid: through </string>"},
		{"PayloadDescription", `Mum & Dad's "<iPad>" goes into the internet through </string>. Take this away to stop it.`},
	} {
		if !strings.Contains(strings.Join(texts, "\n")+"\n", strings.Join(want, "\n")+"\n") {
			t.Errorf("%q is not in %q", want, texts)
		}
	}
	if again, _ := s.write(); string(again) != string(raw) || s.UUID("file") == s.UUID("relay") {
		t.Error("the ids are wrong")
	}
}

func TestCountriesAndNames(t *testing.T) {
	if all, err := Countries(" "); err != nil || !slices.Equal(all, NotOffered) || !slices.IsSorted(all) {
		t.Error(all, err)
	}
	if all, err := Countries("fr, AT"); err != nil || !slices.Equal(all, []string{"FR", "AT"}) {
		t.Error(all, err)
	}
	if _, err := Countries("France"); err == nil {
		t.Error("France is a code")
	}
	for in, want := range map[string]string{"  My\n iPhone\x00 ": "My iPhone", "\xff": "", strings.Repeat("ü", 70): strings.Repeat("ü", 64)} {
		if got := words(in); got != want {
			t.Errorf("%q became %q", in, got)
		}
	}
}
