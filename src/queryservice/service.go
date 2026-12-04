// Package queryservice serves SQL over the lake as Arrow Flight SQL: the DuckDB service of
// ahto-light (atlas/prd/0011, item 4; atlas/studies/0052). It is the engine of the
// gateway's client SQL (query.Engine.SelectArrow: one read-only SELECT over the shadow of
// the lake, cut to a row limit, email addresses hidden, the engine locked down) behind a
// Flight SQL server, not a second SQL path. The lake is read from its folder and a new
// manifest is picked up as the gateway picks it up (source.PollInterval).
package queryservice

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/flight"
	"github.com/apache/arrow-go/v18/arrow/flight/flightsql"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"github.com/rs/zerolog/log"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/src/internal/loopback"
	"github.com/inorbithr/ahto/src/internal/tick"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/query"
	"github.com/inorbithr/ahto/src/source"
)

// DefaultListen is where the service listens when nothing says otherwise: loopback.
const DefaultListen = "127.0.0.1:8815"

// pendingTTL is how long an executed statement waits for its DoGet; maxPending is how
// many may wait at once. A statement runs when it is planned (GetFlightInfo), so the
// schema of the answer is known, and the reader waits for the client to fetch it.
const (
	pendingTTL  = time.Minute
	maxPending  = 64
	maxSQLBytes = 1 << 20
)

// Options are what Serve needs.
type Options struct {
	// Lake is where the lake is read from (the settings of the gateway and the CLI).
	Lake lake.Settings
	// Token is the bearer token a call must carry. Empty means no sign-in, which
	// Check allows on a loopback address only.
	Token string
	// TLS, when set, makes the listener TLS.
	TLS *tls.Config
	// Rows and Timeout are the row limit and the time of one query (0: the defaults of
	// query.SelectArgs, the gateway's).
	Rows    int
	Timeout time.Duration
}

// Check refuses an address that is not loopback when there is no token, the rule of
// every listener of ahto that has no sign-in.
func Check(listen, token string) error {
	if token == "" && !loopback.Addr(listen) {
		return fmt.Errorf("query-service: %q is not a loopback address and there is no token; set --token-file or AHTO_QUERY_SERVICE_TOKEN, or listen on 127.0.0.1", listen)
	}
	return nil
}

// state is the engine of one manifest of the lake; calls hold it with users, so the engine
// of an older manifest closes when its last call ends.
type state struct {
	at     string
	lakes  []*lake.Lake
	engine *query.Engine
	users  sync.WaitGroup
}

func (st *state) close() {
	st.users.Wait()
	_ = st.engine.Close()
	for _, l := range st.lakes {
		_ = l.Close()
	}
}

type pending struct {
	rr      array.RecordReader
	cancel  context.CancelFunc
	release func()
	timer   *time.Timer
}

// Service is the Flight SQL server over one lake.
type Service struct {
	flightsql.BaseServer
	opts Options

	mu      sync.RWMutex
	cur     *state
	load    sync.Mutex
	lastErr string

	pmu     sync.Mutex
	waiting map[string]*pending

	workers *source.Workers // runs each query in a worker process (isolate.go)
	slots   chan struct{}   // the queries that run at once (lake.limits.query_running)
}

// New opens the lake. A lake that is not readable yet is not an error: calls answer
// Unavailable until a crawl makes it, as the gateway's do.
func New(ctx context.Context, opts Options) (*Service, error) {
	s := &Service{opts: opts, waiting: map[string]*pending{}}
	n := opts.Lake.Limits.QueryRunning
	if n <= 0 {
		n = 4 // lake.limits.query_running when no settings were loaded
	}
	s.slots = make(chan struct{}, n)
	s.workers = source.NewWorkers(opts.Lake, nil, log.Logger)
	for id, v := range map[flightsql.SqlInfo]any{
		flightsql.SqlInfoFlightSqlServerName:     "ahto query-service",
		flightsql.SqlInfoFlightSqlServerReadOnly: true,
		flightsql.SqlInfoFlightSqlServerSql:      false,
	} {
		if err := s.RegisterSqlInfo(id, v); err != nil {
			return nil, err
		}
	}
	_ = s.refresh(ctx)
	return s, nil
}

