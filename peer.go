package main

// LAN peer link between the two PCs: UDP discovery + TCP messages
// encrypted with a key derived from the shared pair code.
// Messages: hello/status, clipboard text at switch time, switch notice.

import (
	"bufio"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"
)

const (
	udpPort = 47820
	tcpPort = 47821
)

type peerInfo struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	IP              string `json:"ip"`
	Side            string `json:"side"`
	MouseChannel    int    `json:"mouseChannel"`
	KeyboardChannel int    `json:"keyboardChannel"`
	MousePresent    bool   `json:"mousePresent"`
	KeyboardPresent bool   `json:"keyboardPresent"`
	LastSeen        time.Time
}

type wireMsg struct {
	Type string  `json:"type"` // clipboard | arriving | status
	Text string  `json:"text,omitempty"`
	From string  `json:"from,omitempty"`
	Y    float64 `json:"y,omitempty"` // cursor height ratio for arrival
}

type peerLink struct {
	app    *app
	mu     sync.Mutex
	peers  map[string]*peerInfo
	status string
}

func newPeerLink(a *app) *peerLink {
	return &peerLink{app: a, peers: map[string]*peerInfo{}, status: "searching"}
}

func (p *peerLink) myInfo() peerInfo {
	s := p.app.settings.get()
	devs := p.app.devices.snapshot()
	info := peerInfo{
		ID: s.DeviceID, Name: s.PCName, Side: s.Side,
		MouseChannel: s.MouseChannelThis, KeyboardChannel: s.KeyboardChannelThis,
	}
	if d := devs["mouse"]; d != nil {
		info.MousePresent = d.Present
	}
	if d := devs["keyboard"]; d != nil {
		info.KeyboardPresent = d.Present
	}
	return info
}

func (p *peerLink) run() {
	go p.listenUDP()
	go p.announceLoop()
	go p.listenTCP()
}

func (p *peerLink) announceLoop() {
	for {
		p.announce()
		time.Sleep(3 * time.Second)
	}
}

func (p *peerLink) announce() {
	data, _ := json.Marshal(p.myInfo())
	// broadcast on every IPv4 interface
	ifaces, _ := net.Interfaces()
	sent := false
	for _, iface := range ifaces {
		addrs, _ := iface.Addrs()
		for _, addr := range addrs {
			ipnet, ok := addr.(*net.IPNet)
			if !ok || ipnet.IP.To4() == nil || ipnet.IP.IsLoopback() {
				continue
			}
			bcast := broadcastIP(ipnet)
			conn, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: bcast, Port: udpPort})
			if err == nil {
				_, _ = conn.Write(data)
				_ = conn.Close()
				sent = true
			}
		}
	}
	if !sent {
		conn, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.IPv4bcast, Port: udpPort})
		if err == nil {
			_, _ = conn.Write(data)
			_ = conn.Close()
		}
	}
}

func broadcastIP(n *net.IPNet) net.IP {
	ip := n.IP.To4()
	mask := n.Mask
	out := make(net.IP, 4)
	for i := 0; i < 4; i++ {
		out[i] = ip[i] | ^mask[i]
	}
	return out
}

func (p *peerLink) listenUDP() {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{Port: udpPort})
	if err != nil {
		logf("peer: UDP listen failed: %v", err)
		return
	}
	buf := make([]byte, 4096)
	for {
		n, addr, err := conn.ReadFromUDP(buf)
		if err != nil {
			continue
		}
		var info peerInfo
		if json.Unmarshal(buf[:n], &info) != nil {
			continue
		}
		s := p.app.settings.get()
		if info.ID == "" || info.ID == s.DeviceID {
			continue
		}
		info.IP = addr.IP.String()
		info.LastSeen = time.Now()
		p.mu.Lock()
		p.peers[info.ID] = &info
		p.mu.Unlock()
		p.app.onPeerSeen(&info)
	}
}

func (p *peerLink) peerList() []peerInfo {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := []peerInfo{}
	for _, peer := range p.peers {
		if time.Since(peer.LastSeen) < 15*time.Second {
			out = append(out, *peer)
		}
	}
	return out
}

// chosenPeer returns the paired peer if seen recently, else the only peer.
func (p *peerLink) chosenPeer() *peerInfo {
	s := p.app.settings.get()
	list := p.peerList()
	for i := range list {
		if s.PeerID != "" && list[i].ID == s.PeerID {
			return &list[i]
		}
	}
	if len(list) == 1 {
		return &list[0]
	}
	return nil
}

func pairKey(code string) []byte {
	h := sha256.Sum256([]byte("AnsFlow:" + strings.TrimSpace(code)))
	return h[:]
}

func encryptMsg(code string, msg wireMsg) (string, error) {
	plain, _ := json.Marshal(msg)
	block, err := aes.NewCipher(pairKey(code))
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, plain, nil)
	return base64.StdEncoding.EncodeToString(sealed), nil
}

func decryptMsg(code, line string) (*wireMsg, error) {
	sealed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(line))
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(pairKey(code))
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(sealed) < gcm.NonceSize() {
		return nil, fmt.Errorf("short")
	}
	plain, err := gcm.Open(nil, sealed[:gcm.NonceSize()], sealed[gcm.NonceSize():], nil)
	if err != nil {
		return nil, err
	}
	var msg wireMsg
	if err := json.Unmarshal(plain, &msg); err != nil {
		return nil, err
	}
	return &msg, nil
}

func (p *peerLink) send(msg wireMsg) bool {
	s := p.app.settings.get()
	if strings.TrimSpace(s.PairCode) == "" {
		return false
	}
	peer := p.chosenPeer()
	if peer == nil {
		return false
	}
	msg.From = s.PCName
	line, err := encryptMsg(s.PairCode, msg)
	if err != nil {
		return false
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(peer.IP, fmt.Sprint(tcpPort)), 2*time.Second)
	if err != nil {
		logf("peer: send to %s failed: %v", peer.Name, err)
		return false
	}
	defer conn.Close()
	_, err = conn.Write([]byte(line + "\n"))
	return err == nil
}

func (p *peerLink) listenTCP() {
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", tcpPort))
	if err != nil {
		logf("peer: TCP listen failed: %v", err)
		return
	}
	for {
		conn, err := ln.Accept()
		if err != nil {
			continue
		}
		go p.handleConn(conn)
	}
}

func (p *peerLink) handleConn(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil && line == "" {
		return
	}
	s := p.app.settings.get()
	if strings.TrimSpace(s.PairCode) == "" {
		return
	}
	msg, err := decryptMsg(s.PairCode, line)
	if err != nil {
		logf("peer: undecryptable message (pair code mismatch?)")
		return
	}
	p.app.onPeerMessage(msg)
}
