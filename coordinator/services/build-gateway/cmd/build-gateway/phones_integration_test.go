//go:build integration

package main

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// Whole phones are there only when somebody has named them: an image that comes before its setting changes no phone.
func TestPhones_WholeOnlyByName(t *testing.T) {
	for value, says := range map[string]string{"": `"whole_phones":null`, "off": `"whole_phones":null`, "android": `"whole_phones":["android"]`} {
		p := startPods(t, 1, "BUILD_GATEWAY_PHONES_WHOLE="+value)[0]
		if err := p.stop(); err != nil {
			t.Errorf("%q: it ends with %v", value, err)
		}
		if !strings.Contains(p.log.String(), says) {
			t.Errorf("%q: it does not say %s:\n%s", value, says, p.log)
		}
	}
}

// It starts with a key that does not open what was saved last: builds and demos go on, and nothing is saved with that key.
func TestPhones_AKeyThatDoesNotFit(t *testing.T) {
	start := func(what, says string, also ...string) {
		t.Helper()
		p := startPods(t, 1, append(also, "BUILD_GATEWAY_SECRETS_KEY="+strings.Repeat("s", 32), "BUILD_GATEWAY_DEMO_DEVICE_URL=wss://build.example.org")...)[0]
		if err := p.stop(); err != nil {
			t.Errorf("%s: it ends with %v", what, err)
		}
		// Its last word on it counts.
		if _, last, _ := strings.Cut(p.log.String(), `"phones in the browser that stay"`); !strings.Contains(strings.SplitN(last, "\n", 2)[0], says) {
			t.Errorf("%s: it does not say %s:\n%s", what, says, p.log)
		}
	}
	key := "BUILD_GATEWAY_PHONES_KEY=" + strings.Repeat("k", 32)
	start("no key", `"data":false`)
	start("the end of a line and nothing else", `"data":false`, "BUILD_GATEWAY_PHONES_KEY=\n")
	start("nothing was ever saved", `"data":true`, key)

	db, err := pgx.Connect(context.Background(), os.Getenv("BUILD_GATEWAY_TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	do := func(sql string) {
		t.Helper()
		if _, err := db.Exec(context.Background(), sql); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		do(`DELETE FROM build_gateway_phones WHERE id = 'of another key'; DELETE FROM build_gateway_phone_files WHERE phone_id = 'of another key'`)
		_ = db.Close(context.Background())
	})
	do(`
INSERT INTO build_gateway_phones (id, workspace_id, name, app, platform, build_id, link_id, stays, version, versions, data_key)
VALUES ('of another key', 'w', 'n', 'a', 'android', 'b', 'l', true, 1, 1, sha512('something else'));
INSERT INTO build_gateway_phone_files (place, phone_id, workspace_id, bytes, version, recipe, platform_version, size, sha256, saved_at)
VALUES ('phones/x', 'of another key', 'w', 1, 1, 'android-1', '34', 1, '', now())`)
	start("another key", `"data":false`, key)
	start("nothing is kept, with that key", `"data":false`, key, "BUILD_GATEWAY_PHONES_DATA=off")
}