// refresh opens the lake and swaps in a new engine when its manifest changed (the same
// test as source.Server.refresh: the lake ids and manifest sequences).
func (s *Service) refresh(ctx context.Context) error {
	s.load.Lock()
	defer s.load.Unlock()
	ls, err := lake.OpenAll(ctx, s.opts.Lake)
	if err != nil {
		s.lastErr = err.Error()
		return err
	}
	at := make([]string, len(ls))
	for i, l := range ls {
		m := l.Current()
		at[i] = fmt.Sprint(m.LakeID, ":", m.Seq)
	}
	key := strings.Join(at, " ")
	closeAll := func() {
		for _, l := range ls {
			_ = l.Close()
		}
	}
	s.mu.RLock()
	same := s.cur != nil && s.cur.at == key
	s.mu.RUnlock()
	if same {
		closeAll()
		return nil
	}
	e, err := query.OpenLakes(ctx, ls)
	if err == nil {
		err = e.LockDown(ctx)
	}
	if err != nil {
		if e != nil {
			_ = e.Close()
		}
		closeAll()
		s.lastErr = err.Error()
		return err
	}
	s.lastErr = ""
	st := &state{at: key, lakes: ls, engine: e}
	s.mu.Lock()
	old := s.cur
	s.cur = st
	s.mu.Unlock()
	if old != nil {
		go old.close()
	}
	return nil
}

func (s *Service) acquire() (*state, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.cur == nil {
		return nil, status.Error(codes.Unavailable, "the lake is not open")
	}
	s.cur.users.Add(1)
	return s.cur, nil
}

// GetFlightInfoStatement runs the statement and keeps its reader for the DoGet that the
// ticket of the answer names.
func (s *Service) GetFlightInfoStatement(ctx context.Context, cmd flightsql.StatementQuery, desc *flight.FlightDescriptor) (*flight.FlightInfo, error) {
	sql := cmd.GetQuery()
	if len(sql) > maxSQLBytes {
		return nil, status.Errorf(codes.InvalidArgument, "the query is over %d bytes", maxSQLBytes)
	}
	rows, timeout, err := query.SelectArgs(s.opts.Rows, s.opts.Timeout)
	if err != nil {
		return nil, source.StatusOf(err)
	}
	select {
	case s.slots <- struct{}{}:
	default:
		return nil, status.Error(codes.ResourceExhausted, "too many queries are running; try again in a moment")
	}
	st, err := s.acquire()
	if err != nil {
		<-s.slots
		return nil, err
	}
	// The query outlives this call: its context is the statement's own, ended at its
	// timeout or when the reader is released.
	qctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	rr, err := s.workers.SelectArrow(qctx, st.engine, sql, rows)
	if err != nil {
		cancel()
		st.users.Done()
		<-s.slots
		return nil, source.StatusOf(err)
	}
	p := &pending{rr: rr, cancel: cancel}
	p.release = sync.OnceFunc(func() {
		rr.Release()
		cancel()
		st.users.Done()
		<-s.slots
	})
	handle, err := s.keep(p)
	if err != nil {
		p.release()
		return nil, err
	}
	ticket, err := flightsql.CreateStatementQueryTicket([]byte(handle))
	if err != nil {
		s.take(handle)
		p.release()
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &flight.FlightInfo{
		Schema:           flight.SerializeSchema(rr.Schema(), memory.DefaultAllocator),
		FlightDescriptor: desc,
		Endpoint:         []*flight.FlightEndpoint{{Ticket: &flight.Ticket{Ticket: ticket}}},
		TotalRecords:     -1,
		TotalBytes:       -1,
	}, nil
}

func (s *Service) keep(p *pending) (string, error) {
	var b [16]byte
	_, _ = rand.Read(b[:])
	h := hex.EncodeToString(b[:])
	s.pmu.Lock()
	defer s.pmu.Unlock()
	if len(s.waiting) >= maxPending {
		return "", status.Error(codes.ResourceExhausted, "too many statements wait to be fetched")
	}
	p.timer = time.AfterFunc(pendingTTL, func() {
		if p := s.take(h); p != nil {
			p.release()
		}
	})
	s.waiting[h] = p
	return h, nil
}

func (s *Service) take(h string) *pending {
	s.pmu.Lock()
	defer s.pmu.Unlock()
	p := s.waiting[h]
	delete(s.waiting, h)
	if p != nil {
		p.timer.Stop()
	}
	return p
}

// DoGetStatement streams the answer of the statement GetFlightInfoStatement ran. A ticket
// is good once.
func (s *Service) DoGetStatement(ctx context.Context, t flightsql.StatementQueryTicket) (*arrow.Schema, <-chan flight.StreamChunk, error) {
	p := s.take(string(t.GetStatementHandle()))
	if p == nil {
		return nil, nil, status.Error(codes.NotFound, "the statement is unknown, already fetched or expired; run it again")
	}
	ch := make(chan flight.StreamChunk)
	schema := p.rr.Schema()
	go func() {
		defer p.release()
		flight.StreamChunksFromReader(ctx, p.rr, ch)
	}()
	return schema, ch, nil
}

// Close releases every statement still waiting and the engine.
func (s *Service) Close() {
	defer s.workers.Close()
	s.pmu.Lock()
	ws := s.waiting
	s.waiting = map[string]*pending{}
	s.pmu.Unlock()
	for _, p := range ws {
		p.timer.Stop()
		p.release()
	}
	s.mu.Lock()
	cur := s.cur
	s.cur = nil
	s.mu.Unlock()
	if cur != nil {
		cur.close()
	}
}

// bearer is the interceptor pair that refuses a call without the token. The health
// service is open, so a container health check needs no secret.
func bearer(token string) (grpc.UnaryServerInterceptor, grpc.StreamServerInterceptor) {
	if token == "" {
		return nil, nil
	}
	ok := func(ctx context.Context, method string) error {
		if strings.HasPrefix(method, "/grpc.health.v1.Health/") {
			return nil
		}
		md, _ := metadata.FromIncomingContext(ctx)
		for _, v := range md.Get("authorization") {
			got, found := strings.CutPrefix(v, "Bearer ")
			if found && subtle.ConstantTimeCompare([]byte(got), []byte(token)) == 1 {
				return nil
			}
		}
		return status.Error(codes.Unauthenticated, "a bearer token is required")
	}
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, h grpc.UnaryHandler) (any, error) {
			if err := ok(ctx, info.FullMethod); err != nil {
				return nil, err
			}
			return h(ctx, req)
		}, func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, h grpc.StreamHandler) error {
			if err := ok(ss.Context(), info.FullMethod); err != nil {
				return err
			}
			return h(srv, ss)
		}
}

