package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/archive"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/install"
)

// The sections of docs/contracts/builds-v1 about the install link. The page reads the same file.
func contract(t *testing.T, section string, into any) {
	t.Helper()
	raw, err := os.ReadFile("../../../../../docs/contracts/builds-v1/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(raw, &all); err != nil {
		t.Fatal(err)
	}
	if all[section] == nil {
		t.Fatalf("the contract has no section %s", section)
	}
	if err := json.Unmarshal(all[section], into); err != nil {
		t.Fatal(err)
	}
}

func TestInstalls_RefusalsOfTheContract(t *testing.T) {
	var refusals struct {
		Words []struct {
			Word   string
			Status int
		}
	}
	contract(t, "refusals", &refusals)
	if len(refusals.Words) == 0 {
		t.Fatal("the contract has no refusal")
	}
	ours := map[string]error{"not_signed": install.ErrNotSigned, "other_platform": install.ErrOtherPlatform}
	for _, c := range refusals.Words {
		err := ours[c.Word]
		if err == nil {
			err = &archive.Problem{Code: c.Word, Detail: "detail"}
		}
		if strings.HasPrefix(err.Error(), ": ") {
			t.Errorf("%s has no sentence", c.Word)
		}
		w := httptest.NewRecorder()
		(&handlers{}).installError(w, httptest.NewRequest(http.MethodPost, "/", nil), err)
		var got struct{ Error, Message string }
		if json.Unmarshal(w.Body.Bytes(), &got) != nil || w.Code != c.Status || got.Error != c.Word || got.Message == "" {
			t.Errorf("%s: %d %s", c.Word, w.Code, w.Body)
		}
	}
}

// same says whether an answer of ours has the same fields as one of the contract, with the same
// values.
func same(t *testing.T, ours any, theirs json.RawMessage) bool {
	t.Helper()
	b, err := json.Marshal(ours)
	if err != nil {
		t.Fatal(err)
	}
	var one, two map[string]any
	if err := errors.Join(json.Unmarshal(b, &one), json.Unmarshal(theirs, &two)); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(one, two) {
		t.Errorf("ours:   %v\ntheirs: %v", one, two)
		return false
	}
	return true
}

func TestInstalls_LookupsOfTheContract(t *testing.T) {
	var lookups struct {
		Cases []struct {
			Name     string
			Platform *string
			Answer   json.RawMessage
		}
	}
	contract(t, "lookups", &lookups)
	written := map[string]int{}
	for _, c := range lookups.Cases {
		if c.Name == "a server of today" || c.Platform == nil {
			continue // answers that we do not give
		}
		var a struct {
			Kind, Name string
			Size       int64
			MinimumIOS string    `json:"minimum_ios"`
			ExpiresAt  time.Time `json:"expires_at"`

			MinimumAndroid string `json:"minimum_android"`
			PackageName    string `json:"package_name"`
			Certificate    string `json:"certificate_sha256"`
			Registered     string
			Permissions    []string
			Warnings       []string
		}
		if err := json.Unmarshal(c.Answer, &a); err != nil {
			t.Fatal(err)
		}
		f := &install.File{Bytes: a.Size, Facts: install.Facts{App: archive.App{Name: a.Name, BundleID: a.PackageName, MinimumOS: a.MinimumIOS}}}
		if *c.Platform == "android" {
			f.Facts.Platform = "android"
			f.Facts.Android = &install.Android{Minimum: a.MinimumAndroid, Certificate: a.Certificate, Permissions: a.Permissions, Warnings: a.Warnings}
		}
		got := lookupOf(&install.Link{Kind: a.Kind, ExpiresAt: a.ExpiresAt, File: f})
		if got.androidJSON != nil {
			if got.Registered != "unknown" {
				t.Errorf("we say that a maker is registered: %q", got.Registered)
			}
			got.Registered = a.Registered // as long as we cannot ask Google
		}
		if same(t, got, c.Answer) {
			written[*c.Platform]++
		}
	}
	if written["ios"] == 0 || written["android"] == 0 {
		t.Errorf("answers of the contract that we give: %v", written)
	}
}

func TestInstalls_DownloadsOfTheContract(t *testing.T) {
	var downloads struct {
		Cases []struct {
			Status int
			Answer json.RawMessage
		}
	}
	contract(t, "downloads", &downloads)
	if len(downloads.Cases) == 0 {
		t.Fatal("the contract has no download")
	}
	for _, c := range downloads.Cases {
		var a downloadAnswer
		if err := json.Unmarshal(c.Answer, &a); err != nil {
			t.Fatal(err)
		}
		base, rest, ok := strings.Cut(a.URL, filesPath)
		secret, name, _ := strings.Cut(rest, "/")
		address, good := install.ParseSecret(secret)
		if !ok || !good || c.Status != http.StatusCreated {
			t.Fatalf("%d %q", c.Status, a.URL)
		}
		h := &handlers{deps: Deps{PublicBase: base}}
		same(t, h.downloadOf(&install.Download{Address: address, Name: name, ExpiresAt: a.ExpiresAt, File: &install.File{Bytes: a.Size, SHA256: a.SHA256}}), c.Answer)
	}
}
