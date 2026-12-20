package mqtt

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/eclipse/paho.golang/packets"

	"pipej/internal/config"
)

func TestProbeOnlyConnectsAndDisconnects(t *testing.T) {
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	deadline := time.Now().Add(4 * time.Second)
	if err := listener.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	server := make(chan error, 1)
	go func() { server <- inspectProbe(listener, deadline) }()
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	if err := Probe(ctx, config.Broker{Address: listener.Addr().String()}); err != nil {
		t.Fatal(err)
	}
	if err := <-server; err != nil {
		t.Fatal(err)
	}
}

func inspectProbe(listener *net.TCPListener, deadline time.Time) error {
	conn, err := listener.Accept()
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.SetDeadline(deadline); err != nil {
		return err
	}
	packet, err := packets.ReadPacket(conn)
	if err != nil {
		return err
	}
	connect, ok := packet.Content.(*packets.Connect)
	if !ok || !connect.CleanStart || connect.WillFlag || !strings.HasPrefix(connect.ClientID, "pipejprobe") ||
		connect.Properties == nil || connect.Properties.SessionExpiryInterval == nil || *connect.Properties.SessionExpiryInterval != 0 {
		return errors.New("expected clean probe CONNECT with no Will and a dedicated client ID")
	}
	ack := packets.Connack{Properties: &packets.Properties{}}
	if _, err := ack.WriteTo(conn); err != nil {
		return err
	}
	packet, err = packets.ReadPacket(conn)
	if err != nil {
		return err
	}
	if _, ok := packet.Content.(*packets.Disconnect); !ok {
		return fmt.Errorf("expected DISCONNECT, got packet type %T", packet.Content)
	}
	return nil
}
