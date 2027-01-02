package protocol

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	mqtt "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/packets"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// The MQTT surface: an MQTT 3.1.1 and 5 broker over WebSocket (subprotocol "mqtt").
//
// A client calls an rpc by publishing the request message, as JSON, to "rpc/<name>",
// where <name> is any name Lookup takes. The answer is published to the response topic
// of the request (MQTT 5), with its correlation data, or to "rpc/<name>/reply" when
// the request has none. A server stream answers one message per item, up to the limits
// of protocol.streams, then one message with the status "end". A failure is a Problem.
//
// Every answer has the content type application/json and the user property "status":
// "ok" (the answer of a unary rpc), "data", "end" or "error". Without a response topic
// the last two go to "rpc/<name>/end" and "rpc/<name>/error".
//
// Clients may subscribe to anything and publish only to "rpc/<name>". Nothing one client sends
// or is answered reaches another: a request is not handed to subscribers, an answer is written
// to the connection that asked (when it subscribed to the topic) and never published, a last
// will is dropped, and a connection takes over no session of another, whatever client id it names.
//
// MQTT carries no session of its own: a call carries the Caller of the upgrade request, kept
// for the life of the connection, so Identity.Authorize and the write token (the Ahto-Write
// header of the upgrade) apply as on REST. A publish on a connection with no such Caller is
// dropped.

const (
	// MQTTTopic is the prefix of the topic of a request.
	MQTTTopic = "rpc/"
	// MaxBrokerCalls is how many calls the broker runs at once, for all clients.
	MaxBrokerCalls = 256
	// mqttWriteTime ends a connection whose client does not take mqttWritePart bytes in it, so it
	// does not keep one of the MaxBrokerCalls. A client on a slow line gets the longest answer
	// (MaxBodyBytes): each part has the time again.
	mqttWriteTime = 10 * time.Second
	mqttWritePart = 256 << 10
)

// broker is the MQTT broker of a gateway. It starts with the first connection.
type broker struct {
	mu     sync.Mutex
	srv    *mqtt.Server
	closed bool
	slots  chan struct{}
	conns  sync.WaitGroup // the handlers inside EstablishConnection; close waits for them
}

// start returns the running broker, or an error once the gateway closed. On success the
// caller is counted as a connection and must call b.conns.Done when it is done with the
// broker, so close does not stop the broker under a connection that is being set up.
func (b *broker) start(g *Gateway) (*mqtt.Server, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, errors.New("the gateway is closed")
	}
	if b.srv != nil {
		b.conns.Add(1)
		return b.srv, nil
	}
	caps := mqtt.NewDefaultServerCapabilities()
	caps.RetainAvailable = 0
	caps.MaximumPacketSize = MaxBodyBytes
	caps.MaximumSessionExpiryInterval = 0 // a session ends with its connection
	caps.SharedSubAvailable = 0           // an answer goes to the asker, so there is nothing to share
	srv := mqtt.New(&mqtt.Options{Capabilities: caps, Logger: slog.New(slog.DiscardHandler)})
	if err := srv.AddHook(&mqttHook{g: g}, nil); err != nil {
		return nil, err
	}
	if err := srv.Serve(); err != nil {
		return nil, err
	}
	b.srv, b.slots = srv, make(chan struct{}, MaxBrokerCalls)
	b.conns.Add(1)
	return srv, nil
}

// close stops the broker. Gateway.Close cancels g.ctx first, which ends every connection
// (the handler's context is tied to it), so the wait is short. mochi-mqtt's Server.Close
// is not safe against a concurrent EstablishConnection (it adds to the WaitGroup that
// Close waits on), and a closed http server does not wait for hijacked connections.
func (b *broker) close() {
	b.mu.Lock()
	b.closed = true
	srv := b.srv
	b.mu.Unlock()
	b.conns.Wait()
	if srv != nil {
		_ = srv.Close()
	}
}

// mqttHandler serves the MQTT surface.
func (g *Gateway) mqttHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		srv, err := g.broker.start(g)
		if err != nil {
			writeProblem(w, FromError(status.Error(codes.Unavailable, err.Error())))
			return
		}
		defer g.broker.conns.Done()
		// The guard already checked Host and Origin, or allow_remote turned that off.
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"mqtt"}, InsecureSkipVerify: true})
		if err != nil {
			return // Accept answered
		}
		defer func() { _ = c.CloseNow() }()
		c.SetReadLimit(MaxBodyBytes)
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		defer context.AfterFunc(g.ctx, cancel)()
		conn := visitConn{Conn: websocket.NetConn(ctx, c, websocket.MessageBinary), client: clientKeyOf(r.Context()), caller: upgradeCaller(r.Context())}
		_ = srv.EstablishConnection("ws", conn)
	})
}

