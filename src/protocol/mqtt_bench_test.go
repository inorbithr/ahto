package protocol

import (
	"testing"

	"github.com/mochi-mqtt/server/v2/packets"
)

// BenchmarkMQTTCall is one unary call over an open MQTT connection and its answer.
func BenchmarkMQTTCall(b *testing.B) {
	_, url := serveWith(b, Settings{}, Options{})
	write, read := mqttClient(b, url, "bench")
	write(packets.Packet{FixedHeader: packets.FixedHeader{Type: packets.Subscribe, Qos: 1}, PacketID: 1, Filters: packets.Subscriptions{{Filter: "rpc/+/reply"}}})
	read(packets.Suback)
	b.ReportAllocs()
	for b.Loop() {
		write(packets.Packet{FixedHeader: packets.FixedHeader{Type: packets.Publish}, TopicName: "rpc/base.Ping", Payload: []byte(`{"message":"hi"}`)})
		read(packets.Publish)
	}
}
