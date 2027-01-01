package protocol

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// JSON-RPC 2.0 error codes. The first five are the specification's; BackendError is
// every failure of the call itself, with the Problem in "data".
const (
	ParseError     = -32700
	InvalidRequest = -32600
	MethodNotFound = -32601
	InvalidParams  = -32602
	InternalError  = -32603
	BackendError   = -32000
)

// MaxBatch is the largest JSON-RPC batch, and the most calls of one GraphQL request.
const MaxBatch = 50

// DiscoverMethod is the JSON-RPC method that answers the OpenRPC document.
const DiscoverMethod = "rpc.discover"

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
	// ID is absent for a notification, which gets no answer.
	ID json.RawMessage `json:"id,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
	ID      json.RawMessage `json:"id"`
}

type rpcError struct {
	Code    int      `json:"code"`
	Message string   `json:"message"`
	Data    *Problem `json:"data,omitempty"`
}

var null = json.RawMessage("null")

// jsonrpcHandler serves JSON-RPC 2.0 over HTTP POST. A method is any name of an rpc
// (Lookup); params is the request message as a JSON object, or absent. Batches and
// notifications work as the specification says; a server stream answers as a Collected.
func (g *Gateway) jsonrpcHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			writeProblem(w, Problem{Status: http.StatusMethodNotAllowed, Code: "method_not_allowed", Message: "JSON-RPC takes POST"})
			return
		}
		fail := func(code int, msg string) {
			out, _ := json.Marshal(rpcResponse{JSONRPC: "2.0", Error: &rpcError{Code: code, Message: msg}, ID: null})
			WriteJSON(w, http.StatusOK, out)
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBodyBytes))
		if err != nil {
			fail(InvalidRequest, fmt.Sprintf("the body cannot be read or is larger than %d bytes", MaxBodyBytes))
			return
		}
		body = bytes.TrimSpace(body)
		if !json.Valid(body) {
			fail(ParseError, "the body is not JSON")
			return
		}

		if !bytes.HasPrefix(body, []byte("[")) {
			if res := g.jsonrpc(withRoom(r.Context(), maxCollected), body); res != nil {
				out, _ := json.Marshal(res)
				WriteJSON(w, http.StatusOK, out)
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		var batch []json.RawMessage
		_ = json.Unmarshal(body, &batch)
		switch {
		case len(batch) == 0:
			fail(InvalidRequest, "the batch is empty")
			return
		case len(batch) > MaxBatch:
			fail(InvalidRequest, fmt.Sprintf("the batch has more than %d calls", MaxBatch))
			return
		}
		answers, ctx := []*rpcResponse{}, withRoom(r.Context(), maxCollected)
		for _, raw := range batch {
			if res := g.jsonrpc(ctx, raw); res != nil {
				answers = append(answers, res)
			}
		}
		if len(answers) == 0 {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		out, _ := json.Marshal(answers)
		WriteJSON(w, http.StatusOK, out)
	})
}

// jsonrpc runs one call. It returns nil for a notification.
func (g *Gateway) jsonrpc(ctx context.Context, raw json.RawMessage) *rpcResponse {
	var req rpcRequest
	if err := json.Unmarshal(raw, &req); err != nil || req.JSONRPC != "2.0" || req.Method == "" {
		return &rpcResponse{JSONRPC: "2.0", Error: &rpcError{Code: InvalidRequest, Message: `a call is an object with "jsonrpc": "2.0" and a "method"`}, ID: null}
	}
	if id := bytes.TrimSpace(req.ID); len(id) > 0 && (id[0] == '{' || id[0] == '[') {
		return &rpcResponse{JSONRPC: "2.0", Error: &rpcError{Code: InvalidRequest, Message: `"id" is a string, a number or null`}, ID: null}
	}
	result, rerr := g.jsonrpcCall(ctx, req)
	if len(req.ID) == 0 {
		return nil
	}
	return &rpcResponse{JSONRPC: "2.0", Result: result, Error: rerr, ID: req.ID}
}

func (g *Gateway) jsonrpcCall(ctx context.Context, req rpcRequest) (json.RawMessage, *rpcError) {
	if req.Method == DiscoverMethod {
		out, err := inRoom(ctx, func() ([]byte, error) { return json.Marshal(g.OpenRPC()) })
		if err != nil {
			return nil, &rpcError{Code: InternalError, Message: status.Convert(err).Message()}
		}
		return out, nil
	}
	rpc, ok := g.Lookup(req.Method)
	if !ok {
		return nil, &rpcError{Code: MethodNotFound, Message: "no rpc is named " + req.Method + "; " + DiscoverMethod + " lists them"}
	}
	params := bytes.TrimSpace(req.Params)
	if len(params) > 0 && params[0] != '{' && !bytes.Equal(params, null) {
		return nil, &rpcError{Code: InvalidParams, Message: `"params" is the request message as an object`}
	}
	if bytes.Equal(params, null) {
		params = nil
	}
	msg, err := Decode(rpc, params)
	if err != nil {
		return nil, &rpcError{Code: InvalidParams, Message: status.Convert(err).Message()}
	}
	out, err := inRoom(ctx, func() ([]byte, error) { return g.Call(ctx, SurfaceJSONRPC, rpc, msg) })
	if err != nil {
		p := FromError(err)
		return nil, &rpcError{Code: BackendError, Message: p.Message, Data: &p}
	}
	return out, nil
}

// OpenRPC returns the OpenRPC 1.3 document of the JSON-RPC surface: one method per rpc
// of the catalog, under its canonical name, with the fields of the request message as
// named parameters.
func (g *Gateway) OpenRPC() map[string]any {
	methods := []any{}
	for _, rpc := range g.Rpcs() {
		in := transcode.Schema(rpc.Method.Input())
		params := []any{}
		props, _ := in["properties"].(map[string]any)
		fields := rpc.Method.Input().Fields()
		for i := range fields.Len() {
			name := string(fields.Get(i).Name())
			params = append(params, map[string]any{"name": name, "schema": props[name]})
		}
		result := transcode.Schema(rpc.Method.Output())
		if rpc.Streaming() {
			result = collectedSchema(result)
		}
		m := map[string]any{
			"name":           rpc.Name,
			"paramStructure": "by-name",
			"params":         params,
			"result":         map[string]any{"name": string(rpc.Method.Output().Name()), "schema": result},
			"errors":         []any{map[string]any{"code": BackendError, "message": "the call failed; data is the problem"}},
		}
		if rpc.Comment != "" {
			m["description"] = rpc.Comment
		}
		methods = append(methods, m)
	}
	return map[string]any{
		"openrpc": "1.3.2",
		"info":    map[string]any{"title": ServerName, "version": g.opts.Version},
		"methods": methods,
	}
}

// collectedSchema is the JSON Schema of a Collected with the given item.
func collectedSchema(item map[string]any) map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"items":     map[string]any{"type": "array", "items": item},
			"truncated": map[string]any{"type": "boolean"},
			"reason":    map[string]any{"type": "string", "enum": []any{"max_items", "max_bytes", "timeout"}},
		},
	}
}
