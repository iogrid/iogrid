package apk_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/apk/apktest"
)

// With Google's own tools, where they are: what they write is read here, and what apktest writes
// passes for them. So the other tests do not only agree with themselves.
//
//	with-android go test ./internal/apk
func TestWithTheToolsOfAndroid(t *testing.T) {
	home := os.Getenv("ANDROID_HOME")
	if home == "" {
		t.Skip("no Android kit here (ANDROID_HOME)")
	}
	newest := func(pattern string) string {
		all, _ := filepath.Glob(filepath.Join(home, pattern))
		if len(all) == 0 {
			t.Fatalf("the Android kit has no %s", pattern)
		}
		slices.Sort(all)
		return all[len(all)-1]
	}
	dir := t.TempDir()
	in := func(name string) string { return filepath.Join(dir, name) }
	run := func(name string, args ...string) string {
		t.Helper()
		out, err := exec.Command(name, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", filepath.Base(name), err, out)
		}
		return string(out)
	}
	tool := func(name string) string { return newest("build-tools/*/" + name) }

	for name, content := range map[string]string{
		"AndroidManifest.xml": `<manifest xmlns:android="http://schemas.android.com/apk/res/android" package="org.example.real"
  android:versionCode="7" android:versionName="2.0-beta">
  <uses-sdk android:minSdkVersion="24" android:targetSdkVersion="35"/>
  <uses-permission android:name="android.permission.CAMERA"/>
  <application android:label="@string/app_name" android:debuggable="true"/>
</manifest>`,
		"res/values/strings.xml":    `<resources><string name="app_name">Real &amp; Söhne</string></resources>`,
		"res/values-fr/strings.xml": `<resources><string name="app_name">Vrai</string></resources>`,
	} {
		if err := os.MkdirAll(filepath.Dir(in(name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(in(name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run(tool("aapt2"), "compile", "--dir", in("res"), "-o", in("res.zip"))
	for _, how := range [][]string{nil, {"--enable-sparse-encoding"}, {"--enable-compact-entries"}} {
		args := append([]string{"link", "-I", newest("platforms/*/android.jar"), "--manifest", in("AndroidManifest.xml"), "-o", in("plain.apk")}, how...)
		run(tool("aapt2"), append(args, in("res.zip"))...)
		b, err := os.ReadFile(in("plain.apk"))
		if err != nil {
			t.Fatal(err)
		}
		a := read(t, b)
		if a.Name != "Real & Söhne" || a.Package != "org.example.real" || a.Version != "2.0-beta" || a.Build != "7" || a.MinSDK != 24 || a.TargetSDK != 35 ||
			!a.Debuggable || a.Unsigned() == "" || !slices.Equal(a.Permissions, []string{"android.permission.CAMERA"}) {
			t.Errorf("%v: %+v", how, a)
		}
	}
	b, _ := os.ReadFile(in("plain.apk"))
	built := read(t, b)
	run(tool("zipalign"), "-f", "4", in("plain.apk"), in("aligned.apk"))

	for name, key := range map[string][]string{"RSA": {"-keyalg", "RSA", "-keysize", "2048"}, "long RSA": {"-keyalg", "RSA", "-keysize", "4096"}, "EC": {"-keyalg", "EC", "-groupname", "secp256r1"}} {
		store := in(strings.ReplaceAll(name, " ", "-") + ".p12")
		run("keytool", append([]string{"-genkeypair", "-storetype", "PKCS12", "-keystore", store, "-storepass", "throwaway", "-alias", "a", "-dname", "CN=Real"}, key...)...)
		for _, schemes := range []string{"v2", "v2 v3", "v1 v2 v3", "v1"} {
			args := []string{"sign", "--ks", store, "--ks-pass", "pass:throwaway", "--out", in("signed.apk"), "--min-sdk-version", "24"}
			for _, s := range []string{"v1", "v2", "v3"} {
				args = append(args, fmt.Sprintf("--%s-signing-enabled=%v", s, strings.Contains(schemes, s)))
			}
			run(tool("apksigner"), append(args, in("aligned.apk"))...)
			b, err := os.ReadFile(in("signed.apk"))
			if err != nil {
				t.Fatal(err)
			}
			a := read(t, b)
			if strings.Join(a.Schemes, " ") != schemes || a.Unsigned() != "" {
				t.Errorf("%s, %s: %v %q", name, schemes, a.Schemes, a.Unsigned())
			}
			if err := a.IsBuild(built); err != nil {
				t.Errorf("%s, %s: %v", name, schemes, err)
			}
			if schemes == "v1" {
				continue // for this target apksigner does not take it either
			}
			if says := run(tool("apksigner"), "verify", "--print-certs", in("signed.apk")); a.Certificate == "" || !strings.Contains(says, a.Certificate) || a.Subject != "CN=Real" {
				t.Errorf("%s, %s: %q of %q, and apksigner says %s", name, schemes, a.Certificate, a.Subject, says)
			}
			// The slip that people make.
			run(tool("zipalign"), "-f", "4", in("signed.apk"), in("again.apk"))
			if b, err = os.ReadFile(in("again.apk")); err != nil {
				t.Fatal(err)
			}
			if a := read(t, b); a.Unsigned() == "" && !a.OnlyOldest() {
				t.Errorf("%s, %s: zipalign after apksigner is not seen: %v", name, schemes, a.Schemes)
			}
		}
	}

	// And ours for them.
	if err := os.WriteFile(in("ours.apk"), apktest.NewKey("Ours").Sign(apktest.Shop.Unsigned()), 0o600); err != nil {
		t.Fatal(err)
	}
	if says := run(tool("apksigner"), "verify", "--verbose", in("ours.apk")); !strings.Contains(says, "(APK Signature Scheme v3): true") {
		t.Errorf("apksigner says %s", says)
	}
	if says := run(tool("aapt2"), "dump", "badging", in("ours.apk")); !strings.Contains(says, "package: name='com.example.shop'") ||
		!strings.Contains(says, "application-label:'Shop'") {
		t.Errorf("aapt2 says %s", says)
	}
}
