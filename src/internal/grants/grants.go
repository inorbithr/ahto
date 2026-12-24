// Package grants is the one table of what a caller must hold to call an rpc
// (atlas/rfc/0047, P1): the grant's name, its bit in a grant's role set in the membership
// log, and the (ahto.options.v1.needs) value an rpc declares. The protocol package spells
// names from it, the identity package reads the bits and the write needs from it, and the
// docs are generated from it, so no other file spells a bit or a name.
package grants

import (
	optionsv1 "github.com/inorbithr/ahto/sdk/go/ahto/options/v1"
)

// The bits of a grant's role set (p2p.RoleSet is a uint32). 7 to 15 are kept for ahto's later
// grants and 16 to 31 for a network's own method table.
const (
	Admin        uint32 = 1 << 0 // network.admin: may call everything; the log keeps one live admin
	Read         uint32 = 1 << 1 // read: reads, and its own sessions and credentials
	TasksWrite   uint32 = 1 << 2 // tasks.write: the writes of TaskService
	SourceWrite  uint32 = 1 << 3 // source.write: adding and syncing repositories, functions, feeds
	RunsDispatch uint32 = 1 << 4 // runs.dispatch: starting an agent run, and reading its own runs
	NetworkRead  uint32 = 1 << 5 // network.read: the four listing calls of P2PService (networks, self, peers, members)
	PhoneLink    uint32 = 1 << 6 // phone.link: the calls of PhoneLinkService and PictureService
)

// Row is one need. Bit is the grant's bit in the log, 0 for a need that is not a grant
// (public, session) and for a grant this node does not serve yet, which only network.admin
// meets. Write says a holder of the grant may change state, so the grant is
// met by its bit alone (and admin) and an allowed call is journaled; read is met by read.
type Row struct {
	Name  string
	Bit   uint32
	Need  optionsv1.Need
	Write bool
}

// Table is every need, grants first in the order a list of them is shown.
var Table = []Row{
	{"network.admin", Admin, optionsv1.Need_NEED_ADMIN, false},
	{"read", Read, optionsv1.Need_NEED_READ, false},
	{"network.read", NetworkRead, optionsv1.Need_NEED_NETWORK_READ, false},
	{"phone.link", PhoneLink, optionsv1.Need_NEED_PHONE_LINK, true},
	{"tasks.write", TasksWrite, optionsv1.Need_NEED_TASKS_WRITE, true},
	{"source.write", SourceWrite, optionsv1.Need_NEED_SOURCE_WRITE, true},
	{"runs.dispatch", RunsDispatch, optionsv1.Need_NEED_RUNS_DISPATCH, true},
	{"public", 0, optionsv1.Need_NEED_PUBLIC, false},
	{"session", 0, optionsv1.Need_NEED_SESSION, false},
}

// ByNeed is the row of need n; false for NEED_UNSPECIFIED and a value the table lacks.
func ByNeed(n optionsv1.Need) (Row, bool) {
	for _, r := range Table {
		if r.Need == n {
			return r, true
		}
	}
	return Row{}, false
}

// ByName is the grant row named name (a need with no bit is not a grant).
func ByName(name string) (Row, bool) {
	for _, r := range Table {
		if r.Bit != 0 && r.Name == name {
			return r, true
		}
	}
	return Row{}, false
}

// NeedName is the name of need n as the API, the refusal text and the docs spell it; ""
// for a need the table lacks.
func NeedName(n optionsv1.Need) string {
	r, _ := ByNeed(n)
	return r.Name
}
