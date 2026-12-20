package mqtt

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/eclipse/paho.golang/packets"
	"github.com/eclipse/paho.golang/paho"

	"pipej/internal/config"
)

const (
	writeTimeout = time.Second
	opTimeout    = 2 * time.Second
	dialTimeout  = 4 * time.Second
)

var (
	errConnect = errors.New("MQTT connection unavailable")
	errTLS     = errors.New("MQTT TLS handshake or verification failed")
	errLost    = errors.New("MQTT session lost")
)

type writeBoundConn struct {
	net.Conn
	socket net.Conn
}

func (c writeBoundConn) Write(data []byte) (int, error) {
	if err := c.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
		return 0, err
	}
	return c.Conn.Write(data)
}

func (c writeBoundConn) Close() error { return c.socket.Close() }

type connection struct {
	client *paho.Client
	socket net.Conn
	birth  chan struct{}
}

// Probe opens and closes one clean session using a separate client ID and no Will or subscriptions.
func Probe(ctx context.Context, broker config.Broker) error {
	var id [6]byte
	if _, err := rand.Read(id[:]); err != nil {
		return errors.New("cannot generate MQTT probe client ID")
	}
	conn, err := open(ctx, broker, Layout{ClientID: "pipejprobe" + hex.EncodeToString(id[:])})
	if err != nil {
		return err
	}
	conn.close(true)
	return nil
}

func open(ctx context.Context, broker config.Broker, layout Layout) (*connection, error) {
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	socket, err := (&net.Dialer{}).DialContext(ctx, "tcp", broker.Address)
	if err != nil {
		return nil, errConnect
	}
	sock := socket
	if broker.TLS != nil {
		secured := tls.Client(socket, broker.TLS)
		if err := secured.HandshakeContext(ctx); err != nil {
			socket.Close()
			return nil, errTLS
		}
		sock = secured
	}
	conn := &connection{socket: socket, birth: make(chan struct{}, 1)}
	conn.client = paho.NewClient(paho.ClientConfig{
		Conn:          packets.NewThreadSafeConn(writeBoundConn{Conn: sock, socket: socket}),
		PacketTimeout: opTimeout,
		OnPublishReceived: []func(paho.PublishReceived) (bool, error){func(message paho.PublishReceived) (bool, error) {
			p := message.Packet
			if layout.StatusTopic != "" && p.Topic == layout.StatusTopic && bytes.Equal(p.Payload, []byte("online")) {
				select {
				case conn.birth <- struct{}{}:
				default:
				}
			}
			return true, nil
		}},
	})
	maxPacket, one, zero := uint32(16<<10), uint16(1), uint32(0)
	connect := &paho.Connect{
		ClientID: layout.ClientID, CleanStart: true, KeepAlive: 10,
		Username: broker.Username, Password: broker.Password,
		UsernameFlag: broker.Username != "", PasswordFlag: len(broker.Password) != 0,
		Properties: &paho.ConnectProperties{
			SessionExpiryInterval: &zero, ReceiveMaximum: &one, MaximumPacketSize: &maxPacket,
		},
	}
	if layout.SnapshotTopic != "" {
		expiry := uint32(1)
		connect.WillMessage = &paho.WillMessage{Topic: layout.SnapshotTopic, QoS: 1, Payload: layout.will}
		connect.WillProperties = &paho.WillProperties{MessageExpiry: &expiry}
	}
	ack, err := conn.client.Connect(ctx, connect)
	if err != nil {
		socket.Close()
		if ack != nil {
			detail := fmt.Sprintf("0x%02x", ack.ReasonCode)
			switch ack.ReasonCode {
			case packets.ConnackBadUsernameOrPassword:
				detail += ": bad username or password"
			case packets.ConnackNotAuthorized:
				detail += ": not authorized"
			}
			return nil, fmt.Errorf("MQTT CONNECT rejected (%s)", detail)
		}
		return nil, errConnect
	}
	if ack.SessionPresent || ack.Properties != nil && ack.Properties.SessionExpiryInterval != nil && *ack.Properties.SessionExpiryInterval != 0 {
		conn.close(false)
		return nil, errors.New("MQTT broker did not establish a clean, nonpersistent session")
	}
	if layout.StatusTopic != "" {
		sub, err := conn.client.Subscribe(ctx, &paho.Subscribe{Subscriptions: []paho.SubscribeOptions{{
			Topic: layout.StatusTopic, QoS: 0, RetainHandling: packets.RetainDoNotSend,
		}}})
		if err != nil || sub == nil || len(sub.Reasons) != 1 || sub.Reasons[0] != 0 {
			conn.close(false)
			return nil, errors.New("MQTT HA status subscription rejected or timed out")
		}
	}
	return conn, nil
}

func (c *connection) publish(ctx context.Context, topic string, retain bool, payload []byte) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	p := &paho.Publish{Topic: topic, QoS: 1, Retain: retain, Payload: payload}
	if !retain {
		expiry := uint32(1)
		p.Properties = &paho.PublishProperties{MessageExpiry: &expiry}
	}
	ack, err := c.client.Publish(ctx, p)
	if ack != nil && ack.ReasonCode >= 0x80 {
		return fmt.Errorf("MQTT PUBLISH rejected (0x%02x)", ack.ReasonCode)
	}
	if err != nil || ack == nil {
		return errors.New("MQTT publish unacknowledged")
	}
	return nil
}

func (c *connection) done() <-chan struct{}   { return c.client.Done() }
func (c *connection) births() <-chan struct{} { return c.birth }

func (c *connection) close(graceful bool) {
	if graceful {
		_ = c.client.Disconnect(&paho.Disconnect{})
	} else {
		_ = c.socket.Close()
		<-c.client.Done()
	}
}
