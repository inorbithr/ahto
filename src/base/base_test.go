package base

import (
	"testing"
	"time"

	basev1 "github.com/0x19/ahto/src/pb/ahto/base/v1"
)

func TestUnary(t *testing.T) {
	at := time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC)
	s := &Service{Version: "1.2.3", Environment: "development", Now: func() time.Time { return at },
		Backends: func() []*basev1.Backend { return []*basev1.Backend{{Name: "base", Ready: true}} }}

	ping, err := s.Ping(t.Context(), &basev1.PingRequest{Message: "hi"})
	if err != nil || ping.GetMessage() != "hi" || ping.GetTime() != "2026-11-23T10:00:00Z" {
		t.Errorf("ping: %v, %v", ping, err)
	}
	info, err := s.GetInfo(t.Context(), &basev1.GetInfoRequest{})
	if err != nil || info.GetVersion() != "1.2.3" || info.GetEnvironment() != "development" {
		t.Errorf("info: %v, %v", info, err)
	}
	list, err := s.ListServices(t.Context(), &basev1.ListServicesRequest{})
	if err != nil || len(list.GetBackends()) != 1 {
		t.Errorf("services: %v, %v", list, err)
	}
}
