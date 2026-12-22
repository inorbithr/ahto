package task

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	artifactv1 "github.com/inorbithr/ahto/sdk/go/ahto/artifact/v1"
	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// MCPImageMax is the largest raster image the artifact tools send as MCP image content:
// 1 MiB (RFC 0066, Revision 1). A larger one, and every other blob, is described in text.
const MCPImageMax = 1 << 20

func (a *ArtifactServer) PutBlob(ctx context.Context, req *artifactv1.PutBlobRequest) (*artifactv1.PutBlobResponse, error) {
	st, err := a.store()
	if err != nil {
		return nil, err
	}
	p, err := st.PutBlob(ctx, req.GetProject(), req.GetSha256(), req.GetMediaType(), req.GetBytes(), req.GetOffset(), req.GetData())
	if err != nil {
		return nil, err
	}
	return &artifactv1.PutBlobResponse{Sha256: p.SHA256, Received: p.Received, Complete: p.Complete}, nil
}

func (a *ArtifactServer) GetBlob(ctx context.Context, req *artifactv1.GetBlobRequest) (*artifactv1.GetBlobResponse, error) {
	st, err := a.store()
	if err != nil {
		return nil, err
	}
	r, err := st.GetBlob(ctx, req.GetSha256(), req.GetOffset(), req.GetLength(), a.s.fullRoles(ctx))
	if err != nil {
		return nil, err
	}
	return &artifactv1.GetBlobResponse{Sha256: r.SHA256, MediaType: r.MediaType, Bytes: r.Bytes, Offset: r.Offset, Data: r.Data, Disposition: "attachment"}, nil
}

// MCPResult is protocol.Options.MCPResult for the artifact tools. The artifact get tool of an
// image artifact adds its newest version's image as MCP image content when that is a raster
// type of at most MCPImageMax bytes; the blob read tool never sends bytes in its text, only
// the same image part when the whole blob is a bounded raster. Everything else is text.
func (a *ArtifactServer) MCPResult(ctx context.Context, rpc *transcode.Rpc, raw []byte) ([]byte, []mcp.Content) {
	switch rpc.FullMethod() {
	case artifactv1.ArtifactService_GetBlob_FullMethodName:
		return a.blobAnswer(raw)
	case artifactv1.ArtifactService_GetArtifact_FullMethodName:
		return raw, a.headImage(ctx, raw)
	}
	return raw, nil
}

// blobAnswer drops data from the text of a blob read; a whole bounded raster goes as an image part.
func (a *ArtifactServer) blobAnswer(raw []byte) ([]byte, []mcp.Content) {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return raw, nil
	}
	var h struct { // the JSON of a message writes an int64 as a string
		MediaType     string `json:"media_type"`
		Bytes, Offset int64  `json:",string"`
		Data          []byte `json:"data"`
	}
	_ = json.Unmarshal(raw, &h)
	delete(m, "data")
	var extra []mcp.Content
	if h.Offset == 0 && int64(len(h.Data)) == h.Bytes && h.Bytes <= MCPImageMax && slices.Contains(rasterTypes, h.MediaType) {
		extra = []mcp.Content{&mcp.ImageContent{Data: h.Data, MIMEType: h.MediaType}}
		m["image"] = json.RawMessage(`true`)
	} else {
		m["data_omitted"] = json.RawMessage(`true`)
	}
	out, err := json.Marshal(m)
	if err != nil {
		return raw, nil
	}
	return out, extra
}

// headImage is the image content of an image artifact's newest version, nil when there is none to send.
func (a *ArtifactServer) headImage(ctx context.Context, raw []byte) []mcp.Content {
	var ans struct {
		Artifact struct {
			Kind  string   `json:"kind"`
			Heads []string `json:"heads"`
		} `json:"artifact"`
	}
	if json.Unmarshal(raw, &ans) != nil || ans.Artifact.Kind != "image" || len(ans.Artifact.Heads) == 0 {
		return nil
	}
	st, err := a.store()
	if err != nil {
		return nil
	}
	var body []byte
	if st.db.QueryRowContext(ctx, `SELECT CAST(body AS VARCHAR) FROM artifact_versions WHERE id = ? AND body_kind = 'blob'`, ans.Artifact.Heads[len(ans.Artifact.Heads)-1]).Scan(&body) != nil {
		return nil
	}
	var ref BlobRef
	if json.Unmarshal(bytes.TrimSpace(body), &ref) != nil || ref.Bytes > MCPImageMax || !slices.Contains(rasterTypes, ref.MediaType) {
		return nil
	}
	if a.s.mayBlob != nil && !a.s.mayBlob(ctx, ref.SHA256) {
		return nil
	}
	r, err := st.GetBlob(ctx, ref.SHA256, 0, ref.Bytes, a.s.fullRoles(ctx))
	if err != nil || int64(len(r.Data)) != ref.Bytes {
		return nil
	}
	return []mcp.Content{&mcp.ImageContent{Data: r.Data, MIMEType: ref.MediaType}}
}
