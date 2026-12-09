package peeruid

import (
	"net"
	"os"
	"runtime"
	"testing"
)

// TestOfFindsTheClientOfALoopbackConnection proves the server's view of a peer address
// maps to the uid of the client socket, here this very process, over IPv4 and IPv6.
func TestOfFindsTheClientOfALoopbackConnection(t *testing.T) {
	if runtime.GOOS != "linux" {
		if _, ok := Of("127.0.0.1:1"); ok {
			t.Fatal("Of knows a uid off Linux")
		}
		t.Skip("Linux only")
	}
	for _, host := range []string{"127.0.0.1", "[::1]"} {
		ln, err := net.Listen("tcp", host+":0")
		if err != nil {
			t.Logf("%s: %v", host, err)
			continue
		}
		accepted := make(chan net.Conn, 1)
		go func() { c, _ := ln.Accept(); accepted <- c }()
		cl, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		srv := <-accepted
		uid, ok := Of(srv.RemoteAddr().String())
		if !ok || int(uid) != os.Geteuid() {
			t.Errorf("%s: uid %d ok %v, want %d", host, uid, ok, os.Geteuid())
		}
		if _, ok := Of("127.0.0.1:1"); ok {
			t.Errorf("an address nobody holds was found")
		}
		_ = cl.Close()
		_ = srv.Close()
		_ = ln.Close()
	}
	if _, ok := Of("not an address"); ok {
		t.Error("a bad address was found")
	}
}
