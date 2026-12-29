// Package keys reads the API keys that the operator gives out from the settings. build-gateway and
// program-gateway have the same ones.
package keys

import (
	"log/slog"
	"os"
	"strings"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
)

// shortest is how many characters a key should have at least.
const shortest = 24

// Validator wires the API-key validator. Production substitutes a
// billing-svc Connect-Go client; until then, an env-driven static
// validator gives us working keys for smoke tests + the dog-food.
//
// Two env shapes are honoured, both populating the same static map:
//
//   - BUILD_GATEWAY_STATIC_API_KEY (+ _WORKSPACE / _USER / _PLAN) — the
//     original single-key form. Unchanged; existing deployments keep working.
//   - BUILD_GATEWAY_STATIC_API_KEYS — additional keys so a dedicated internal
//     customer (e.g. iogrid's own iOS-build dog-food, #806) can coexist with
//     the first key without evicting it. One key per line (or ';'-separated);
//     each line is `key=workspace_id:user_id:plan` (user_id/plan optional,
//     default to the same fallbacks as the singular form). This is the
//     operator-provisioning seam until billing-svc CreateApiKey is wired into
//     the validator — it lets us mint a distinct workspace-scoped key without
//     a code change per customer.
func Validator(logger *slog.Logger) auth.Validator {
	static := auth.NewStaticValidator()
	registered := 0
	// add takes the key's owner as its name, so all keys of one user count as one, also after
	// a key was replaced.
	add := func(key string, id auth.Identity) {
		id.KeyName, id.Given = "settings:"+id.WorkspaceID+"/"+id.UserID, true
		static.Add(key, id)
		registered++
		if err := credit.Workspace(id.WorkspaceID); err != nil {
			logger.Error("the orders of an api key will all be refused: its workspace cannot have credit",
				slog.String("workspace_id", id.WorkspaceID), slog.String("error", err.Error()))
		}
	}
	checkLength := func(key, workspace string) {
		// Not refused: a customer has it already.
		if len(key) < shortest {
			logger.Warn("an api key is so short that it can be guessed; give out another one",
				slog.String("workspace_id", workspace), slog.Int("shortest", shortest))
		}
	}

	if key := os.Getenv("BUILD_GATEWAY_STATIC_API_KEY"); key != "" {
		ws := os.Getenv("BUILD_GATEWAY_STATIC_WORKSPACE")
		if ws == "" {
			ws = "default-workspace"
		}
		plan := os.Getenv("BUILD_GATEWAY_STATIC_PLAN")
		if plan == "" {
			plan = "free"
		}
		userID := os.Getenv("BUILD_GATEWAY_STATIC_USER")
		checkLength(key, ws)
		add(key, auth.Identity{
			WorkspaceID: ws,
			UserID:      userID,
			Plan:        plan,
		})
		logger.Info("static api key registered",
			slog.String("workspace_id", ws),
			slog.String("user_id", userID),
			slog.String("plan", plan),
		)
	}

	// Additional keys (multi-customer): one `key=workspace:user:plan` per line
	// or ';'-separated entry. The key value is NEVER logged — only the
	// workspace/user/plan it binds to.
	if extra := os.Getenv("BUILD_GATEWAY_STATIC_API_KEYS"); strings.TrimSpace(extra) != "" {
		for _, entry := range strings.FieldsFunc(extra, func(r rune) bool { return r == '\n' || r == ';' }) {
			entry = strings.TrimSpace(entry)
			if entry == "" {
				continue
			}
			eq := strings.IndexByte(entry, '=')
			if eq <= 0 {
				logger.Warn("BUILD_GATEWAY_STATIC_API_KEYS entry missing '=' (key=workspace:user:plan); skipped")
				continue
			}
			key := strings.TrimSpace(entry[:eq])
			spec := strings.TrimSpace(entry[eq+1:])
			parts := strings.SplitN(spec, ":", 3)
			ws := strings.TrimSpace(parts[0])
			if ws == "" {
				ws = "default-workspace"
			}
			userID := ""
			if len(parts) > 1 {
				userID = strings.TrimSpace(parts[1])
			}
			plan := "free"
			if len(parts) > 2 && strings.TrimSpace(parts[2]) != "" {
				plan = strings.TrimSpace(parts[2])
			}
			checkLength(key, ws)
			add(key, auth.Identity{WorkspaceID: ws, UserID: userID, Plan: plan})
			logger.Info("static api key registered (multi)",
				slog.String("workspace_id", ws),
				slog.String("user_id", userID),
				slog.String("plan", plan),
			)
		}
	}

	if registered == 0 {
		logger.Warn("no static api key configured; every customer request will 401 until billing-svc wiring lands")
	}
	return auth.NewCachingValidator(static, 0)
}