// Serve answers on lis until ctx ends, looking for a new manifest of the lake every
// source.PollInterval. It closes the service when it returns.
func (s *Service) Serve(ctx context.Context, lis net.Listener) error {
	defer s.Close()
	var opts []grpc.ServerOption
	if u, st := bearer(s.opts.Token); u != nil {
		opts = append(opts, grpc.ChainUnaryInterceptor(u), grpc.ChainStreamInterceptor(st))
	}
	if s.opts.TLS != nil {
		opts = append(opts, grpc.Creds(credentials.NewTLS(s.opts.TLS)))
	}
	g := grpc.NewServer(opts...)
	flight.RegisterFlightServiceServer(g, flightsql.NewFlightServer(s))
	hs := health.NewServer()
	hs.SetServingStatus("", healthpb.HealthCheckResponse_SERVING)
	healthpb.RegisterHealthServer(g, hs)

	pollCtx, stopPoll := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		tick.Every(pollCtx, source.PollInterval, func(ctx context.Context) { _ = s.refresh(ctx) })
	}()
	done := make(chan error, 1)
	go func() { done <- g.Serve(lis) }()
	select {
	case err := <-done:
		stopPoll()
		wg.Wait()
		return err
	case <-ctx.Done():
	}
	stopPoll()
	wg.Wait()
	stopped := make(chan struct{})
	go func() { g.GracefulStop(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		g.Stop()
	}
	if err := <-done; err != nil && !errors.Is(err, grpc.ErrServerStopped) {
		return err
	}
	return nil
}

// LastError is why the lake is not readable, "" when it is.
func (s *Service) LastError() string {
	s.load.Lock()
	defer s.load.Unlock()
	return s.lastErr
}

// Health asks the health service of a running query-service at addr whether it serves.
// It is the container health check (`ahto query-service --check`); with TLS the check
// skips the certificate, since it only asks the process beside it.
func Health(ctx context.Context, addr string, useTLS bool) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}
	creds := grpc.WithTransportCredentials(insecureCreds())
	if useTLS {
		creds = grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{InsecureSkipVerify: true})) //nolint:gosec // asks the process on this host
	}
	conn, err := grpc.NewClient(net.JoinHostPort(host, port), creds)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	r, err := healthpb.NewHealthClient(conn).Check(ctx, &healthpb.HealthCheckRequest{})
	if err != nil {
		return err
	}
	if r.GetStatus() != healthpb.HealthCheckResponse_SERVING {
		return fmt.Errorf("query-service: health is %s", r.GetStatus())
	}
	return nil
}

// ServerTLS is the TLS config of a listener that serves cert (HTTP/2, TLS 1.2 or later).
func ServerTLS(cert ...tls.Certificate) *tls.Config {
	return &tls.Config{Certificates: cert, MinVersion: tls.VersionTLS12, NextProtos: []string{"h2"}}
}
