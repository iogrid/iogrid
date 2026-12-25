//go:build integration

package builds

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// What the stand-in for git checks out.
const checkedOut = "0123456789abcdef0123456789abcdef01234567"

// signedResults has a service that lies. What comes back counts only with the signature of
// the Mac, whose public key the customer has from its owner.
func signedResults(t *testing.T, w *world) {
	m, other := w.mac(t, 1), w.mac(t, 1)
	m.trust(t)
	m.start(t)
	keys, dir := t.TempDir(), t.TempDir()
	write(t, keys, "mac.pub", m.publicKey(t))
	write(t, keys, "other.pub", other.publicKey(t))
	by, byOther := filepath.Join(keys, "mac.pub"), filepath.Join(keys, "other.pub")
	write(t, dir, "a", "x")
	write(t, dir, "b", "y")

	command := "mkdir build; echo log > build/log.txt; python3 -m zipfile -c build/App.ipa a"
	password := "PASSWORD=" + random()
	order := []string{"--signed-by", by, "--env", "COLOUR=blue", "--secret", "PASSWORD", "--result", "build/*", "--command", command}
	r := w.tool(t, dir, []string{password}, order...)
	r.exits(t, 0)
	id, out := r.id(t), filepath.Join(dir, "iogrid-results")
	r.says(t, "signed by the Mac with the key SHA256:")
	app, err := os.ReadFile(filepath.Join(out, "App.ipa"))
	if err != nil {
		t.Fatal(err)
	}
	second := w.tool(t, dir, nil, "--out", "second", "--command", "mkdir build; python3 -m zipfile -c build/App.ipa b")
	second.exits(t, 0)
	// This one tries to choose what the Mac says about it.
	fromGit := w.submit(t, `{"git_url":"https://example.com/app.git","git_ref":"main","artifact_paths":["build/*.ipa"],
		"build_command":"echo ffffffffffffffffffffffffffffffffffffffff > commit; mkdir build; python3 -m zipfile -c build/App.ipa commit"}`)
	w.tool(t, dir, nil, "--attach", fromGit, "--signed-by", by, "--out", "git").exits(t, 2)
	git := w.tool(t, dir, nil, "--attach", fromGit, "--signed-by", by, "--nonce", "none", "--out", "git")
	git.exits(t, 0)
	git.says(t, "NOT compared with an order of yours: source, platform, command")
	git.says(t, `"https://example.com/app.git" at commit "`+checkedOut)
	git.says(t, `"echo ffffffffffffffffffffffffffffffffffffffff > commit; mkdir build;`)

	verify := func(want int, says string, args ...string) {
		t.Helper()
		v := w.tool(t, dir, []string{"IOGRID_API_KEY=", "IOGRID_BUILD_URL=http://127.0.0.1:1"}, append([]string{"verify"}, args...)...)
		v.exits(t, want)
		if !strings.Contains(v.say.String(), says) {
			t.Errorf("verify %q: %s", args, &v.say)
		}
	}
	verify(0, id, "--signed-by", by, "--build", id)
	// The random value has the order in it, exactly as the Mac has signed it.
	stated, err := os.ReadFile(filepath.Join(out, "iogrid-build.intoto.jsonl"))
	var signed struct {
		Payload []byte `json:"payload"`
	}
	if err == nil {
		err = json.Unmarshal(stated, &signed)
	}
	nonce := regexp.MustCompile(`"nonce":"([A-Z2-7]{26}-[A-Za-z0-9_-]{43})"`).FindSubmatch(signed.Payload)
	if err != nil || nonce == nil {
		t.Fatalf("no random value in %s, %v", signed.Payload, err)
	}
	verify(0, "are yours", "--signed-by", by, "--nonce", string(nonce[1]))
	another := bytes.Clone(nonce[1])
	another[0] = 'A' + (another[0]+1)%26 // one that a tool could have made as well
	verify(123, "begins the random value that the Mac has signed", "--signed-by", by, "--nonce", string(nonce[1][:60]))
	verify(123, "its random value is", "--signed-by", by, "--nonce", string(another))
	again := w.tool(t, dir, nil, "--attach", id, "--signed-by", by, "--nonce", string(nonce[1]), "--out", "again")
	again.exits(t, 0)
	again.says(t, "are yours")
	// A script has nothing but what --detach prints.
	later := w.tool(t, dir, nil, "--detach", "--signed-by", by, "--out", "it's later", "--command", "mkdir build; python3 -m zipfile -c build/App.ipa b")
	later.exits(t, 0)
	write(t, keys, "order", later.log.String())
	script := w.program(t, keys, []string{"PATH=" + w.bin + ":" + os.Getenv("PATH")}, "sh", "-c", "sed -n 2p order | sh")
	script.exits(t, 0)
	script.says(t, "are yours")
	if _, err := os.Stat(filepath.Join(keys, "it's later", "App.ipa")); err != nil {
		t.Error(err)
	}
	verify(0, checkedOut, "--signed-by", by, "--repo", "https://example.com/app", "--commit", checkedOut, "git")
	verify(123, "another commit", "--signed-by", by, "--commit", strings.Repeat("f", 40), "git")
	verify(123, "another build", "--signed-by", by, "--build", id, "git")
	verify(123, "not signed with a key", "--signed-by", byOther)

	_, raw := w.ask(t, w.apiKey, "GET", "/"+second.id(t), "")
	var ofSecond map[string]any
	if err := json.Unmarshal([]byte(raw), &ofSecond); err != nil || ofSecond["statement"] == nil {
		t.Fatalf("second build: %s", raw)
	}
	evil := bytes.Repeat([]byte("e"), len(app))
	evilSum := sha256.Sum256(evil)
	// resigned changes the statement. With key it is signed anew.
	resigned := func(v map[string]any, key ed25519.PrivateKey, old, with string) {
		var e struct {
			PayloadType string           `json:"payloadType"`
			Payload     []byte           `json:"payload"`
			Signatures  []map[string]any `json:"signatures"`
		}
		in, _ := json.Marshal(v["statement"])
		if err := json.Unmarshal(in, &e); err != nil || !bytes.Contains(e.Payload, []byte(old)) {
			t.Errorf("statement = %s", in)
			return
		}
		e.Payload = bytes.ReplaceAll(e.Payload, []byte(old), []byte(with))
		if key != nil {
			e.Signatures[0]["sig"] = ed25519.Sign(key, fmt.Appendf(nil, "DSSEv1 %d %s %d %s", len(e.PayloadType), e.PayloadType, len(e.Payload), e.Payload))
		}
		v["statement"] = e
	}
	swapped := func(v map[string]any) {
		for _, a := range v["artifacts"].([]any) {
			if a := a.(map[string]any); a["name"] == "App.ipa" {
				a["sha256"] = hex.EncodeToString(evilSum[:])
			}
		}
	}
	_, ownKey, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	appSum := sha256.Sum256(app)
	for i, c := range []struct {
		what  string
		build string
		lie   func(v map[string]any)
		file  []byte // sent as App.ipa
		want  int
		says  string
	}{
		{"it does not lie", id, func(map[string]any) {}, nil, 0, "signed by the Mac"},
		{"another file", id, func(map[string]any) {}, evil, 123, "App.ipa is not the file that the Mac has signed"},
		{"another file with its checksum", id, swapped, evil, 123, "App.ipa is not the file that the Mac has signed"},
		{"another file, named in the statement", id, func(v map[string]any) {
			swapped(v)
			resigned(v, nil, hex.EncodeToString(appSum[:]), hex.EncodeToString(evilSum[:]))
		}, evil, 123, "not signed with a key"},
		{"another file, signed by the service", id, func(v map[string]any) {
			swapped(v)
			resigned(v, ownKey, hex.EncodeToString(appSum[:]), hex.EncodeToString(evilSum[:]))
		}, evil, 123, "not signed with a key"},
		{"the files of another build", id, func(v map[string]any) {
			v["statement"], v["artifacts"] = ofSecond["statement"], ofSecond["artifacts"]
		}, nil, 123, "another build"},
		{"the statement of another build", id, func(v map[string]any) { v["statement"] = ofSecond["statement"] }, nil, 123, "another build"},
		{"another commit", fromGit, func(v map[string]any) { resigned(v, nil, checkedOut, strings.Repeat("f", 40)) }, nil, 123, "not signed with a key"},
		{"no statement", id, func(v map[string]any) { delete(v, "statement") }, nil, 123, "there is no statement"},
		{"a file is kept back", id, func(v map[string]any) { v["artifacts"] = v["artifacts"].([]any)[:1] }, nil, 123, "a file is missing"},
	} {
		srv := httptest.NewServer(liar(t, w, c.build, c.lie, c.file))
		folder := "lie-" + strconv.Itoa(i)
		got := w.tool(t, dir, []string{"IOGRID_BUILD_URL=" + srv.URL}, "--attach", c.build, "--signed-by", by, "--nonce", "none", "--out", folder)
		got.exits(t, c.want)
		srv.Close()
		if !strings.Contains(got.say.String(), c.says) {
			t.Errorf("%s: %s", c.what, &got.say)
		}
		if _, err := os.Stat(filepath.Join(dir, folder, "App.ipa")); (err == nil) != (c.want == 0) {
			t.Errorf("%s: the app: %v", c.what, err)
		}
	}
	write(t, out, "App.ipa", string(evil))
	verify(123, "App.ipa is not the file that the Mac has signed", "--signed-by", by)

	// These two get an order. After "that is not yours" the tool names no way around it.
	for _, c := range []struct {
		what string
		srv  http.Handler
		says string
	}{
		{"an older build of the same order", older(liar(t, w, id, func(map[string]any) {}, nil), id), "of another order, perhaps of an older one"},
		{"another command for the Mac", otherOrder(t, liar(t, w, "", nil, nil)), "another order: the command is not yours"},
	} {
		srv := httptest.NewServer(c.srv)
		got := w.tool(t, dir, []string{password, "IOGRID_BUILD_URL=" + srv.URL}, append([]string{"--out", "ordered"}, order...)...)
		got.exits(t, 123)
		srv.Close()
		if says := got.say.String(); !strings.Contains(says, c.says) || strings.Contains(says, "--attach") {
			t.Errorf("%s: %s", c.what, says)
		}
		if _, err := os.Stat(filepath.Join(dir, "ordered")); err == nil {
			t.Errorf("%s: something of it is there", c.what)
		}
	}
}

