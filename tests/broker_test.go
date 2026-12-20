package tests

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eclipse/paho.golang/packets"
	"github.com/eclipse/paho.golang/paho"
)

const (
	genericID = "07ca2b00517f4ea779533e26"
	asmondID  = "07ca2b00517f4ea779533e27"
	haStatus  = "ha_fixture/status"
)

func snapshotTopic(id string) string { return "pipej/v1/mock/" + id + "/snapshot" }
func discoveryTopic(id string) string {
	return "ha_fixture/device/pipej_mock_" + id + "/config"
}

type tools struct {
	broker, passwd, bridge string
}

func testTools(t *testing.T) tools {
	t.Helper()
	v := tools{os.Getenv("PIPEJ_TEST_MOSQUITTO"), os.Getenv("PIPEJ_TEST_PASSWD"), os.Getenv("PIPEJ_TEST_BINARY")}
	if v.broker == "" && v.passwd == "" && v.bridge == "" {
		t.Skip("set the three PIPEJ_TEST_* paths to run disposable broker tests")
	}
	for _, path := range []string{v.broker, v.passwd, v.bridge} {
		info, err := os.Stat(path)
		if !filepath.IsAbs(path) || err != nil || !info.Mode().IsRegular() {
			t.Fatal("test executables require absolute paths to files")
		}
	}
	return v
}

type limitedLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *limitedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if n := 65536 - l.b.Len(); n > 0 {
		l.b.Write(p[:min(n, len(p))])
	}
	return len(p), nil
}

func (l *limitedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

type child struct {
	cmd   *exec.Cmd
	log   *limitedLog
	input io.WriteCloser
	done  chan struct{}
	err   error
}

func startChild(t *testing.T, path string, args ...string) *child {
	t.Helper()
	return startChildWithHome(t, t.TempDir(), path, args...)
}

func startChildWithHome(t *testing.T, home, path string, args ...string) *child {
	t.Helper()
	c := &child{cmd: exec.Command(path, args...), log: &limitedLog{}, done: make(chan struct{})}
	c.cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + home, "TMPDIR=" + t.TempDir()}
	c.cmd.Stdout, c.cmd.Stderr = c.log, c.log
	var err error
	c.input, err = c.cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		c.err = c.cmd.Wait()
		close(c.done)
	}()
	t.Cleanup(func() {
		select {
		case <-c.done:
		default:
			c.cmd.Process.Kill()
			<-c.done
		}
	})
	return c
}

func (c *child) stop(t *testing.T, sig os.Signal) {
	t.Helper()
	if err := c.cmd.Process.Signal(sig); err != nil {
		t.Fatalf("signal disposable child: %v", err)
	}
	c.wait(t)
}

func (c *child) wait(t *testing.T) {
	t.Helper()
	select {
	case <-c.done:
	case <-time.After(5 * time.Second):
		t.Fatalf("disposable child did not exit: %s", c.log.String())
	}
}

type brokerFixture struct {
	tools                      tools
	root, address              string
	ca, config                 string
	username, pass             string
	password, observerPassword string
	tls                        *tls.Config
}

func put(t *testing.T, root, name string, p []byte) string {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.WriteFile(path, p, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func fixture(t *testing.T, tools tools, expired bool) brokerFixture {
	t.Helper()
	return fixtureWithCertificate(t, tools, expired, false)
}

func fixtureWithCertificate(t *testing.T, tools tools, expired, wrongHost bool, extraIDs ...string) brokerFixture {
	t.Helper()
	root := t.TempDir()
	ca, crt, key, roots := certs(t, root, expired, wrongHost)
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	buf := make([]byte, 48)
	if _, err := rand.Read(buf); err != nil {
		t.Fatal(err)
	}
	password, observerPassword := hex.EncodeToString(buf[:24]), hex.EncodeToString(buf[24:])
	hash := put(t, root, "passwd", []byte("fixture:"+password+"\nobserver:"+observerPassword+"\n"))
	if err := exec.Command(tools.passwd, "-U", hash).Run(); err != nil {
		t.Fatalf("disposable password file hashing failed: %v", err)
	}
	var acl bytes.Buffer
	ids := append([]string{genericID, asmondID}, extraIDs...)
	fmt.Fprintln(&acl, "user fixture")
	for _, id := range ids {
		fmt.Fprintln(&acl, "topic write "+snapshotTopic(id))
		fmt.Fprintln(&acl, "topic write "+discoveryTopic(id))
	}
	fmt.Fprintln(&acl, "topic read "+haStatus)
	fmt.Fprintln(&acl, "user observer")
	for _, id := range ids {
		fmt.Fprintln(&acl, "topic read "+snapshotTopic(id))
		fmt.Fprintln(&acl, "topic read "+discoveryTopic(id))
	}
	fmt.Fprintln(&acl, "topic write "+haStatus)
	aclPath := put(t, root, "acl", acl.Bytes())
	contents := fmt.Sprintf(`listener %d 127.0.0.1
allow_anonymous false
certfile %s
keyfile %s
password_file %s
acl_file %s
persistence false
persistence_location %s/
max_packet_size 65536
log_type error
log_type warning
`, port, crt, key, hash, aclPath, root)
	return brokerFixture{
		tools: tools, root: root, address: "127.0.0.1:" + strconv.Itoa(port), ca: ca,
		config: put(t, root, "mosquitto.conf", []byte(contents)), password: password, observerPassword: observerPassword,
		username: put(t, root, "username", []byte("fixture\n")), pass: put(t, root, "password", []byte(password+"\n")),
		tls: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots, ServerName: "127.0.0.1"},
	}
}

func certs(t *testing.T, root string, expired, wrongHost bool) (string, string, string, *x509.CertPool) {
	t.Helper()
	newKey := func() *ecdsa.PrivateKey {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	now := time.Now()
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Disposable loopback CA"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	server := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "Disposable loopback broker"},
		NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Minute * 30), IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	if wrongHost {
		server.IPAddresses = []net.IP{net.IPv4(127, 0, 0, 2)}
	}
	if expired {
		server.NotBefore, server.NotAfter = now.Add(-time.Hour), now.Add(-time.Minute)
	}
	sign := func(cert, parent *x509.Certificate, public *ecdsa.PublicKey, key *ecdsa.PrivateKey) []byte {
		data, err := x509.CreateCertificate(rand.Reader, cert, parent, public, key)
		if err != nil {
			t.Fatal(err)
		}
		return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: data})
	}
	caKey, serverKey := newKey(), newKey()
	caPEM := sign(ca, ca, &caKey.PublicKey, caKey)
	certPEM := sign(server, ca, &serverKey.PublicKey, caKey)
	keyDER, err := x509.MarshalPKCS8PrivateKey(serverKey)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(caPEM) {
		t.Fatal("generated fixture root did not load")
	}
	return put(t, root, "ca.pem", caPEM), put(t, root, "server.pem", certPEM),
		put(t, root, "server-key.pem", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})), roots
}

