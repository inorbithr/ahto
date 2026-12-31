package protocol

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/graphql-go/graphql"
	"github.com/graphql-go/graphql/language/ast"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// The GraphQL surface. Every rpc is one field, named like its tool ("base_ping"): an
// rpc whose first route is a GET is a field of Query, every other one a field of
// Mutation. The arguments are the fields of the request message and the answer is the
// response message, both with their proto field names. A server stream answers like
// Call does: the items collected under protocol.streams.
//
// Values follow protobuf JSON: 64-bit integers, bytes and enums are String; maps and
// the google.protobuf types (Timestamp, Struct, ...) are the scalar JSON.

// buildGraphQL makes the schema of a table. A schema that does not build is logged and
// the surface answers Unavailable; the other surfaces are not touched.
func (g *Gateway) buildGraphQL(t *table) {
	if !g.enabled(SurfaceGraphQL) {
		return
	}
	b := &gqlBuilder{out: map[protoreflect.FullName]*graphql.Object{}, in: map[protoreflect.FullName]graphql.Input{}}
	query, mutation := graphql.Fields{}, graphql.Fields{}
	for _, rpc := range t.rpcs {
		if g.thisMachineOnly(rpc) {
			continue
		}
		name := rpc.Tool
		if name == "" {
			name = strings.ReplaceAll(rpc.Name, ".", "_")
		}
		out := graphql.Output(b.object(rpc.Method.Output()))
		if rpc.Streaming() {
			out = b.collected(rpc.Method.Output())
		}
		field := &graphql.Field{
			Type:        out,
			Args:        b.args(rpc.Method.Input()),
			Description: rpc.Comment,
			Resolve: func(p graphql.ResolveParams) (any, error) {
				raw, err := inRoom(p.Context, func() ([]byte, error) {
					args, err := json.Marshal(p.Args)
					if err != nil {
						return nil, invalid(err)
					}
					roomOf(p.Context).left.Add(-int64(len(args))) // many fields can take one large variable
					req, err := Decode(rpc, args)
					if err != nil {
						return nil, err
					}
					return g.Call(p.Context, SurfaceGraphQL, rpc, req)
				})
				if err != nil {
					return nil, gqlError{FromError(err)}
				}
				var res map[string]any
				if err := json.Unmarshal(raw, &res); err != nil {
					return nil, gqlError{FromError(err)}
				}
				return res, nil
			},
		}
		if len(rpc.Bindings) > 0 && rpc.Bindings[0].Verb == http.MethodGet {
			query[name] = field
		} else {
			mutation[name] = field
		}
	}
	if len(query) == 0 {
		// GraphQL needs a Query type with a field.
		query["_"] = &graphql.Field{Type: graphql.Boolean, Description: "No rpc is a query."}
	}
	cfg := graphql.SchemaConfig{Extensions: []graphql.Extension{answerSize{}}, Query: graphql.NewObject(graphql.ObjectConfig{Name: "Query", Fields: query})}
	if len(mutation) > 0 {
		cfg.Mutation = graphql.NewObject(graphql.ObjectConfig{Name: "Mutation", Fields: mutation})
	}
	schema, err := graphql.NewSchema(cfg)
	if err != nil {
		g.opts.Logger.Warn().Err(err).Msg("the GraphQL schema did not build; the graphql surface is unavailable")
		return
	}
	t.graphql = &schema
}

