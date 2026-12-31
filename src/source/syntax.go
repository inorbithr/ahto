package source

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/parse"
	"github.com/inorbithr/ahto/src/query"
)

// maxSyntaxNodes is the most nodes in an answer of GetSyntax. The gateway carries answers of up to 4 MiB
// (protocol.MaxBodyBytes) and a node takes 14 bytes or more, so a larger tree never reached a caller; without this
// it was still read, built and written out before it was refused.
const maxSyntaxNodes = 300_000

// GetSyntax returns the syntax tree of a source file at a commit, in any language ahto
// parses: from syntax_nodes when ahto parse stored the blob's nodes, else parsed now from
// the bytes of the mirror (atlas/rfc/0004), up to lake.parse.max_bytes as in ahto parse. The tree is cached by blob as well, so every
// path and commit that holds the same blob shares one copy of its nodes.
func (s *Server) GetSyntax(ctx context.Context, req *sourcev1.GetSyntaxRequest) (*sourcev1.GetSyntaxResponse, error) {
	return cached(ctx, s, "GetSyntax", req.GetRepo(), req, func(st *state, r *query.Repo) (*sourcev1.GetSyntaxResponse, error) {
		commit, err := commitArg(ctx, r, req.GetCommit())
		if err != nil {
			return nil, err
		}
		o, err := r.Lookup(ctx, commit, req.GetPath())
		if err != nil {
			return nil, err
		}
		if o.Kind != "file" && o.Kind != "exec" {
			return nil, status.Errorf(codes.InvalidArgument, "%s at %s is a %s, not a file", o.Path, commit, o.Kind)
		}
		lang := parse.LanguageOf(o.Path)
		if lang == "" {
			return nil, status.Errorf(codes.FailedPrecondition, "%s is not in a language ahto parses (%s)", o.Path, strings.Join(parse.Languages(), ", "))
		}
		key := "GetSyntax\x00blob\x00" + st.version(r.Row.RepoID) + "\x00" + lang + "\x00" + o.OID
		tree, ok := st.cache.get(key)
		if !ok {
			done, err := s.place(ctx, s.syntax, false)
			if err != nil {
				return nil, err
			}
			defer done()
			tree, ok = st.cache.get(key) // the call before this one may have read it
		}
		if !ok {
			syn, err := parse.Load(ctx, st.engine, o.OID, lang, s.syntaxNodes, s.placeWait, func() ([]byte, error) {
				return s.blobUpTo(ctx, r.Row.RepoID, git.OID(o.OID), s.settings.Parse.MaxBytes)
			})
			if tooLarge := (*git.TooLargeError)(nil); errors.As(err, &tooLarge) {
				return nil, status.Errorf(codes.FailedPrecondition, "%s has %d bytes; ahto parses files of at most %d (lake.parse.max_bytes)", o.Path, tooLarge.Size, tooLarge.Most)
			}
			if many := (*parse.TooManyNodesError)(nil); errors.As(err, &many) {
				st.cache.add(key, many) // the next caller is told so without another parse
				return nil, status.Errorf(codes.FailedPrecondition, "%s: %v", o.Path, many)
			}
			if errors.Is(err, parse.ErrBusy) {
				err = errReadBusy
			}
			if err != nil {
				return nil, err
			}
			tree = syntaxTree(o.OID, lang, syn)
			st.cache.add(key, tree)
		}
		if many, ok := tree.(*parse.TooManyNodesError); ok {
			return nil, status.Errorf(codes.FailedPrecondition, "%s: %v", o.Path, many)
		}
		t := tree.(*sourcev1.GetSyntaxResponse)
		return &sourcev1.GetSyntaxResponse{
			Commit: string(commit), Path: o.Path, Blob: t.GetBlob(), Language: t.GetLanguage(), Parser: t.GetParser(),
			Status: t.GetStatus(), Error: t.GetError(), Stored: t.GetStored(), Nodes: t.GetNodes(),
		}, nil
	})
}

// syntaxTree is the answer of GetSyntax for blob without its commit and path.
func syntaxTree(blob, lang string, syn *parse.Syntax) *sourcev1.GetSyntaxResponse {
	out := &sourcev1.GetSyntaxResponse{
		Blob: blob, Language: lang, Parser: syn.Parser, Status: syn.Status, Error: syn.Error,
		Stored: syn.Stored, Nodes: make([]*sourcev1.SyntaxNode, len(syn.Nodes)),
	}
	for i, n := range syn.Nodes {
		sn := &sourcev1.SyntaxNode{Kind: n.Kind, Parent: n.Parent, Depth: n.Depth, Start: n.Start, End: n.End}
		if utf8.ValidString(n.Name) {
			sn.Name = n.Name
		} else {
			sn.NameRaw = []byte(n.Name)
		}
		out.Nodes[i] = sn
	}
	return out
}