// visitConn is an MQTT client's connection with the client and the caller the guard saw on
// the upgrade request, so its calls are limited and authorized as that client's.
type visitConn struct {
	net.Conn
	client string
	caller *Caller
}

// Write writes p in parts. The broker writes to a connection under its client's lock, so the parts of
// two answers do not mix, and MQTT over WebSocket lets a packet span messages (MQTT-6.0.0-1).
func (c visitConn) Write(p []byte) (int, error) {
	n := 0
	for {
		part := p[n:min(n+mqttWritePart, len(p))]
		_ = c.SetWriteDeadline(time.Now().Add(mqttWriteTime))
		m, err := c.Conn.Write(part)
		if n += m; err != nil || n >= len(p) {
			return n, err
		}
	}
}

// upgradeCaller is the Caller of the upgrade request, kept for the life of the connection.
// It has no response writer: the upgrade's is hijacked.
func upgradeCaller(ctx context.Context) *Caller {
	c := CallerOf(ctx)
	if c == nil {
		return nil
	}
	cp := *c
	cp.w = nil
	return &cp
}

func clientKeyOf(ctx context.Context) string {
	if v := visitOf(ctx); v != nil {
		return v.client
	}
	return ""
}

// testerNow is the tester a call on a connection is limited as. The upgrade request named one, or
// none; a connection that began as a tester's asks again for each call, so a person revoked, ended
// or suspended since falls to the client rate at once. A connection that began with none never asks.
func (g *Gateway) testerNow(ctx context.Context) string {
	v := visitOf(ctx)
	if v == nil || v.tester == "" {
		return ""
	}
	if v.link {
		return v.tester // the proxy vouched for the connection's address; nothing signed-in to ask again
	}
	if f := g.identity().Tester; f != nil {
		return f(CallerOf(ctx))
	}
	return ""
}

// mqttHook turns a publish to "rpc/<name>" into a call.
type mqttHook struct {
	mqtt.HookBase
	g *Gateway
}

func (h *mqttHook) ID() string { return "ahto-rpc" }

func (h *mqttHook) Provides(b byte) bool {
	return b == mqtt.OnConnectAuthenticate || b == mqtt.OnACLCheck || b == mqtt.OnPublish
}

// OnConnectAuthenticate lets every client the guard let through in: each call is
// authorized on its own, as the caller of the upgrade request (Gateway.Call). It also cuts
// the client off from the others: the broker hands the session of a client id to whoever
// names it next, and publishes a last will to every subscriber of its topic.
func (h *mqttHook) OnConnectAuthenticate(cl *mqtt.Client, _ packets.Packet) bool {
	if cl.Properties.Props.AssignedClientID == "" { // else the broker made the id
		cl.ID = rand.Text()
	}
	cl.Properties.Clean = true
	atomic.StoreUint32(&cl.Properties.Will.Flag, 0)
	return true
}

// OnACLCheck lets a client read every topic and write only requests.
func (h *mqttHook) OnACLCheck(_ *mqtt.Client, topic string, write bool) bool {
	if !write {
		return true
	}
	name, ok := strings.CutPrefix(topic, MQTTTopic)
	return ok && name != "" && !strings.Contains(name, "/")
}

// OnPublish runs the call of a request and keeps the request from the subscribers.
func (h *mqttHook) OnPublish(cl *mqtt.Client, pk packets.Packet) (packets.Packet, error) {
	b := &h.g.broker
	// A connection without the caller of its upgrade request would run its calls with no
	// caller, which the write gate lets pass, so such a publish is dropped. Every
	// connection the handler accepts is a visitConn with a caller (the guard sets it).
	vc, ok := cl.Net.Conn.(visitConn)
	if !ok || vc.caller == nil {
		return pk, packets.ErrRejectPacket
	}
	client := vc.client
	ctx := WithCaller(h.g.ctx, vc.caller)
	call := mqttCall{
		g:           h.g,
		cl:          cl,
		ctx:         ctx,
		client:      client,
		key:         userProperty(pk, HeaderIdempotencyKey),
		name:        strings.TrimPrefix(pk.TopicName, MQTTTopic),
		body:        append([]byte(nil), pk.Payload...),
		reply:       pk.Properties.ResponseTopic,
		correlation: append([]byte(nil), pk.Properties.CorrelationData...),
	}
	select {
	case b.slots <- struct{}{}:
		go func() {
			defer func() { <-b.slots }()
			call.run()
		}()
	default:
		go call.fail(status.Error(codes.ResourceExhausted, "the broker runs too many calls"))
	}
	return pk, packets.CodeSuccessIgnore
}

