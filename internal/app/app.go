// Package app composes foreground mesh services and owns their resources.
package app

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/AbhinavSingh95/mica-mesh/internal/chatapi"
	"github.com/AbhinavSingh95/mica-mesh/internal/client"
	"github.com/AbhinavSingh95/mica-mesh/internal/config"
	"github.com/AbhinavSingh95/mica-mesh/internal/controller"
	"github.com/AbhinavSingh95/mica-mesh/internal/discovery"
	"github.com/AbhinavSingh95/mica-mesh/internal/hardware"
	"github.com/AbhinavSingh95/mica-mesh/internal/protocol"
	"github.com/AbhinavSingh95/mica-mesh/internal/remote"
	"github.com/AbhinavSingh95/mica-mesh/internal/runtime"
	"github.com/AbhinavSingh95/mica-mesh/internal/runtime/llamacpp"
	"github.com/AbhinavSingh95/mica-mesh/internal/worker"
	meshv1 "github.com/AbhinavSingh95/mica-mesh/protocol/mesh/v1"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
)

// Run binds configured listeners and owns services, connections and runtime until
// shutdown completes. Combined mode registers over its local controller's RPCs.
func Run(ctx context.Context, cfg config.Config, roles config.Role) error {
	p, err := Start(ctx, cfg, roles, Options{Network: LAN})
	if err != nil {
		return err
	}
	return p.Wait()
}

// Start establishes listener ownership. Runtime readiness is asynchronous.
func Start(ctx context.Context, cfg config.Config, roles config.Role, options Options) (*Process, error) {
	if roles == 0 || roles&^(config.RoleController|config.RoleWorker) != 0 {
		return nil, errors.New("invalid process roles")
	}
	var err error
	switch options.Network {
	case LAN:
		err = config.Validate(cfg, roles)
	case Remote:
		host, _, splitErr := net.SplitHostPort(cfg.ControllerListen)
		if (roles != config.RoleWorker && roles != config.RoleController) || options.RemoteDir == "" || (roles == config.RoleController && (splitErr != nil || !net.ParseIP(host).IsLoopback())) {
			return nil, errors.New("remote Controller needs a credential directory and a loopback --controller-listen address")
		}
		err = config.Validate(cfg, roles)
	case PrivateLAN:
		host, _, _ := net.SplitHostPort(options.PairListen)
		ip := net.ParseIP(host)
		if roles != config.RoleController || options.RemoteDir == "" || ip.To4() == nil || !(ip.IsPrivate() || ip.IsLoopback()) || options.SessionListen != "" {
			return nil, errors.New("choose a private IPv4 interface and a Controller directory for private LAN")
		}
		err = config.ValidateLocal(cfg, roles)
	case Local:
		err = config.ValidateLocal(cfg, roles)
	default:
		return nil, errors.New("invalid network mode")
	}
	if err != nil {
		return nil, err
	}
	var cl, wl, hl net.Listener
	if roles&config.RoleController != 0 {
		cl, err = net.Listen("tcp4", cfg.ControllerListen)
		if err != nil {
			return nil, fmt.Errorf("listen Controller: %w; choose another --controller-listen port", err)
		}
		hl, err = net.Listen("tcp4", cfg.HTTPListen)
		if err != nil {
			return nil, errors.Join(fmt.Errorf("listen application API: %w; choose another --http-listen port", err), closeListeners(cl))
		}
	}
	if roles&config.RoleWorker != 0 && options.Network != Remote {
		wl, err = net.Listen("tcp4", cfg.WorkerListen)
		if err != nil {
			return nil, errors.Join(fmt.Errorf("listen Agent: %w; choose another --worker-listen port", err), closeListeners(cl, hl))
		}
	}
	return startWithDiscovery(ctx, cfg, roles, llamacpp.New(), cl, wl, hl, options, discoveryEffects{discovery.Resolve, discovery.Advertise, discovery.LocalIPv4})
}

// discoveryEffects is the private boundary for multicast and interface I/O.
type discoveryEffects struct {
	resolve   func(context.Context, string) (string, error)
	advertise func(context.Context, discovery.ControllerInfo) (func(), error)
	localIPv4 func(string, net.IP) (string, error)
}

// run takes ownership of supplied active-role listeners and the runtime.
func run(ctx context.Context, cfg config.Config, roles config.Role, rt runtime.Runtime, cl, wl net.Listener) error {
	return runWithDiscovery(ctx, cfg, roles, rt, cl, wl, discoveryEffects{discovery.Resolve, discovery.Advertise, discovery.LocalIPv4})
}
func runWithDiscovery(ctx context.Context, cfg config.Config, roles config.Role, rt runtime.Runtime, cl, wl net.Listener, discover discoveryEffects) error {
	p, err := startWithDiscovery(ctx, cfg, roles, rt, cl, wl, nil, Options{Network: LAN}, discover)
	if err != nil {
		return err
	}
	return p.Wait()
}

