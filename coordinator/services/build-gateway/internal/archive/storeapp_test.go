package archive

import (
	"bytes"
	"errors"
	"testing"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/archive/apptest"
)

func TestReadStoreApp(t *testing.T) {
	app := func(profile []string, more map[string][]byte) []byte {
		return apptest.StoreApp("org.example.Demo", "1.2", "57", profile, more)
	}
	for name, c := range map[string]struct {
		file []byte
		want Signed
	}{
		"for the store":           {app(nil, nil), ForStore},
		"for single iPhones":      {app([]string{"ProvisionedDevices", "<array><string>one</string></array>"}, nil), ForPhones},
		"for those of a company":  {app([]string{"ProvisionsAllDevices", "<true/>"}, nil), ForPhones},
		"without a profile":       {app(nil, map[string][]byte{"embedded.mobileprovision": nil}), Unsigned},
		"without a signature":     {app(nil, map[string][]byte{"_CodeSignature/CodeResources": nil}), Unsigned},
		"a profile nobody reads":  {app(nil, map[string][]byte{"embedded.mobileprovision": []byte("0\x82 something")}), SignedUnknown},
		"a profile that is a lie": {app(nil, map[string][]byte{"embedded.mobileprovision": []byte("</plist><?xml")}), SignedUnknown},
	} {
		got, err := ReadStoreApp(bytes.NewReader(c.file), int64(len(c.file)))
		if want := (StoreApp{BundleID: "org.example.Demo", Version: "1.2", Build: "57", Signed: c.want}); err != nil || *got != want {
			t.Errorf("%s: %+v, %v; want %+v", name, got, err, want)
		}
	}
}

func TestReadStoreApp_NoApp(t *testing.T) {
	half := apptest.StoreApp("org.example.Demo", "1.2", "57", nil, nil)
	for name, file := range map[string][]byte{
		"nothing":               nil,
		"half of it":            half[:len(half)/2],
		"an archive of Xcode":   apptest.Archive("Demo", "org.example.Demo", "1.2", nil),
		"no identifier":         apptest.StoreApp("not one", "1.2", "57", nil, nil),
		"no version":            apptest.StoreApp("org.example.Demo", "", "57", nil, nil),
		"a build number of two": apptest.StoreApp("org.example.Demo", "1.2", "5\n7", nil, nil),
		"no list": apptest.StoreApp("org.example.Demo", "1.2", "57", nil,
			map[string][]byte{"Info.plist": []byte("this is none")}),
	} {
		got, err := ReadStoreApp(bytes.NewReader(file), int64(len(file)))
		if _, ok := errors.AsType[*Problem](err); !ok {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
}
