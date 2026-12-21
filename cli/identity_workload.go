package cli

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	ucli "github.com/urfave/cli/v3"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/p2p"
)

// identityAdmitWorkloadCommand is the command line of the AdmitWorkload call: it admits a
// node by peer id with one or several transport roles, and with --replace changes the
// roles of one that is admitted.
func identityAdmitWorkloadCommand() *ucli.Command {
	return &ucli.Command{
		Name:      "admit-workload",
		Usage:     "admit a node to a v2 network with transport roles, or change the roles of one that is admitted",
		ArgsUsage: "<peer id>",
		Description: "Calls AdmitWorkload as this node's owner over loopback, as `ahto identity add-key` does, so it runs " +
			"where the gateway is. `--role` repeats: `--role bootstrap --role relay --role member` makes a public relay node " +
			"(member when none is given; client cannot be combined). The node holds no role until it is granted one. " +
			"`--replace` changes the roles of a node that is admitted: it writes the revoke of the admission and the admit " +
			"with the new roles under the same name and expiry, and writes its role grants again. Other peers see a brief revoke, so live connections to that node may drop.",
		Flags: []ucli.Flag{listenFlag,
			&ucli.StringFlag{Name: "name", Usage: "a label for the node (with --replace, empty keeps the current one)"},
			&ucli.StringSliceFlag{Name: "role", Usage: "member, bootstrap, relay or client; repeat for several (default member)"},
			&ucli.BoolFlag{Name: "replace", Usage: "change the roles of a node that is admitted (other peers see a brief revoke, so live connections to that node may drop)"},
		},
		Action: identityAdmitWorkload,
	}
}

func identityAdmitWorkload(ctx context.Context, cmd *ucli.Command) error {
	if cmd.Args().Len() != 1 {
		return fmt.Errorf("identity admit-workload: give one peer id")
	}
	req := &identityv1.AdmitWorkloadRequest{PeerId: cmd.Args().First(), Name: cmd.String("name"), Replace: cmd.Bool("replace")}
	for _, r := range cmd.StringSlice("role") {
		v, ok := identityv1.TransportRole_value["TRANSPORT_ROLE_"+strings.ToUpper(r)]
		if !ok || v == 0 {
			return fmt.Errorf("identity admit-workload: --role %q is not one of %s", r, strings.Join(p2p.Roles, ", "))
		}
		req.TransportRoles = append(req.TransportRoles, identityv1.TransportRole(v))
	}
	base, err := gatewayBase(ctx, cmd)
	if err != nil {
		return err
	}
	session, err := ownerSession(ctx, base)
	if err != nil {
		return err
	}
	var res identityv1.AdmitWorkloadResponse
	_, err = callProto(ctx, http.MethodPost, base+"/v1/identity/workloads", session, req, &res)
	if rerr := endSession(ctx, base, session); rerr != nil && err == nil {
		err = rerr
	}
	if err != nil {
		return fmt.Errorf("identity admit-workload: %w", err)
	}
	roles := make([]string, 0, len(res.GetWorkload().GetTransportRoles()))
	for _, r := range res.GetWorkload().GetTransportRoles() {
		roles = append(roles, strings.ToLower(strings.TrimPrefix(r.String(), "TRANSPORT_ROLE_")))
	}
	_, err = fmt.Fprintf(cmd.Writer, "workload %s (%s): roles %s\n", res.GetWorkload().GetPeerId(), res.GetWorkload().GetName(), strings.Join(roles, ","))
	return err
}
