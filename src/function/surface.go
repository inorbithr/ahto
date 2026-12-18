package function

import (
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
	"github.com/inorbithr/ahto/src/adapters/arrow"
	"github.com/inorbithr/ahto/src/protocol"
)

// SurfaceArrow is the name of the Arrow surface of built-ins under protocol.surfaces.
const SurfaceArrow = "function-arrow"

// arrowPath is where the Arrow surface of built-ins sits.
const arrowPath = "/arrow/fn/v1/"

// SurfaceUpload is the name of the upload surface under protocol.surfaces.
const SurfaceUpload = "function-upload"

// maxManifestBytes is the largest function.yaml the upload surface reads.
const maxManifestBytes = 1 << 20

// Surfaces returns the upload surface and the Arrow surface of built-ins. It sits on the route of Add, POST /v1/functions,
// and takes a multipart/form-data body with the parts "manifest" (function.yaml),
// "module" (the WebAssembly file) and, if wanted, "replace" ("true"). A module may be up
// to MaxModuleBytes, past the gateway's protocol.MaxBodyBytes. It calls Add through the
// gateway, so the allow and deny lists, the timeout and the log line still hold. Every
// other request, a JSON Add among them, goes to the REST surface.
func (s *Server) Surfaces() []protocol.Surface {
	return []protocol.Surface{protocol.NewInvokingSurface(SurfaceUpload, "/v1/functions", func(g *protocol.Gateway) http.Handler {
		rest := g.RESTHandler()
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if r.Method != http.MethodPost || media != "multipart/form-data" {
				rest.ServeHTTP(w, r)
				return
			}
			out, err := upload(w, r, g)
			if err != nil {
				p := protocol.FromError(err)
				var tooLarge *http.MaxBytesError
				if errors.As(err, &tooLarge) {
					// As the REST surface answers a body that is too large.
					p = protocol.FromError(status.Error(codes.InvalidArgument, ""))
					p.Status, p.Message = http.StatusRequestEntityTooLarge, fmt.Sprintf("the body is larger than %d bytes", tooLarge.Limit)
				}
				p.Write(w)
				return
			}
			protocol.WriteJSON(w, http.StatusOK, out)
		})
	}), protocol.NewRoutedSurface(SurfaceArrow, arrowPath, arrowRoute, func(*protocol.Gateway) http.Handler { return http.HandlerFunc(s.arrow) })}
}

// upload reads the parts of a multipart Add and calls Add.
func upload(w http.ResponseWriter, r *http.Request, g *protocol.Gateway) ([]byte, error) {
	rpc, ok := g.Lookup(Name + "_add")
	if !ok {
		return nil, status.Error(codes.Unavailable, "the function service is not loaded")
	}
	r.Body = http.MaxBytesReader(w, r.Body, MaxModuleBytes+2*maxManifestBytes)
	mr, err := r.MultipartReader()
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	req := &functionv1.AddRequest{}
	up := &functionv1.Upload{}
	for {
		p, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, readErr(err)
		}
		switch p.FormName() {
		case "manifest":
			up.Manifest, err = readPart(p, "manifest", maxManifestBytes)
		case "module":
			up.Module, err = readPart(p, "module", MaxModuleBytes)
		case "replace":
			var v []byte
			if v, err = readPart(p, "replace", 16); err == nil {
				req.Replace, err = strconv.ParseBool(string(v))
				if err != nil {
					err = status.Errorf(codes.InvalidArgument, "replace is %q, not true or false", v)
				}
			}
		default:
			err = status.Errorf(codes.InvalidArgument, "unknown part %q: send manifest, module and replace", p.FormName())
		}
		_ = p.Close()
		if err != nil {
			return nil, err
		}
	}
	if len(up.Manifest) == 0 || len(up.Module) == 0 {
		return nil, status.Error(codes.InvalidArgument, "send the parts manifest and module")
	}
	req.Source = &functionv1.AddRequest_Upload{Upload: up}
	return g.Call(r.Context(), SurfaceUpload, rpc, req)
}

// readPart reads a part of at most limit bytes.
func readPart(p io.Reader, name string, limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(p, limit+1))
	if err != nil {
		return nil, readErr(err)
	}
	if int64(len(b)) > limit {
		return nil, status.Errorf(codes.InvalidArgument, "the %s is more than %d bytes", name, limit)
	}
	return b, nil
}

// readErr is a body that cannot be read: too large (kept as it is, for a 413), or not
// valid multipart.
func readErr(err error) error {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return err
	}
	return status.Error(codes.InvalidArgument, err.Error())
}

// arrowName is the function a /arrow/fn path names, the handler seeing <function>, with or
// without the leading slash.
func arrowName(r *http.Request) (string, error) {
	name, err := url.PathUnescape(strings.Trim(r.URL.EscapedPath(), "/"))
	if err != nil || name == "" || strings.Contains(name, "/") {
		return "", status.Error(codes.NotFound, "the path is not "+arrowPath+"<function>")
	}
	return name, nil
}

// arrowRoute is the rpc an Arrow request runs, Call of the function on the repository it
// names, which the gateway authorizes as it does any other Call.
func arrowRoute(r *http.Request) (string, proto.Message, error) {
	name, err := arrowName(r)
	if err != nil {
		return "", nil, err
	}
	return Name + ".Call", &functionv1.CallRequest{Name: name, Repository: r.URL.Query().Get("repository")}, nil
}

// arrow streams every row of a built-in as an Arrow IPC stream, with no MaxBuiltinRows
// cap: GET /arrow/fn/v1/<name>?repository=<repo>&commit=<id>&<arg>=<value>... Every
// query parameter but repository and commit is an arg. A run is recorded as a Call's.
func (s *Server) arrow(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		protocol.Problem{Status: http.StatusMethodNotAllowed, Code: "method_not_allowed", Message: "the route does not take " + r.Method}.Write(w)
		return
	}
	name, err := arrowName(r)
	if err != nil {
		protocol.FromError(err).Write(w)
		return
	}
	q := r.URL.Query()
	repository := q.Get("repository")
	if m, ok := protocol.Authorized(r.Context()).(*functionv1.CallRequest); ok {
		// With sign-in on the repository is the one the grant was checked for.
		repository = m.GetRepository()
	}
	args := map[string]string{}
	for k, v := range q {
		if k != "repository" && k != "commit" && len(v) > 0 {
			args[k] = v[len(v)-1]
		}
	}
	rows, err := s.Stream(r.Context(), name, repository, q.Get("commit"), args)
	if err != nil {
		protocol.FromError(err).Write(w)
		return
	}
	defer rows.Release()
	w.Header().Set("Content-Type", arrow.ContentType)
	w.Header().Set("Cache-Control", "no-store")
	cw := &wroteWriter{ResponseWriter: w}
	if _, err := arrow.WriteIPC(cw, rows); err != nil {
		if !cw.wrote {
			protocol.FromError(builtinError(r.Context(), err)).Write(w)
			return
		}
		// The status and some bytes are sent: the client sees a stream cut short.
		s.opts.Logger.Warn().Err(err).Str("function", name).Msg("function: an Arrow stream failed after it started")
	}
}

// wroteWriter notes whether anything was written, so an error before the first byte
// can still be a problem answer.
type wroteWriter struct {
	http.ResponseWriter
	wrote bool
}

func (w *wroteWriter) Write(b []byte) (int, error) {
	w.wrote = true
	return w.ResponseWriter.Write(b)
}

func (w *wroteWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
