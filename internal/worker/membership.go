package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net"
	"time"

	meshconfig "github.com/AbhinavSingh95/mica-mesh/internal/config"
	"github.com/AbhinavSingh95/mica-mesh/internal/protocol"
	meshv1 "github.com/AbhinavSingh95/mica-mesh/protocol/mesh/v1"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/backoff"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

// MembershipStatus reports confirmed registration independently of runtime
// readiness. Problem gives the cause and next step of the last failed attempt;
// it is empty after a successful registration.
type MembershipStatus struct {
	ControllerAddress string
	Registered        bool
	Problem           string
}

type membershipTiming struct {
	// wait returns early when wake receives. A nil wake never receives.
	wait   func(ctx context.Context, d time.Duration, wake <-chan struct{}) error
	jitter func(time.Duration) time.Duration
}

// RunMembership independently registers and heartbeats this process. It owns one
// reusable controller connection, closes it on address change/shutdown, and keeps
// retrying until ctx is canceled. Controller failure never changes runtime ownership.
// observe may be nil. It runs synchronously on transitions and must return
// promptly without network work or waiting for UI input. A receive on reconnect
// ends the current retry delay; reconnect may be nil. Cleanup failures are
// returned on exit; retryable membership failures do not end runtime supervision.
func RunMembership(ctx context.Context, svc *Service, endpoint string, resolve func(context.Context) (string, error), observe func(MembershipStatus), reconnect <-chan struct{}) error {
	return runMembership(ctx, svc, endpoint, resolve, observe, reconnect, membershipTiming{wait: waitOrWake, jitter: func(d time.Duration) time.Duration { return membershipJitter(d, rand.Int64N) }})
}
func runMembership(ctx context.Context, svc *Service, endpoint string, resolve func(context.Context) (string, error), observe func(MembershipStatus), reconnect <-chan struct{}, timing membershipTiming) (result error) {
	snapshot := MembershipStatus{}
	publish := func(target string, registered bool, problem string) {
		next := MembershipStatus{ControllerAddress: snapshot.ControllerAddress, Registered: registered, Problem: problem}
		if target != "" {
			next.ControllerAddress = target
		}
		if next != snapshot {
			snapshot = next
			if observe != nil {
				observe(snapshot)
			}
		}
	}
	defer func() { publish("", false, "") }()
	var cleanupErr error
	// The adapter verifies its version during Start, independently of membership.
	// Refresh only changed metadata through idempotent registration, preserving
	// this process identity and any controller-owned reservation.
	runtimeVersion := func() string {
		version := svc.rt.Capabilities().RuntimeVersion
		if version == "" {
			return "unknown"
		}
		return version
	}
	var conn *grpc.ClientConn
	var address string
	defer func() {
		if snapshot.Registered {
			svc.leaveController(ctx, conn, endpoint)
		}
		if conn != nil {
			cleanupErr = errors.Join(cleanupErr, conn.Close())
		}
		result = errors.Join(result, cleanupErr)
	}()
	delay := time.Second
	for ctx.Err() == nil {
		// Leave route validation time after the resolver's full three-second browse.
		lookup, cancel := context.WithTimeout(ctx, 4*time.Second)
		target, err := resolve(lookup)
		cancel()
		publish(target, false, snapshot.Problem)
		if err == nil {
			if host, _, splitErr := net.SplitHostPort(target); splitErr != nil || host == "" {
				err = fmt.Errorf("controller resolver returned invalid address %q", target)
			}
		}
		if err == nil && (conn == nil || target != address) {
			if conn != nil {
				cleanupErr = errors.Join(cleanupErr, conn.Close())
				conn = nil
			}
			// Membership owns the 1–10 second retry schedule. Bound transport
			// backoff and stalled handshakes so gRPC's default 120-second/20-second
			// waits cannot hide a reachable Controller behind that schedule.
			transportBackoff := backoff.DefaultConfig
			transportBackoff.MaxDelay = time.Second
			conn, err = grpc.NewClient("passthrough:///"+target,
				grpc.WithNoProxy(), // Mesh peers connect directly; proxy settings are for downloads.
				grpc.WithTransportCredentials(insecure.NewCredentials()),
				grpc.WithConnectParams(grpc.ConnectParams{Backoff: transportBackoff, MinConnectTimeout: 2 * time.Second}),
				grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(64*1024), grpc.MaxCallSendMsgSize(64*1024)))
			if err == nil {
				address = target
			}
		}
		if err == nil {
			client := meshv1.NewControllerServiceClient(conn)
			for ctx.Err() == nil {
				rpc, cancel := context.WithTimeout(ctx, 2*time.Second)
				version := runtimeVersion()
				// Idempotent registration may wait for the retained connection,
				// but only within this RPC's existing two-second deadline.
				response, registerErr := client.RegisterWorker(rpc, svc.registration(endpoint, protocol.Major, version), grpc.WaitForReady(true))
				cancel()
				if registerErr != nil {
					err = registerErr
					break
				}
				if response == nil || uuid.Validate(response.ControllerId) != nil || response.HeartbeatIntervalSeconds != 2 || response.MembershipExpirySeconds != 10 {
					publish("", false, snapshot.Problem)
					err = fmt.Errorf("controller returned incompatible identity or membership settings")
					break
				}
				if !snapshot.Registered {
					slog.Info("joined Controller", "worker_id", svc.id, "controller", target, "controller_id", response.ControllerId, "endpoint", endpoint)
				}
				publish(target, true, "")
				delay = time.Second
				for ctx.Err() == nil {
					// The end of a request also sends a heartbeat, so the
					// Controller can confirm the free slot at once.
					if timing.wait(ctx, 2*time.Second, svc.idle) != nil {
						return nil
					}
					if runtimeVersion() != version {
						err = nil
						break
					}
					rpc, cancel := context.WithTimeout(ctx, 2*time.Second)
					_, err = client.Heartbeat(rpc, &meshv1.HeartbeatRequest{WorkerId: svc.id, Report: svc.Report()})
					cancel()
					if err != nil {
						break
					}
				}
				if status.Code(err) == codes.NotFound {
					publish("", false, snapshot.Problem)
					continue
				}
				if err != nil {
					break
				}
			}
		}
		if ctx.Err() != nil {
			return nil
		}
		publish("", false, membershipProblem(target, svc.cfg.Model.ID, err))
		slog.Warn("worker membership retry", "worker_id", svc.id, "controller", target, "error", err, "retry_limit", delay)
		if timing.wait(ctx, timing.jitter(delay), reconnect) != nil {
			return nil
		}
		delay *= 2
		if delay > 10*time.Second {
			delay = 10 * time.Second
		}
	}
	return nil
}

