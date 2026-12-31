package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strings"

	"connectrpc.com/connect"
	"github.com/go-chi/chi/v5"
	"google.golang.org/protobuf/proto"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	workloadsv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1"
	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1/workloadsv1connect"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

var assignedRe = regexp.MustCompile(`^/v1/providers/([^/]+)/assigned-workloads(/|$)`)

// MountGuarded is Mount with access control in front; main uses only this one.
//
//   - A daemon's calls (the assigned-workloads poll with the reports and files
//     of its builds, and the Dispatch stream) need that provider's credential,
//     and reach only what is assigned to that provider. One that its owner has
//     removed may poll, and hears that it has nothing any more.
//   - Everything else is for coordinator services and needs the service token.
//     That includes every route added later.
//   - Only build-gateway, which proves itself with the dispatch token, may
//     submit a build or a workload that belongs to one (see onlyBuildGateway).
func MountGuarded(deps Deps, serviceToken, dispatchToken string, keys providerauth.KeyFunc) func(chi.Router) {
	deps.keys = keys
	guard := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			own := assignedRe.FindStringSubmatch(r.URL.Path)
			switch {
			case r.URL.RawPath != "":
				// chi routes on RawPath, the rules below read Path.
				svcauth.Error(w, http.StatusBadRequest, "invalid_argument", "bad path")
				return
			case own != nil || r.URL.Path == workloadsv1connect.WorkloadDispatchServiceDispatchProcedure:
				removed, keys := false, keys
				if own != nil && r.Method == http.MethodGet && strings.TrimSuffix(r.URL.Path, "/") == "/v1/providers/"+own[1]+"/assigned-workloads" {
					keys = alsoRemoved(keys, &removed)
				}
				id, ok := providerauth.Authenticate(w, r, keys)
				if !ok {
					return
				}
				if own != nil && own[1] != id {
					svcauth.Error(w, http.StatusForbidden, "permission_denied", "not your provider")
					return
				}
				if removed {
					lastAnswer(deps, w, r, id)
					return
				}
				r = r.WithContext(providerauth.WithProvider(r.Context(), id))
			case !svcauth.Allowed(r, serviceToken):
				svcauth.Refuse(w, serviceToken)
				return
			case r.URL.Path == workloadsv1connect.WorkloadSubmissionServiceSubmitWorkloadProcedure:
				builds := svcauth.Equal(r.Header.Get("X-Iogrid-Dispatch-Token"), dispatchToken)
				if builds {
					deps.Callers.Count(r, workload.BuildGateway)
				}
				r = r.WithContext(context.WithValue(r.Context(), fromBuildGateway{}, builds))
			}
			next.ServeHTTP(w, r)
		})
	}
	return func(r chi.Router) {
		r.Group(func(r chi.Router) {
			r.Use(guard)
			Mount(deps)(r)
		})
	}
}

// alsoRemoved are the keys for the poll of a Mac, which one that its owner has removed may still
// do: see lastAnswer.
func alsoRemoved(keys providerauth.KeyFunc, removed *bool) providerauth.KeyFunc {
	return func(ctx context.Context, id string) ([]byte, error) {
		key, err := keys(ctx, id)
		var e *providerauth.RemovedError
		if *removed = errors.As(err, &e); *removed {
			return e.Key, nil
		}
		return key, err
	}
}

// fromBuildGateway is the context key under which MountGuarded says whether a
// submission comes from build-gateway.
type fromBuildGateway struct{}

