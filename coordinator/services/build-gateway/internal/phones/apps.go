package phones

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/demos"
)

// An app from a person's own device. The website asks for a permit for this one file, and his browser sends the
// file straight here with it, past the website and gateway-bff: so neither has to carry hundreds of megabytes. The
// permit says all that is to be known (it is signed, and no table has it), and is good for one file only: that file
// becomes the build with the id in it, and the same permit again gives the build that is there.

// permitLife is how long the transfer may wait to begin.
const permitLife = 15 * time.Minute

// Refusals of a file, before it is sent or after.
var (
	ErrWrongFile = &demos.Refusal{Code: "wrong_file", Text: "a phone opens an Android app as an .apk, or an iPhone app for the simulator as a .zip"}
	ErrBundle    = &demos.Refusal{Code: "app_is_bundle", Text: "an .aab is for the Play Store; a phone needs the .apk"}
	ErrNoPermit  = &demos.Refusal{Code: "bad_permit", Text: "this permit is not good, or no longer; choose the file again"}
)

// permit is for one file of one person.
type permit struct {
	Build     string    `json:"b"`
	Workspace string    `json:"w"`
	User      string    `json:"u"`
	Platform  string    `json:"p"`
	Name      string    `json:"n"`
	Bytes     int64     `json:"s"`
	Until     time.Time `json:"t"`
}

// Upload tells a browser how to send its file.
type Upload struct {
	// Path is on the host of the builds.
	Path string `json:"-"`
	URL  string `json:"url"`
	// Permit goes into the header Authorization, as "Bearer <permit>". It is a secret: whoever has it can send
	// this one file for the workspace.
	Permit string    `json:"permit"`
	Until  time.Time `json:"until"`
}

// AppSent is an app that has arrived and fits.
type AppSent struct {
	BuildID  string `json:"build_id"`
	Artifact string `json:"artifact"`
	App      string `json:"app"`
	Platform string `json:"platform"`
}

// Permit is for a file that somebody has chosen. What can be known by its name and size is refused here,
// before he has sent it for minutes.
func (s *Service) Permit(ctx context.Context, workspaceID, user, fileName string, bytes int64) (*Upload, error) {
	platform := ""
	switch strings.ToLower(path.Ext(fileName)) {
	case ".apk":
		platform = builds.PlatformAndroid
	case ".zip":
		platform = builds.PlatformIOS
	case ".ipa":
		return nil, demos.ErrRealIPhone
	case ".aab":
		return nil, ErrBundle
	default:
		return nil, ErrWrongFile
	}
	most, open := s.demos.MostBytes(), s.Platforms(workspaceID)
	switch {
	case len(open) == 0:
		return nil, demos.ErrOff
	case !slices.Contains(open, platform) && platform == builds.PlatformIOS:
		return nil, ErrIPhone
	case !slices.Contains(open, platform):
		return nil, ErrAndroid
	case bytes <= 0:
		return nil, &demos.Refusal{Code: ErrWrongFile.Code, Text: "the file is empty"}
	case bytes > most:
		return nil, &demos.Refusal{Code: demos.ErrTooLarge.Code, Text: fmt.Sprintf("the app is too large: it may have %d MB", most>>20)}
	}
	if err := s.builds.Room(ctx, workspaceID, bytes); err != nil {
		return nil, err
	}
	p := permit{Build: newID(), Workspace: workspaceID, User: user, Platform: platform, Name: builds.ResultName(fileName),
		Bytes: bytes, Until: time.Now().Add(permitLife).UTC().Truncate(time.Second)}
	body, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	text := base64.RawURLEncoding.EncodeToString(body)
	return &Upload{Path: appsPath + p.Build, Permit: text + "." + s.seal(text), Until: p.Until}, nil
}

func (s *Service) seal(text string) string {
	m := hmac.New(sha256.New, s.permits)
	_, _ = m.Write([]byte(text))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// read returns the permit for the build id, if it is one of ours and still good.
func (s *Service) read(token, id string) (*permit, error) {
	text, seal, _ := strings.Cut(token, ".")
	if !hmac.Equal([]byte(seal), []byte(s.seal(text))) {
		return nil, ErrNoPermit
	}
	var p permit
	body, err := base64.RawURLEncoding.DecodeString(text)
	if err == nil {
		err = json.Unmarshal(body, &p)
	}
	if err != nil || p.Build != id || time.Now().After(p.Until) {
		return nil, ErrNoPermit
	}
	return &p, nil
}

// Take stores the file that a permit is for, if a phone can show the app in it.
func (s *Service) Take(ctx context.Context, token, id string, bytes int64, body io.Reader) (*AppSent, error) {
	p, err := s.read(token, id)
	if err != nil {
		return nil, err
	}
	if bytes != p.Bytes {
		return nil, ErrNoPermit // it was given for another file
	}
	app := strings.TrimSuffix(p.Name, path.Ext(p.Name)) // if it is here already
	b, err := s.builds.TakeApp(ctx, builds.Sent{
		ID: p.Build, WorkspaceID: p.Workspace, UserID: p.User, Platform: p.Platform, Name: p.Name,
		Size: p.Bytes, Limit: s.demos.MostBytes(), Body: body,
		Look: func(ctx context.Context, f io.ReadSeeker, size int64) (err error) {
			app, err = s.demos.Look(ctx, p.Platform, f, size)
			return err
		},
	})
	if err != nil {
		return nil, err
	}
	return &AppSent{BuildID: b.ID, Artifact: p.Name, App: app, Platform: b.Platform}, nil
}