// startWithDiscovery takes ownership even when synchronous preparation fails.
// A nil hl starts the Controller without the application API.
func startWithDiscovery(ctx context.Context, cfg config.Config, roles config.Role, rt runtime.Runtime, cl, wl, hl net.Listener, options Options, discover discoveryEffects) (p *Process, err error) {
	if cl != nil {
		cl = &ownedListener{Listener: cl}
	}
	if wl != nil {
		wl = &ownedListener{Listener: wl}
	}
	if hl != nil {
		hl = &ownedListener{Listener: hl}
	}
	var sl, pairing net.Listener
	var usage *remote.Usage
	defer func() {
		if err != nil {
			err = errors.Join(err, closeListeners(cl, wl, hl, sl, pairing))
			if usage != nil {
				err = errors.Join(err, usage.Close())
			}
		}
	}()
	if options.Network == Local || options.Network == PrivateLAN {
		if err := config.ValidateLocal(cfg, roles); err != nil {
			return nil, err
		}
	} else if options.Network == LAN && roles&config.RoleWorker != 0 && cfg.AdvertiseAddress != "" {
		if err := discovery.ValidateLocalIPv4(cfg.AdvertiseAddress, wl.Addr().(*net.TCPAddr).IP, roles&config.RoleController != 0); err != nil {
			return nil, err
		}
	}
	var advertisement discovery.ControllerInfo
	controllerID := ""
	if roles&config.RoleController != 0 {
		controllerID = uuid.NewString()
		if options.Network == LAN {
			address := cl.Addr().(*net.TCPAddr)
			ip, selectErr := discover.localIPv4(cfg.AdvertiseAddress, address.IP)
			hostname, hostErr := os.Hostname()
			if err := errors.Join(selectErr, hostErr); err != nil {
				return nil, err
			}
			advertisement = discovery.ControllerInfo{InstanceID: controllerID, Hostname: hostname, IPv4: ip, Port: address.Port, ProtocolMajor: protocol.Major}
		}
	}
	// The API reaches the Controller through its own gRPC service, so HTTP
	// requests take the same validation, admission and cleanup path as the CLI.
	var apiClient *client.Client
	var owner remote.OwnerKey
	scheme := "http"
	var authority *remote.Authority
	var sessionTLS *tls.Config
	var agentInfo remote.AgentInfo
	if options.Network == Remote && roles == config.RoleWorker {
		agentInfo, sessionTLS, err = remote.AgentIdentity(options.RemoteDir)
		if err != nil {
			return nil, err
		}
	}
	if (options.Network == Remote || options.Network == PrivateLAN) && roles == config.RoleController {
		authority, err = remote.OpenAuthority(options.RemoteDir)
		if err != nil {
			return nil, err
		}
		var serverTLS *tls.Config
		host, _, _ := net.SplitHostPort(cfg.HTTPListen)
		if options.Network == Remote {
			if owner, err = remote.LoadOwnerKey(options.RemoteDir); err != nil {
				return nil, err
			}
			identity := &serverIdentity{dir: options.RemoteDir}
			if _, err = identity.current(time.Now()); err != nil {
				return nil, err
			}
			serverTLS = &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: identity.certificate}
			hl = tls.NewListener(hl, serverTLS)
			scheme = "https"
			usage, err = remote.OpenUsage(options.RemoteDir)
			if err != nil {
				return nil, err
			}
		} else {
			host, _, _ = net.SplitHostPort(options.PairListen)
			cert, err := authority.LANCertificate(net.ParseIP(host))
			if err != nil {
				return nil, err
			}
			raw, listenErr := net.Listen("tcp4", options.PairListen)
			if listenErr != nil {
				return nil, fmt.Errorf("listen for invitations: %w. Choose another interface", listenErr)
			}
			serverTLS = &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}}
			pairing = tls.NewListener(&ownedListener{Listener: raw}, serverTLS)
		}
		sessionTLS = authority.SessionTLS(serverTLS)
		addr := options.SessionListen
		if addr == "" {
			addr = net.JoinHostPort(host, "5443")
		}
		raw, listenErr := net.Listen("tcp4", addr)
		if listenErr != nil {
			if options.Network == PrivateLAN {
				return nil, fmt.Errorf("listen for Agents: %w. Free port 5443 or select a different interface", listenErr)
			}
			return nil, fmt.Errorf("listen Agent sessions: %w. Select another --session-listen port", listenErr)
		}
		sl = &ownedListener{Listener: raw}
	}
	if hl != nil {
		if apiClient, err = client.New(controllerEndpoint(cl.Addr())); err != nil {
			return nil, err
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	p = &Process{cancel: cancel, done: make(chan struct{}), reconnect: make(chan struct{}, 1)}
	results := make(chan error, 6)
	owners := 0
	launch := func(fn func() error) { owners++; go func() { results <- fn() }() }
	var servers []*grpc.Server
	server := func(extra ...grpc.ServerOption) *grpc.Server {
		options := []grpc.ServerOption{protocol.GenerationServerOption(), grpc.MaxRecvMsgSize(protocol.RequestMessageBytes), grpc.MaxSendMsgSize(protocol.StatusMessageBytes)}
		g := grpc.NewServer(append(options, extra...)...)
		servers = append(servers, g)
		return g
	}
	var stopAdvertisement func()
	var stopAPI func() error
	target := cfg.ControllerAddress
	if roles&config.RoleController != 0 {
		var registry *controller.Registry
		switch {
		case authority != nil:
			registry = controller.NewRemoteRegistry(cfg.ModelDescriptor, authority)
		case options.Network == Local:
			registry = controller.NewLocalRegistry(cfg.ModelDescriptor, cfg.AgentModels)
		case cfg.AgentModels:
			registry = controller.NewAgentRegistry()
		default:
			registry = controller.NewRegistry(cfg.ModelDescriptor)
		}
		p.controller = controller.New(controllerID, registry)
		p.controller.Usage = usage
		g := server()
		meshv1.RegisterControllerServiceServer(g, p.controller)
		launch(func() error { return serve(ctx, g, cl) })
		launch(func() error { return p.controller.Run(ctx) })
		p.controllerAddress = controllerEndpoint(cl.Addr())
		p.advertisedControllerAddress = p.controllerAddress
		target = p.controllerAddress
		slog.Info("controller listening", "controller_id", controllerID, "controller_address", cl.Addr().String())
		if sl != nil {
			sessionServer := server(grpc.Creds(credentials.NewTLS(sessionTLS)))
			meshv1.RegisterAgentSessionsServer(sessionServer, &controller.Sessions{Controller: p.controller, Authority: authority})
			launch(func() error { return serve(ctx, sessionServer, sl) })
		}
		if apiClient != nil {
			api := chatapi.NewServer(ctx, apiClient, registry.AgentLink(), registry.Models)
			stopAPI = func() error { return shutdownAPI(api, apiClient) }
			if authority != nil {
				routes := http.NewServeMux()
				routes.Handle(remote.EnrolPath, authority.EnrolHandler(sl.Addr().(*net.TCPAddr).Port))
				if pairing != nil {
					// No application routes or control RPCs on the LAN interface.
					p.pairing = authority
					p.advertisedControllerAddress = pairing.Addr().String()
					join := &http.Server{Handler: routes, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 10 * time.Second, MaxHeaderBytes: 8192}
					launch(func() error { return serve(ctx, join, pairing) })
					stopAPI = func() error { return errors.Join(stopHTTP(join), shutdownAPI(api, apiClient)) }
				} else {
					routes.Handle("/", chatapi.RequireKey(api.Handler, owner, options.RemoteDir))
					api.Handler = routes
				}
			}
			launch(func() error { return serve(ctx, api, hl) })
			p.apiBaseURL = scheme + "://" + controllerEndpoint(hl.Addr()) + "/v1"
			if options.Network == Remote {
				slog.Info("remote listeners ready", "https", hl.Addr().String(), "agent_sessions", sl.Addr().String(), "path", chatapi.Path)
			} else {
				slog.Info("application API listening", "base_url", p.apiBaseURL, "path", chatapi.Path)
			}
		}
		if options.Network == LAN {
			p.advertisedControllerAddress = net.JoinHostPort(advertisement.IPv4, fmt.Sprint(advertisement.Port))
			stopAdvertisement, p.advertiseErr = discover.advertise(ctx, advertisement)
			if p.advertiseErr != nil {
				slog.Warn("controller discovery unavailable; use --controller-address", "controller_address", p.advertisedControllerAddress, "error", p.advertiseErr)
			}
		}
	}
	if roles&config.RoleWorker != 0 {
		p.startPressure = hardware.CurrentPressure()
		model := cfg.AgentModel(hardware.ContextBudget(p.startPressure))
		rc := runtime.Config{BinaryPath: cfg.RuntimeBinary, ModelPath: cfg.ModelPath, Port: cfg.RuntimePort, Model: model}
		p.contextTokens = rc.Model.ContextTokens
		id := uuid.NewString()
		profile := hardware.Profile(ctx)
		svc := worker.New(id, rc, profile, rt)
		svc.PauseReason = worker.MacServingRule(cfg.MainsOnly, cfg.PauseOnUse)
		if options.Paused != nil {
			rule := svc.PauseReason
			svc.PauseReason = func(ctx context.Context) string {
				if options.Paused() {
					return OwnerPause
				}
				if rule != nil {
					return rule(ctx)
				}
				return ""
			}
		}
		p.worker = svc
		p.workerID = id
		p.hostname = profile.Hostname
		launch(func() error { return svc.RunRuntime(ctx) })
		if options.Network == Remote {
			p.endpoint = agentInfo.Address
			launch(func() error { return svc.RunRemote(ctx, agentInfo.Address, sessionTLS, p.observeMembership) })
		} else {
			p.endpoint = wl.Addr().String()
			g := server()
			meshv1.RegisterWorkerServiceServer(g, svc)
			launch(func() error { return serve(ctx, g, wl) })
			resolve := discover.resolve
			if options.ResolveController != nil {
				resolve = options.ResolveController
			}
			launch(func() error {
				if options.Network == Local {
					return worker.RunMembership(ctx, svc, wl.Addr().String(), func(context.Context) (string, error) { return target, nil }, p.observeMembership, p.reconnect)
				}
				return joinWorker(ctx, svc, cfg.AdvertiseAddress, target, wl.Addr(), roles&config.RoleController != 0, resolve, p.observeMembership, p.setEndpoint, p.reconnect)
			})
			slog.Info("Agent listening", "worker_id", id, "worker_address", wl.Addr().String())
		}
	}
	go p.finish(ctx, results, owners, servers, []net.Listener{cl, wl, hl, sl, pairing}, stopAdvertisement, stopAPI)
	return p, nil
}
func joinWorker(ctx context.Context, svc *worker.Service, override, explicit string, listen net.Addr, local bool, resolve func(context.Context, string) (string, error), observe func(worker.MembershipStatus), endpointReady func(string), reconnect <-chan struct{}) error {
	delay := time.Second
	for ctx.Err() == nil {
		lookup, cancel := context.WithTimeout(ctx, 4*time.Second)
		target, err := resolve(lookup, explicit)
		endpoint := ""
		if err == nil {
			endpoint, err = workerEndpointFor(lookup, override, target, listen, local)
		}
		cancel()
		if target != "" {
			status := worker.MembershipStatus{ControllerAddress: target}
			if err != nil {
				status.Problem = "Cannot select a route to the Controller at " + target + ": " + err.Error()
			}
			observe(status)
		}
		if err == nil {
			endpointReady(endpoint)
			first := true
			return worker.RunMembership(ctx, svc, endpoint, func(ctx context.Context) (string, error) {
				if first {
					first = false
					return target, nil
				}
				next, err := resolve(ctx, explicit)
				if err != nil {
					return next, err
				}
				nextEndpoint, err := workerEndpointFor(ctx, override, next, listen, local)
				if err != nil {
					return next, err
				}
				if nextEndpoint != endpoint {
					return next, errors.New("worker route changed; restart with --advertise-address matching the new route")
				}
				return next, nil
			}, observe, reconnect)
		}
		slog.Warn("prepare worker membership", "controller", target, "error", err)
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-reconnect:
			timer.Stop()
		case <-timer.C:
		}
		if delay < 10*time.Second {
			delay *= 2
			if delay > 10*time.Second {
				delay = 10 * time.Second
			}
		}
	}
	return nil
}
func workerEndpointFor(ctx context.Context, override, target string, listen net.Addr, local bool) (string, error) {
	bound := listen.(*net.TCPAddr)
	ip := override
	if ip == "" {
		// A UDP route lookup sends no application traffic. Its ephemeral port is
		// never advertised; the actual listener's port is authoritative.
		conn, err := (&net.Dialer{}).DialContext(ctx, "udp4", target)
		if err != nil {
			return "", fmt.Errorf("select worker route: %w", err)
		}
		ip = conn.LocalAddr().(*net.UDPAddr).IP.String()
		if err := conn.Close(); err != nil {
			return "", err
		}
	}
	if err := discovery.ValidateLocalIPv4(ip, bound.IP, local); err != nil {
		return "", err
	}
	return net.JoinHostPort(ip, fmt.Sprint(bound.Port)), nil
}

// shutdownAPI ends HTTP requests before their client closes. The process
// context is already canceled, so handlers return promptly. A handler blocked
// on a stalled client write ends when Close closes its connection.
func shutdownAPI(api *http.Server, c *client.Client) error {
	return errors.Join(stopHTTP(api), c.Close())
}

func stopHTTP(api *http.Server) error {
	bounded, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var err error
	// Listener close errors return through closeListeners; ignore them here.
	if api.Shutdown(bounded) != nil {
		err = api.Close()
	}
	return err
}

func controllerEndpoint(address net.Addr) string {
	host, port, _ := net.SplitHostPort(address.String())
	if net.ParseIP(host).IsUnspecified() {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}