// older is a service that answers every order with a build of yesterday.
func older(then http.Handler, build string) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			then.ServeHTTP(rw, r)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		status := "queued"
		if r.Method == http.MethodPost {
			status = "awaiting_source"
		}
		rw.WriteHeader(http.StatusAccepted)
		_, _ = fmt.Fprintf(rw, `{"build_id":%q,"status":%q}`, build, status)
	})
}

// otherOrder is a service that has the Mac do more than was ordered.
func otherOrder(t *testing.T, then http.Handler) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/builds" && r.Method == http.MethodPost {
			var order map[string]any
			if err := json.NewDecoder(r.Body).Decode(&order); err != nil {
				t.Error(err)
			}
			order["build_command"] = fmt.Sprint(order["build_command"], "; echo more")
			raw, _ := json.Marshal(order)
			r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(raw)), int64(len(raw))
			r.Header.Set("Content-Length", strconv.Itoa(len(raw)))
		}
		then.ServeHTTP(rw, r)
	})
}

// liar is a service that changes what the real one says about a build.
func liar(t *testing.T, w *world, build string, lie func(map[string]any), file []byte) http.Handler {
	t.Helper()
	to, err := url.Parse(w.front.build)
	if err != nil {
		t.Fatal(err)
	}
	proxy := &httputil.ReverseProxy{
		Rewrite:   func(r *httputil.ProxyRequest) { r.SetURL(to) },
		Transport: w.client.Transport,
		ModifyResponse: func(resp *http.Response) error {
			if resp.Request.URL.Path != "/v1/builds/"+build {
				return nil
			}
			raw, err := io.ReadAll(resp.Body)
			if err != nil {
				return err
			}
			resp.Body.Close()
			var v map[string]any
			if err := json.Unmarshal(raw, &v); err != nil {
				return err
			}
			lie(v)
			if raw, err = json.Marshal(v); err != nil {
				return err
			}
			resp.Body, resp.ContentLength = io.NopCloser(bytes.NewReader(raw)), int64(len(raw))
			resp.Header.Set("Content-Length", strconv.Itoa(len(raw)))
			return nil
		},
	}
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if file != nil && strings.HasSuffix(r.URL.Path, "/artifacts/App.ipa") {
			_, _ = rw.Write(file)
			return
		}
		proxy.ServeHTTP(rw, r)
	})
}
