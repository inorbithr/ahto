package function

import (
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	functionv1 "github.com/0x19/ahto/src/pb/ahto/function/v1"
	"github.com/0x19/ahto/src/protocol"
)

// SurfaceUpload is the name of the upload surface under protocol.surfaces.
const SurfaceUpload = "function-upload"

// maxManifestBytes is the largest function.yaml the upload surface reads.
const maxManifestBytes = 1 << 20

// Surfaces returns the upload surface. It sits on the route of Add, POST /v1/functions,
// and takes a multipart/form-data body with the parts "manifest" (function.yaml),
// "module" (the WebAssembly file) and, if wanted, "replace" ("true"). A module may be up
// to MaxModuleBytes, past the gateway's protocol.MaxBodyBytes. It calls Add through the
// gateway, so the allow and deny lists, the timeout and the log line still hold. Every
// other request, a JSON Add among them, goes to the REST surface.
func (s *Server) Surfaces() []protocol.Surface {
	return []protocol.Surface{protocol.NewSurface(SurfaceUpload, "/v1/functions", func(g *protocol.Gateway) http.Handler {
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
	})}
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