// userProperty is the value of the first user property of the packet with this key,
// compared without case, as an HTTP header is.
func userProperty(pk packets.Packet, key string) string {
	for _, u := range pk.Properties.User {
		if strings.EqualFold(u.Key, key) {
			return u.Val
		}
	}
	return ""
}

// mqttCall is one request.
type mqttCall struct {
	g           *Gateway
	cl          *mqtt.Client    // the connection that asked, and the only one answered
	ctx         context.Context // the gateway's with the caller of the upgrade request; run adds the visit of the call
	client      string          // the client key of the connection
	key         string          // the Idempotency-Key user property, if any
	name        string
	body        []byte
	reply       string
	correlation []byte
}

// send writes one answer to the connection that asked, when it subscribed to the topic. It
// is written there and not published: every subscriber of the topic would hear it.
func (c mqttCall) send(state string, payload []byte) {
	topic := c.reply
	if topic == "" {
		topic = MQTTTopic + c.name + "/reply"
		if state == "end" || state == "error" {
			topic = MQTTTopic + c.name + "/" + state
		}
	}
	sub, ok := c.g.broker.srv.Topics.Subscribers(topic).Subscriptions[c.cl.ID]
	if !ok {
		return
	}
	var ids []int
	for _, id := range sub.Identifiers {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	_ = c.cl.WritePacket(packets.Packet{
		FixedHeader: packets.FixedHeader{Type: packets.Publish},
		TopicName:   topic,
		Payload:     payload,
		Properties: packets.Properties{
			ContentType:            "application/json",
			CorrelationData:        c.correlation,
			SubscriptionIdentifier: ids,
			User:                   []packets.UserProperty{{Key: "status", Val: state}},
		},
	})
}

func (c mqttCall) fail(err error) { c.send("error", FromError(err).JSON()) }

func (c mqttCall) run() {
	g := c.g
	rpc, ok := g.Lookup(c.name)
	if !ok {
		c.fail(status.Error(codes.NotFound, "no rpc has the name "+c.name))
		return
	}
	req, err := Decode(rpc, c.body)
	if err != nil {
		c.fail(err)
		return
	}
	v, err := callVisit(c.client, "", c.key, HeaderIdempotencyKey)
	if err != nil {
		c.fail(err)
		return
	}
	c.ctx = withVisit(c.ctx, v)
	if !rpc.Streaming() {
		out, err := g.Call(c.ctx, SurfaceMQTT, rpc, req)
		if err != nil {
			c.fail(err)
			return
		}
		c.send("ok", out)
		return
	}
	c.stream(rpc, req)
}

// stream answers a server stream: every item as it comes, under the limits of
// protocol.streams, then "end" with why it stopped.
func (c mqttCall) stream(rpc *transcode.Rpc, req proto.Message) {
	g := c.g
	limits := g.settings.streams(SurfaceMQTT)
	ctx, cancel := context.WithTimeout(c.ctx, limits.Timeout)
	defer cancel()
	end := struct {
		Truncated bool   `json:"truncated"`
		Reason    string `json:"reason,omitempty"`
	}{}
	sent := 0
	err := g.relay(ctx, SurfaceMQTT, rpc, req, func(out []byte) bool {
		if sent >= limits.MaxItems {
			end.Truncated, end.Reason = true, "max_items"
			return false
		}
		sent++
		c.send("data", out)
		return true
	})
	switch {
	case end.Truncated:
	case err != nil && ctx.Err() != nil && g.ctx.Err() == nil:
		end.Truncated, end.Reason = true, "timeout"
	case err != nil:
		c.fail(err)
		return
	}
	payload, _ := json.Marshal(end)
	c.send("end", payload)
}
