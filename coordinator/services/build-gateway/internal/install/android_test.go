package install

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"testing"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/apk"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/archive"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
)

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

func TestAppKey(t *testing.T) {
	var keys struct {
		Cases []struct {
			Platform, Name, Key string
			Valid               bool
		}
	}
	contract(t, "app_keys", &keys)
	if len(keys.Cases) == 0 {
		t.Fatal("the contract has no key")
	}
	for _, c := range keys.Cases {
		if key, ok := AppKey(c.Platform, c.Name); ok != c.Valid || ok && key != c.Key {
			t.Errorf("%s %q: %q %v", c.Platform, c.Name, key, ok)
		}
	}
}

type outcome struct {
	Refused  string
	Warnings []string
}

func TestJudge(t *testing.T) {
	var apks struct {
		Cases []struct {
			Name  string
			Facts struct {
				Schemes              []string
				Subject, Certificate string
				Debuggable, Split    bool
				MinSDK               int  `json:"min_sdk"`
				TargetSDK            int  `json:"target_sdk"`
				ResourcesPlain       bool `json:"resources_plain"`
			}
			Own, Invitation outcome
		}
	}
	contract(t, "apks", &apks)
	if len(apks.Cases) == 0 {
		t.Fatal("the contract has no app")
	}
	var words struct{ Words []string }
	contract(t, "warnings", &words)
	said := map[string]bool{}
	for _, c := range apks.Cases {
		f := c.Facts
		a := &apk.App{Schemes: f.Schemes, Subject: f.Subject, Certificate: "this", Debuggable: f.Debuggable, Part: f.Split, MinSDK: f.MinSDK, TargetSDK: f.TargetSDK, ResourcesPlain: f.ResourcesPlain}
		before, ok := map[string]string{"none": "", "same": "this", "other": "another"}[f.Certificate]
		if !ok {
			t.Fatalf("%s: a certificate %q", c.Name, f.Certificate)
		}
		for kind, want := range map[string]outcome{KindOwn: c.Own, invitation: c.Invitation} {
			warnings, err := judge(a, before, kind)
			var p *archive.Problem
			code := ""
			if errors.As(err, &p) {
				code = p.Code
			}
			if code != want.Refused || err == nil && !slices.Equal(warnings, want.Warnings) {
				t.Errorf("%s, %s: %v %v, want %+v", c.Name, kind, warnings, err, want)
			}
			for _, w := range warnings {
				said[w] = true
			}
		}
	}
	for _, w := range words.Words {
		if !said[w] {
			t.Errorf("the page knows the warning %s, and no app here has it", w)
		}
		delete(said, w)
	}
	if len(said) > 0 {
		t.Errorf("warnings that the page does not know: %v", said)
	}

	// The oldest signature is not checked here, so nobody knows whose it is.
	_, err := judge(&apk.App{Schemes: []string{"v1"}, TargetSDK: 29, ResourcesPlain: true}, "", KindOwn)
	var p *archive.Problem
	if !errors.As(err, &p) || p.Code != archive.SignatureTooOld {
		t.Error(err)
	}
}

func TestChooseAndroid(t *testing.T) {
	results := func(names ...string) (all []builds.Artifact) {
		for _, n := range names {
			all = append(all, builds.Artifact{Name: n})
		}
		return all
	}
	for _, c := range []struct {
		results     []builds.Artifact
		named, want string
		err         error
		code        string
	}{
		{results: results("app-release-unsigned.apk", "mapping.txt"), want: "app-release-unsigned.apk"},
		{results: results("app-debug-androidTest.apk", "app-debug.apk", "app-release.aab"), want: "app-debug.apk"},
		{results: results("app-debug.apk", "app-release.apk"), err: ErrSeveralApps},
		{results: results("app-debug.apk", "app-release.apk"), named: "app-release.apk", want: "app-release.apk"},
		{results: results("app-debug.apk"), named: "app.apk", err: builds.ErrNoSuchFile},
		{results: results("app-release.aab"), code: archive.IsBundle},
		{results: results("app-release.aab", "app-debug.apk"), named: "app-release.aab", code: archive.IsBundle},
		{results: results("app-debug-androidTest.apk"), err: ErrNoApp},
		{results: results("app-debug-androidTest.apk"), named: "app-debug-androidTest.apk", want: "app-debug-androidTest.apk"},
		{results: results("index.html"), err: ErrNoApp},
		{err: ErrNoApp},
	} {
		got, err := chooseAndroid(c.results, c.named)
		var p *archive.Problem
		switch {
		case c.want != "":
			if err != nil || got.Name != c.want {
				t.Errorf("%v %q: %v, %v", c.results, c.named, got, err)
			}
		case c.code != "":
			if !errors.As(err, &p) || p.Code != c.code {
				t.Errorf("%v %q: %v", c.results, c.named, err)
			}
		case !errors.Is(err, c.err):
			t.Errorf("%v %q: %v", c.results, c.named, err)
		}
	}
}

func TestFileName(t *testing.T) {
	for name, want := range map[string]string{"Shop": "Shop.apk", "Mein Käse & Co.": "Mein-K-se-Co.apk", "店": "com.example.shop.apk", "../../a\"b\r\n": "a-b.apk"} {
		if got := fileName(&File{Facts: Facts{App: archive.App{Name: name, BundleID: "com.example.shop"}}}); got != want {
			t.Errorf("%q: %q", name, got)
		}
	}
}