func (f brokerFixture) startBroker(t *testing.T) *child {
	t.Helper()
	c := startChild(t, f.tools.broker, "-c", f.config)
	await(t, "isolated broker startup", func() bool {
		select {
		case <-c.done:
			t.Fatalf("disposable broker exited: %s", c.log.String())
		default:
		}
		conn, err := net.DialTimeout("tcp4", f.address, 50*time.Millisecond)
		if err != nil {
			return false
		}
		conn.Close()
		return true
	})
	return c
}

func await(t *testing.T, desc string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", desc)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

type event struct {
	topic    string
	payload  []byte
	retained bool
}

type observer struct {
	client *paho.Client
	events chan event
}

var observerID atomic.Uint64

func (f brokerFixture) watch(t *testing.T, topics ...string) *observer {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	asTLS := &tls.Dialer{Config: f.tls}
	conn, err := asTLS.DialContext(ctx, "tcp", f.address)
	if err != nil {
		t.Fatal(err)
	}
	o := &observer{events: make(chan event, 64)}
	t.Cleanup(func() { conn.Close() })
	o.client = paho.NewClient(paho.ClientConfig{
		Conn: packets.NewThreadSafeConn(conn), PacketTimeout: time.Second,
		OnPublishReceived: []func(paho.PublishReceived) (bool, error){func(m paho.PublishReceived) (bool, error) {
			select {
			case o.events <- event{m.Packet.Topic, bytes.Clone(m.Packet.Payload), m.Packet.Retain}:
			default:
			}
			return true, nil
		}},
	})
	rx := uint16(8)
	_, err = o.client.Connect(ctx, &paho.Connect{ClientID: fmt.Sprintf("fixture-observer-%d", observerID.Add(1)),
		CleanStart: true, KeepAlive: 10, UsernameFlag: true, PasswordFlag: true, Username: "observer", Password: []byte(f.observerPassword),
		Properties: &paho.ConnectProperties{ReceiveMaximum: &rx}})
	if err != nil {
		t.Fatal("fixture observer MQTT connect failed")
	}
	var subs []paho.SubscribeOptions
	for _, topic := range topics {
		subs = append(subs, paho.SubscribeOptions{Topic: topic, QoS: 1})
	}
	if len(subs) != 0 {
		if _, err := o.client.Subscribe(ctx, &paho.Subscribe{Subscriptions: subs}); err != nil {
			t.Fatal("fixture observer MQTT subscribe failed")
		}
	}
	return o
}

func (o *observer) want(t *testing.T, description string, predicate func(event) bool) event {
	t.Helper()
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	for {
		select {
		case e := <-o.events:
			if predicate(e) {
				return e
			}
		case <-timer.C:
			t.Fatalf("timed out waiting for %s", description)
		}
	}
}

func (o *observer) send(topic string, payload []byte, retain bool) (*paho.PublishResponse, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	return o.client.Publish(ctx, &paho.Publish{Topic: topic, QoS: 1, Retain: retain, Payload: payload})
}

func (o *observer) close() { _ = o.client.Disconnect(&paho.Disconnect{}) }
