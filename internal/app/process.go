package app

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync"

	"github.com/AbhinavSingh95/mica-mesh/internal/controller"
	"github.com/AbhinavSingh95/mica-mesh/internal/hardware"
	"github.com/AbhinavSingh95/mica-mesh/internal/remote"
	"github.com/AbhinavSingh95/mica-mesh/internal/worker"
	meshv1 "github.com/AbhinavSingh95/mica-mesh/protocol/mesh/v1"
	"google.golang.org/grpc"
)

// NetworkMode selects the listeners and trust policy for one process.
type NetworkMode int

const (
	LAN NetworkMode = iota
	Local
	Remote
	PrivateLAN // Controller only. Invited Agents use the Remote session transport.
)

// OwnerPause is separate from automatic power and activity rules.
const OwnerPause = "Paused by owner"

// Options controls network policy. ResolveController runs inside the membership
// owner's four-second lookup context. It must return promptly on cancellation;
// a guided resolver publishes choices and returns instead of waiting for input.
// Local bypasses this override and all LAN discovery effects.
type Options struct {
	Paused            func() bool // Optional owner pause. Active requests keep their slot.
	PairListen        string      // Private LAN enrolment listener on one selected interface.
	SessionListen     string      // Remote Controller mutual TLS listener.
	RemoteDir         string      // Private directory for this role’s credentials.
	Network           NetworkMode
	ResolveController func(context.Context, string) (string, error)
}

// AgentStatus is a copied local snapshot. Runtime and membership are independent.
type AgentStatus struct {
	WorkerID, Hostname, Endpoint string
	ContextTokens                int
	StartPressure                hardware.Pressure
	Report                       *meshv1.WorkerReport
	Requests                     worker.RequestSummary
	Membership                   worker.MembershipStatus
}

// Process owns the services started by Start. Close or parent cancellation stops
// admission/transports, joins every owner and reaps the runtime before completion.
// Identity and service pointers are immutable once Start returns.
type Process struct {
	cancel                      context.CancelFunc
	done                        chan struct{}
	err                         error // Written once before done closes; readers first wait for done.
	pairing                     *remote.Authority
	controllerAddress           string
	advertisedControllerAddress string
	advertiseErr                error // Why Agents cannot discover this Controller; nil when advertised.
	apiBaseURL                  string
	worker                      *worker.Service
	controller                  *controller.Service
	workerID                    string
	contextTokens               int
	startPressure               hardware.Pressure
	hostname                    string
	reconnect                   chan struct{} // Holds one request to end the Agent's retry delay.
	mu                          sync.Mutex
	endpoint                    string
	membership                  worker.MembershipStatus
}

// Pairing is available only to a private LAN Controller owner.
func (p *Process) Pairing() *remote.Authority { return p.pairing }

// ControllerRequests reports session totals for a running Controller.
func (p *Process) ControllerRequests() controller.RequestCounts { return p.controller.Requests() }

// ControllerAddress is the endpoint for this process's own client.
func (p *Process) ControllerAddress() string { return p.controllerAddress }

// APIBaseURL is the OpenAI-compatible base URL on this Mac. It is empty when
// the process has no Controller.
func (p *Process) APIBaseURL() string { return p.apiBaseURL }

// AdvertisedControllerAddress is the endpoint an Agent can dial. It remains
// available when Bonjour fails and is empty for an Agent-only process.
func (p *Process) AdvertisedControllerAddress() string { return p.advertisedControllerAddress }

// AdvertiseError reports why LAN discovery could not advertise this Controller.
// Agents can still join by address. It is nil when advertised or not in LAN mode.
func (p *Process) AdvertiseError() error { return p.advertiseErr }

// AgentStatus returns false when this process has no Agent. No network work or
// worker lock is held while the membership snapshot is protected.
func (p *Process) AgentStatus() (AgentStatus, bool) {
	if p.worker == nil {
		return AgentStatus{}, false
	}
	p.mu.Lock()
	s := AgentStatus{
		ContextTokens: p.contextTokens, StartPressure: p.startPressure,
		WorkerID: p.workerID, Hostname: p.hostname, Endpoint: p.endpoint, Membership: p.membership,
	}
	p.mu.Unlock()
	s.Report, s.Requests = p.worker.LocalReport()
	return s, true
}
func (p *Process) observeMembership(s worker.MembershipStatus) {
	p.mu.Lock()
	p.membership = s
	p.mu.Unlock()
}
func (p *Process) setEndpoint(endpoint string) { p.mu.Lock(); p.endpoint = endpoint; p.mu.Unlock() }

// Reconnect asks an Agent that is not joined to try again now, for example
// after the operator selects a Controller. It never blocks.
func (p *Process) Reconnect() {
	select {
	case p.reconnect <- struct{}{}:
	default:
	}
}

// Wait joins completion. Concurrent Wait and Close callers see the same result.
func (p *Process) Wait() error { <-p.done; return p.err }

// Close is idempotent. It requests shutdown and joins all owned work.
func (p *Process) Close() error { p.cancel(); return p.Wait() }

func (p *Process) finish(ctx context.Context, results <-chan error, owners int, servers []*grpc.Server, listeners []net.Listener, stopAdvertisement func(), stopAPI func() error) {
	var result error
	select {
	case <-ctx.Done():
	case failure := <-results:
		owners--
		if ctx.Err() == nil {
			if failure == nil {
				failure = errors.New("mesh owner stopped unexpectedly")
			}
			result = failure
		} else {
			result = failure
		}
	}
	p.cancel()
	if stopAPI != nil {
		result = errors.Join(result, stopAPI())
	}
	// Stop transports before joining owners to unblock handlers and flow control.
	// Owned listeners retain their first close result, including a close by gRPC.
	result = errors.Join(result, closeListeners(listeners...))
	for _, server := range servers {
		server.Stop()
	}
	for owners > 0 {
		failure := <-results
		owners--
		result = errors.Join(result, failure)
	}
	if stopAdvertisement != nil {
		stopAdvertisement()
	}
	if p.controller != nil {
		result = errors.Join(result, p.controller.Close())
	}
	p.err = result
	close(p.done)
}
func closeListeners(listeners ...net.Listener) error {
	var result error
	for _, listener := range listeners {
		if listener != nil {
			if err := listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
				result = errors.Join(result, err)
			}
		}
	}
	return result
}

// serve suppresses expected transport shutdown only at the server boundary.
// Runtime and membership cleanup errors must reach the process unchanged.
func serve(ctx context.Context, server interface{ Serve(net.Listener) error }, listener net.Listener) error {
	err := server.Serve(listener)
	if ctx.Err() != nil && (errors.Is(err, grpc.ErrServerStopped) || errors.Is(err, http.ErrServerClosed) || errors.Is(err, net.ErrClosed)) {
		return nil
	}
	return err
}

// ownedListener shares one Close operation and result between gRPC and the
// process coordinator. gRPC discards Close errors, including after fatal Accept;
// retaining the first result lets the coordinator report that cleanup failure.
type ownedListener struct {
	net.Listener
	closeOnce sync.Once
	closeErr  error
}

func (l *ownedListener) Close() error {
	l.closeOnce.Do(func() { l.closeErr = l.Listener.Close() })
	return l.closeErr
}