// onlyBuildGateway is an interceptor for WorkloadSubmissionService. A build for iOS or
// Android, and a customer's program, has one door, build-gateway: the limits and the bill are there. And what a
// provider reports for a workload is passed on to the build named in its
// "build_id" label: whoever could submit a workload with that label could end
// somebody else's build. Both are refused from everybody else. It does nothing
// for a request that did not come through MountGuarded.
var onlyBuildGateway = connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		in, ok := req.Any().(*workloadsv1.SubmitWorkloadRequest)
		if allowed, guarded := ctx.Value(fromBuildGateway{}).(bool); ok && guarded && !allowed {
			w := in.GetWorkload()
			if w.GetType() == commonv1.WorkloadType_WORKLOAD_TYPE_IOS_BUILD || w.GetIosBuild() != nil {
				return nil, connect.NewError(connect.CodePermissionDenied,
					errors.New("iOS builds enter only through build-gateway, which must send X-Iogrid-Dispatch-Token"))
			}
			if w.GetType() == commonv1.WorkloadType_WORKLOAD_TYPE_ANDROID_BUILD || w.GetAndroidBuild() != nil {
				return nil, connect.NewError(connect.CodePermissionDenied,
					errors.New("builds for Android enter only through build-gateway, which must send X-Iogrid-Dispatch-Token"))
			}
			if w.GetType() == commonv1.WorkloadType_WORKLOAD_TYPE_PROGRAM || w.GetProgram() != nil {
				return nil, connect.NewError(connect.CodePermissionDenied,
					errors.New("programs enter only through build-gateway, which must send X-Iogrid-Dispatch-Token"))
			}
			if _, labelled := w.GetLabels()["build_id"]; labelled {
				return nil, connect.NewError(connect.CodePermissionDenied,
					errors.New("the label build_id is for build-gateway only, which must send X-Iogrid-Dispatch-Token"))
			}
		}
		return next(ctx, req)
	}
})

// ownFrames is an interceptor for the Dispatch stream. A daemon names the
// provider, the workload and the attempt in every frame it sends; this holds
// each of them against the provider the stream was opened with, because a
// "succeeded" for a build is recorded as the provider's share. It does nothing
// for a stream that did not come through MountGuarded.
type ownFrames struct {
	store store.Store
	log   *slog.Logger
}

func (ownFrames) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc { return next }

func (ownFrames) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

func (o ownFrames) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return func(ctx context.Context, conn connect.StreamingHandlerConn) error {
		if id, ok := providerauth.Provider(ctx); ok {
			conn = &ownedConn{StreamingHandlerConn: conn, ctx: ctx, provider: id, ownFrames: o, attempts: map[string]string{}}
		}
		return next(ctx, conn)
	}
}

type ownedConn struct {
	connect.StreamingHandlerConn
	ownFrames
	ctx      context.Context
	provider string
	// attempts are the provider's own attempts seen so far, with their
	// workload; tunnel frames come far too often for a lookup each.
	attempts map[string]string
}

// Receive returns the next frame the provider may send. A frame about somebody
// else's attempt is dropped, not answered with an error: an honest daemon can
// still talk about an attempt this service no longer knows.
func (c *ownedConn) Receive(msg any) error {
	for {
		if err := c.StreamingHandlerConn.Receive(msg); err != nil {
			return err
		}
		f, ok := msg.(*workloadsv1.DispatchFrame)
		if !ok {
			return nil
		}
		if h := f.GetDaemonHello(); h != nil && h.GetProviderId().GetValue() != c.provider {
			return connect.NewError(connect.CodePermissionDenied, errors.New("not your provider"))
		}
		if c.owns(f) {
			return nil
		}
		if c.log != nil {
			c.log.Warn("dispatch stream: dropped a frame, its attempt is not assigned to this provider",
				slog.String("provider_id", c.provider))
		}
		proto.Reset(f)
	}
}

func (c *ownedConn) owns(f *workloadsv1.DispatchFrame) bool {
	var attempt string
	switch {
	case f.GetUpdate() != nil:
		attempt = f.GetUpdate().GetAttemptId().GetValue()
	case f.GetTunnelData() != nil:
		attempt = f.GetTunnelData().GetAttemptId().GetValue()
	case f.GetTunnelClose() != nil:
		attempt = f.GetTunnelClose().GetAttemptId().GetValue()
	default:
		return true // hello, ping, drain: about the stream itself
	}
	workload, known := c.attempts[attempt]
	if !known {
		a, err := c.store.GetAssignment(c.ctx, attempt)
		if err != nil || a == nil || a.ProviderID != c.provider {
			return false
		}
		workload = a.WorkloadID
		c.attempts[attempt] = workload
	}
	named := f.GetUpdate().GetWorkloadId().GetValue()
	return named == "" || named == workload
}