// Shutdown cancels the membership loop first. Give the existing connection
// one bounded attempt to withdraw capacity. Expiry covers a lost notification.
func (s *Service) leaveController(ctx context.Context, conn *grpc.ClientConn, endpoint string) {
	final, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	report := s.Report()
	report.RuntimeState = meshv1.RuntimeState_RUNTIME_STATE_UNHEALTHY
	_, err := meshv1.NewControllerServiceClient(conn).Heartbeat(final, &meshv1.HeartbeatRequest{
		WorkerId: s.id, Report: report, LeavingEndpoint: endpoint,
	})
	if err != nil {
		slog.Debug("Controller did not confirm Agent shutdown", "worker_id", s.id, "code", status.Code(err))
	}
}

func unsupportedModelProblem(modelID string) string {
	name := "this model"
	if model, ok := meshconfig.LookupModel(modelID); ok {
		name = model.Name
	}
	return "This Controller does not support " + name + ". Update the Controller or choose another model."
}

// membershipProblem names a cause and a next step for the operator.
// A transport failure cannot distinguish a stopped Controller from a blocked
// route. Without a target, the resolver owns the explanation.
func membershipProblem(target, modelID string, err error) string {
	if target == "" {
		return ""
	}
	if errors.Is(err, protocol.ErrUnlistedModel) {
		return unsupportedModelProblem(modelID)
	}
	switch status.Code(err) {
	case codes.FailedPrecondition, codes.InvalidArgument:
		return "The Controller rejected this Agent: " + status.Convert(err).Message()
	case codes.Unavailable, codes.DeadlineExceeded:
		problem := "Cannot reach the Controller at " + target + ". Check that it runs at this address."
		// Local Network privacy does not apply to loopback.
		if host, _, splitErr := net.SplitHostPort(target); splitErr == nil && !net.ParseIP(host).IsLoopback() {
			problem += " On macOS, also allow Local Network access for your terminal app in System Settings › Privacy & Security."
		}
		return problem
	}
	return "Cannot join the Controller at " + target + ": " + err.Error()
}

// waitOrWake returns ctx.Err() after d, after a wake, or at cancellation.
func waitOrWake(ctx context.Context, d time.Duration, wake <-chan struct{}) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-wake:
	case <-ctx.Done():
	}
	return ctx.Err()
}

// Randomness is private and controllable so both retry bounds can be verified.
func membershipJitter(delay time.Duration, random func(int64) int64) time.Duration {
	ceiling := delay + delay/2
	if ceiling > 10*time.Second {
		ceiling = 10 * time.Second
	}
	return delay + time.Duration(random(int64(ceiling-delay)+1))
}

func (s *Service) registration(endpoint string, major uint32, version string) *meshv1.RegisterWorkerRequest {
	if version == "" {
		version = "unknown"
	}
	return &meshv1.RegisterWorkerRequest{WorkerId: s.id, Endpoint: endpoint, ProtocolMajor: major, Hardware: s.hardware, RuntimeVersion: version, Model: &meshv1.ModelDescriptor{Id: s.cfg.Model.ID, Sha256: s.cfg.Model.SHA256, ContextTokens: uint32(s.cfg.Model.ContextTokens)}, Capacity: 1, Report: s.Report()}
}
