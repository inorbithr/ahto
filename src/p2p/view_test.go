package p2p

import (
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
)

// Both membership logs answer the gater's one question the same way: a live admission, an
// expired one, a revoked one, and a peer the log does not name.
func TestMemberViewBothLogs(t *testing.T) {
	live, expired, revoked, unknown := randomID(t), randomID(t), randomID(t), randomID(t)
	past, future := time.Now().Add(-time.Hour), time.Now().Add(time.Hour)

	key, _, v1 := testMeshCA(t)
	for _, a := range []struct {
		id  peer.ID
		exp time.Time
	}{{live, future}, {expired, past}, {revoked, future}} {
		if _, err := v1.Add(key, Entry{Action: ActAdmit, Peer: a.id.String(), Name: "n-" + a.id.String()[:6], Expires: a.exp}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := v1.Add(key, Entry{Action: ActRevoke, Peer: revoked.String()}); err != nil {
		t.Fatal(err)
	}

	f := newV2(t)
	f.add(t, f.admin, Draft{Kind: KindAdmit, Expires: uint64(future.Unix()), F: [][]byte{[]byte(live), []byte("n"), nil}})
	f.add(t, f.admin, Draft{Kind: KindAdmit, Expires: uint64(past.Unix()), F: [][]byte{[]byte(expired), []byte("n"), nil}})
	adm := f.add(t, f.admin, Draft{Kind: KindAdmit, Expires: uint64(future.Unix()), F: [][]byte{[]byte(revoked), []byte("n"), nil}})
	f.add(t, f.admin, Draft{Kind: KindRevokeNode, F: [][]byte{[]byte(revoked), hashOf(adm)}})

	for name, v := range map[string]memberView{"v1": v1, "v2": f.log} {
		for _, c := range []struct {
			what        string
			id          peer.ID
			live, named bool
		}{
			{"live", live, true, true},
			{"expired", expired, false, true},
			{"revoked", revoked, false, true},
			{"unknown", unknown, false, false},
		} {
			_, gotLive, gotNamed := v.admits(c.id, time.Now())
			if gotLive != c.live || gotNamed != c.named {
				t.Errorf("%s %s: live %v named %v; want %v %v", name, c.what, gotLive, gotNamed, c.live, c.named)
			}
		}
	}
}