// graphqlHandler serves the GraphQL surface: POST with {"query", "variables",
// "operationName"} as JSON. There is no GET, so that a link cannot run a mutation.
func (g *Gateway) graphqlHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		schema := g.table.Load().graphql
		if schema == nil {
			writeProblem(w, FromError(status.Error(codes.Unavailable, "the GraphQL schema did not build; see the log")))
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			p := FromError(status.Error(codes.Unimplemented, "GraphQL takes POST"))
			p.Status = http.StatusMethodNotAllowed
			writeProblem(w, p)
			return
		}
		var req struct {
			Query         string         `json:"query"`
			Variables     map[string]any `json:"variables"`
			OperationName string         `json:"operationName"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, MaxBodyBytes)).Decode(&req); err != nil {
			writeProblem(w, FromError(invalid(err)))
			return
		}
		if len(req.Query) > maxQuery {
			writeProblem(w, FromError(status.Errorf(codes.InvalidArgument, "the query has %d bytes, at most %d are read; large values go into variables", len(req.Query), maxQuery)))
			return
		}
		res := doGraphQL(r.Context(), graphql.Params{
			Schema:         *schema,
			RequestString:  req.Query,
			VariableValues: req.Variables,
			OperationName:  req.OperationName,
		})
		out, err := json.Marshal(res)
		if err != nil {
			writeProblem(w, FromError(err))
			return
		}
		WriteJSON(w, http.StatusOK, out)
	})
}

// maxQuery is the largest text of a GraphQL query. The library compares every two of its fields before it runs one: 88 KB of
// fields took 0.26 s, twice the text four times that. The query a client asks for the schema with has 2 KB.
const maxQuery = 64 << 10

// maxGraphQL is the bytes of all arguments and answers of the calls of one GraphQL request together, before the fields are picked. It is less than
// maxCollected: each is held as Go values, several times its JSON. A variable for the test.
var maxGraphQL = 8 << 20

// gqlError carries the code of a Problem in the "extensions" of a GraphQL error.
type gqlError struct{ p Problem }

func (e gqlError) Error() string { return e.p.Message }

func (e gqlError) Extensions() map[string]any {
	ext := map[string]any{"code": e.p.Code}
	if len(e.p.Details) > 0 {
		ext["details"] = e.p.Details
	}
	return ext
}

// gqlJSON is any JSON value.
var gqlJSON = graphql.NewScalar(graphql.ScalarConfig{
	Name:         "JSON",
	Description:  "Any JSON value: a map, or a google.protobuf type in its protobuf JSON form.",
	Serialize:    func(v any) any { return v },
	ParseValue:   func(v any) any { return v },
	ParseLiteral: gqlLiteral,
})

func gqlLiteral(v ast.Value) any {
	switch v := v.(type) {
	case *ast.StringValue:
		return v.Value
	case *ast.EnumValue:
		return v.Value
	case *ast.BooleanValue:
		return v.Value
	case *ast.IntValue:
		n, _ := strconv.ParseInt(v.Value, 10, 64)
		return n
	case *ast.FloatValue:
		f, _ := strconv.ParseFloat(v.Value, 64)
		return f
	case *ast.ListValue:
		out := make([]any, 0, len(v.Values))
		for _, item := range v.Values {
			out = append(out, gqlLiteral(item))
		}
		return out
	case *ast.ObjectValue:
		out := map[string]any{}
		for _, f := range v.Fields {
			out[f.Name.Value] = gqlLiteral(f.Value)
		}
		return out
	}
	return nil
}

// gqlBuilder makes one GraphQL type per protobuf message, on first use.
type gqlBuilder struct {
	out map[protoreflect.FullName]*graphql.Object
	in  map[protoreflect.FullName]graphql.Input
}

func gqlName(md protoreflect.MessageDescriptor) string {
	return strings.ReplaceAll(string(md.FullName()), ".", "_")
}

// plain reports whether a message has no shape GraphQL can spell: a google.protobuf
// type, whose protobuf JSON form is its own.
func plain(md protoreflect.MessageDescriptor) bool {
	return strings.HasPrefix(string(md.FullName()), "google.protobuf.")
}

// scalar returns the type of a field that is not a message, as protobuf JSON writes it.
func scalar(fd protoreflect.FieldDescriptor) *graphql.Scalar {
	switch fd.Kind() {
	case protoreflect.BoolKind:
		return graphql.Boolean
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
		return graphql.Int
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind, protoreflect.FloatKind, protoreflect.DoubleKind:
		return graphql.Float
	}
	return graphql.String
}

// object returns the output type of a message. The fields are read when the schema is
// built, so a message that holds itself works.
func (b *gqlBuilder) object(md protoreflect.MessageDescriptor) *graphql.Object {
	if o, ok := b.out[md.FullName()]; ok {
		return o
	}
	o := graphql.NewObject(graphql.ObjectConfig{
		Name:        gqlName(md),
		Description: transcode.Comment(md),
		Fields: graphql.FieldsThunk(func() graphql.Fields {
			fields := graphql.Fields{}
			for i := 0; i < md.Fields().Len(); i++ {
				fd := md.Fields().Get(i)
				var t graphql.Output
				switch {
				case fd.IsMap():
					t = gqlJSON
				case fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind:
					if plain(fd.Message()) {
						t = gqlJSON
					} else {
						t = b.object(fd.Message())
					}
				default:
					t = scalar(fd)
				}
				if fd.IsList() {
					t = graphql.NewList(t)
				}
				fields[string(fd.Name())] = &graphql.Field{Type: t, Description: transcode.Comment(fd)}
			}
			if len(fields) == 0 {
				fields["_"] = &graphql.Field{Type: graphql.Boolean, Description: "The message has no fields."}
			}
			return fields
		}),
	})
	b.out[md.FullName()] = o
	return o
}

// collected returns the type a server stream answers with: Collected, with typed items.
func (b *gqlBuilder) collected(md protoreflect.MessageDescriptor) *graphql.Object {
	key := md.FullName() + "._Collected"
	if o, ok := b.out[key]; ok {
		return o
	}
	o := graphql.NewObject(graphql.ObjectConfig{
		Name:        gqlName(md) + "_Collected",
		Description: "What a server stream sent before it ended or reached the limits of protocol.streams.",
		Fields: graphql.Fields{
			"items":     &graphql.Field{Type: graphql.NewList(b.object(md))},
			"truncated": &graphql.Field{Type: graphql.Boolean, Description: "The stream had more."},
			"reason":    &graphql.Field{Type: graphql.String, Description: `Why it was cut: "max_items", "max_bytes" or "timeout".`},
		},
	})
	b.out[key] = o
	return o
}

// input returns the input type of a field.
func (b *gqlBuilder) input(fd protoreflect.FieldDescriptor) graphql.Input {
	var t graphql.Input
	switch {
	case fd.IsMap():
		t = gqlJSON
	case fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind:
		t = b.inputObject(fd.Message())
	default:
		t = scalar(fd)
	}
	if fd.IsList() {
		t = graphql.NewList(t)
	}
	return t
}

// inputObject returns the input type of a message. A message without fields, and a
// google.protobuf type, is JSON: GraphQL has no empty input object.
func (b *gqlBuilder) inputObject(md protoreflect.MessageDescriptor) graphql.Input {
	if plain(md) || md.Fields().Len() == 0 {
		return gqlJSON
	}
	if o, ok := b.in[md.FullName()]; ok {
		return o
	}
	o := graphql.NewInputObject(graphql.InputObjectConfig{
		Name:        gqlName(md) + "_Input",
		Description: transcode.Comment(md),
		Fields: graphql.InputObjectConfigFieldMapThunk(func() graphql.InputObjectConfigFieldMap {
			fields := graphql.InputObjectConfigFieldMap{}
			for i := 0; i < md.Fields().Len(); i++ {
				fd := md.Fields().Get(i)
				fields[string(fd.Name())] = &graphql.InputObjectFieldConfig{Type: b.input(fd), Description: transcode.Comment(fd)}
			}
			return fields
		}),
	})
	b.in[md.FullName()] = o
	return o
}

// args returns the arguments of a field: the top-level fields of the request message.
func (b *gqlBuilder) args(md protoreflect.MessageDescriptor) graphql.FieldConfigArgument {
	args := graphql.FieldConfigArgument{}
	for i := 0; i < md.Fields().Len(); i++ {
		fd := md.Fields().Get(i)
		args[string(fd.Name())] = &graphql.ArgumentConfig{Type: b.input(fd), Description: transcode.Comment(fd)}
	}
	return args
}
