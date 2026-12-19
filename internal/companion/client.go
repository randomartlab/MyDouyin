package companion

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"douyin/internal/hub"
)

// Pairing is what the TV keeps of a pairing.
type Pairing struct {
	Peer       Peer      `json:"peer"`
	DeviceID   string    `json:"deviceId"`
	Key        string    `json:"key"` // hex
	PairedAt   time.Time `json:"pairedAt,omitzero"`
	LastSeenAt time.Time `json:"lastSeenAt,omitzero"`
}

// SavedPeer is the public view of a saved companion without its secret key.
type SavedPeer struct {
	Peer       Peer      `json:"peer"`
	Active     bool      `json:"active"`
	PairedAt   time.Time `json:"pairedAt,omitzero"`
	LastSeenAt time.Time `json:"lastSeenAt,omitzero"`
}

type clientStore struct {
	ActivePeerID string    `json:"activePeerId,omitempty"`
	Saved        []Pairing `json:"saved,omitempty"`
}

// Client is the TV's side: one active paired desktop at a time, with saved
// pairings kept for quick switching.
type Client struct {
	path       string // where the pairings are kept
	deviceID   string
	deviceName string
	http       *http.Client

	mu       sync.Mutex
	activeID string
	saved    []Pairing
	streams  map[context.Context]context.CancelFunc
	online   atomic.Bool
	wake     chan struct{} // a pairing change wakes Run from its backoff
}

// The TV pings the desktop on its event stream. A desktop that loses power
// never closes the socket, and a read would wait minutes for TCP to give up,
// keeping Online true while every T3 call went to it (#812).
const (
	clientPingEvery = 15 * time.Second
	clientPingWait  = 10 * time.Second
)

// NewClient loads the pairings kept at path, migrating a legacy single-pairing
// companion.json seamlessly into the saved registry.
func NewClient(path, deviceID, deviceName string) *Client {
	c := &Client{
		path: path, deviceID: deviceID, deviceName: deviceName,
		http:    &http.Client{Timeout: 30 * time.Second},
		streams: make(map[context.Context]context.CancelFunc),
		wake:    make(chan struct{}, 1),
	}
	if b, err := os.ReadFile(path); err == nil {
		c.load(b)
	}
	return c
}

func (c *Client) load(raw []byte) {
	var st clientStore
	if json.Unmarshal(raw, &st) == nil && (len(st.Saved) > 0 || st.ActivePeerID != "") {
		seen := make(map[string]bool, len(st.Saved))
		for _, p := range st.Saved {
			if p.Key == "" {
				continue
			}
			p.Peer.ID = normalizePeerID(p.Peer)
			if seen[p.Peer.ID] {
				continue
			}
			seen[p.Peer.ID] = true
			c.saved = append(c.saved, p)
		}
		if st.ActivePeerID != "" && seen[st.ActivePeerID] {
			c.activeID = st.ActivePeerID
		}
		return
	}
	var legacy Pairing
	if json.Unmarshal(raw, &legacy) == nil && legacy.Key != "" {
		legacy.Peer.ID = normalizePeerID(legacy.Peer)
		c.saved = []Pairing{legacy}
		c.activeID = legacy.Peer.ID
	}
}

func normalizePeerID(p Peer) string {
	if p.ID != "" {
		return p.ID
	}
	if p.Host != "" {
		return net.JoinHostPort(p.Host, strconv.Itoa(p.Port))
	}
	return "legacy"
}

func (c *Client) activeIndexLocked() int {
	if c.activeID == "" {
		return -1
	}
	for i := range c.saved {
		if c.saved[i].Peer.ID == c.activeID {
			return i
		}
	}
	return -1
}

// Paired is the active desktop paired with, if any.
func (c *Client) Paired() (Peer, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	idx := c.activeIndexLocked()
	if idx < 0 {
		return Peer{}, false
	}
	return c.saved[idx].Peer, true
}

// Saved returns all saved companions ordered most-recently-used / paired first,
// without exposing secret pairing keys.
func (c *Client) Saved() []SavedPeer {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]SavedPeer, 0, len(c.saved))
	for _, p := range c.saved {
		out = append(out, SavedPeer{
			Peer:       p.Peer,
			Active:     p.Peer.ID == c.activeID,
			PairedAt:   p.PairedAt,
			LastSeenAt: p.LastSeenAt,
		})
	}
	return out
}

// Online tells whether the paired desktop's event stream is up: Run keeps
// it so while the desktop answers.
func (c *Client) Online() bool { return c.online.Load() }

func (c *Client) setOnline(on bool) bool { return c.online.Swap(on) != on }

// Pair pairs with the desktop at host:port by the code it shows, upserting it
// into the saved registry without discarding previously paired companions.
func (c *Client) Pair(ctx context.Context, host string, port int, code string) (Peer, error) {
	priv, err := newKeyPair()
	if err != nil {
		return Peer{}, err
	}
	pub := priv.PublicKey().Bytes()
	c.mu.Lock()
	deviceName := c.deviceName
	c.mu.Unlock()
	body, _ := json.Marshal(PairRequest{DeviceID: c.deviceID, DeviceName: deviceName, Code: code, Pub: pub})
	base := "http://" + net.JoinHostPort(host, strconv.Itoa(port))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/companion/v1/pair", bytes.NewReader(body))
	if err != nil {
		return Peer{}, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return Peer{}, fmt.Errorf("连不上电脑：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return Peer{}, fmt.Errorf("配对失败：%s", bytes.TrimSpace(msg))
	}
	var pr PairResponse
	if err := json.NewDecoder(resp.Body).Decode(&pr); err != nil {
		return Peer{}, err
	}
	key, err := deriveKey(priv, pr.Pub, pub, pr.Pub)
	if err != nil {
		return Peer{}, err
	}
	now := time.Now().UTC()
	peer := Peer{ID: pr.PeerID, Name: pr.PeerName, Version: pr.Version, Host: host, Port: port}
	peer.ID = normalizePeerID(peer)
	p := Pairing{
		Peer:       peer,
		DeviceID:   c.deviceID,
		Key:        hex.EncodeToString(key),
		PairedAt:   now,
		LastSeenAt: now,
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	prevSaved := append([]Pairing(nil), c.saved...)
	prevActive := c.activeID
	next := make([]Pairing, 0, len(c.saved)+1)
	next = append(next, p)
	for _, old := range c.saved {
		if old.Peer.ID == p.Peer.ID {
			continue
		}
		if host != "" && port > 0 && old.Peer.Host == host && old.Peer.Port == port {
			continue
		}
		next = append(next, old)
	}
	c.saved = next
	c.activeID = p.Peer.ID
	if err := c.saveLocked(); err != nil {
		c.saved = prevSaved
		c.activeID = prevActive
		return Peer{}, err
	}
	c.pairingChangedLocked()
	return p.Peer, nil
}

// Activate switches the active pairing to peerID from Saved, keeping its stored
// key, cancelling active streams, persisting companion.json, and waking Run.
func (c *Client) Activate(peerID string) (Peer, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	idx := -1
	for i := range c.saved {
		if c.saved[i].Peer.ID == peerID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return Peer{}, ErrPeerNotFound
	}
	prevSaved := append([]Pairing(nil), c.saved...)
	prevActive := c.activeID
	chosen := c.saved[idx]
	next := make([]Pairing, 0, len(c.saved))
	next = append(next, chosen)
	next = append(next, c.saved[:idx]...)
	next = append(next, c.saved[idx+1:]...)
	c.saved = next
	c.activeID = chosen.Peer.ID
	if err := c.saveLocked(); err != nil {
		c.saved = prevSaved
		c.activeID = prevActive
		return Peer{}, err
	}
	c.online.Store(false)
	c.pairingChangedLocked()
	return chosen.Peer, nil
}

// Disconnect detaches the active companion while keeping all saved pairings so
// the user can switch back later without re-entering a pairing code.
func (c *Client) Disconnect() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	prevActive := c.activeID
	c.activeID = ""
	if err := c.saveLocked(); err != nil {
		c.activeID = prevActive
		return err
	}
	c.online.Store(false)
	c.pairingChangedLocked()
	return nil
}

// RemoveSaved permanently deletes peerID from Saved, disconnecting it first if
// it is currently active.
func (c *Client) RemoveSaved(peerID string) (wasActive bool, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	idx := -1
	for i := range c.saved {
		if c.saved[i].Peer.ID == peerID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false, nil
	}
	prevSaved := append([]Pairing(nil), c.saved...)
	prevActive := c.activeID
	wasActive = c.activeID == peerID
	c.saved = append(append([]Pairing(nil), c.saved[:idx]...), c.saved[idx+1:]...)
	if wasActive {
		c.activeID = ""
	}
	if len(c.saved) == 0 {
		if err := os.Remove(c.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			c.saved = prevSaved
			c.activeID = prevActive
			return false, err
		}
	} else if err := c.saveLocked(); err != nil {
		c.saved = prevSaved
		c.activeID = prevActive
		return false, err
	}
	if wasActive {
		c.online.Store(false)
		c.pairingChangedLocked()
	}
	return wasActive, nil
}

// Unpair forgets all paired desktops and removes companion.json.
func (c *Client) Unpair() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.activeID = ""
	c.saved = nil
	c.pairingChangedLocked()
	c.online.Store(false)
	if err := os.Remove(c.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Rehost updates Host/Port for any matching Peer.ID in Saved as discovery finds
// it after a DHCP change, waking Run if it is the active pairing.
func (c *Client) Rehost(p Peer) {
	if p.ID == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	changed := false
	activeChanged := false
	for i := range c.saved {
		if c.saved[i].Peer.ID != p.ID {
			continue
		}
		if c.saved[i].Peer.Host == p.Host && c.saved[i].Peer.Port == p.Port {
			continue
		}
		c.saved[i].Peer.Host, c.saved[i].Peer.Port = p.Host, p.Port
		if p.Name != "" {
			c.saved[i].Peer.Name = p.Name
		}
		if p.Version != "" {
			c.saved[i].Peer.Version = p.Version
		}
		changed = true
		if c.activeID == p.ID {
			activeChanged = true
		}
	}
	if !changed {
		return
	}
	if activeChanged {
		c.pairingChangedLocked()
	}
	_ = c.saveLocked()
}

func (c *Client) pairingChangedLocked() {
	for _, cancel := range c.streams {
		cancel()
	}
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *Client) saveLocked() error {
	if c.path == "" {
		return nil
	}
	b, err := json.Marshal(clientStore{
		ActivePeerID: c.activeID,
		Saved:        c.saved,
	})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(c.path), 0o700); err != nil {
		return err
	}
	tmp := c.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, c.path)
}

var (
	ErrNotPaired    = errors.New("还没有配对电脑")
	ErrPeerNotFound = errors.New("未找到已保存的客厅伴侣")
)

func (c *Client) current() (Pairing, []byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.currentLocked()
}

func (c *Client) currentLocked() (Pairing, []byte, error) {
	idx := c.activeIndexLocked()
	if idx < 0 {
		return Pairing{}, nil, ErrNotPaired
	}
	p := c.saved[idx]
	key, err := hex.DecodeString(p.Key)
	return p, key, err
}

// call sends a signed request with in sealed (nil for none) and opens the
// answer into out.
func (c *Client) call(ctx context.Context, method, pathQuery string, in, out any) error {
	p, key, err := c.current()
	if err != nil {
		return err
	}
	var body []byte
	if in != nil {
		if body, err = seal(key, dirRequest, in); err != nil {
			return err
		}
	}
	base := "http://" + net.JoinHostPort(p.Peer.Host, strconv.Itoa(p.Peer.Port))
	req, err := http.NewRequestWithContext(ctx, method, base+pathQuery, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", authHeader(key, p.DeviceID, method, pathQuery, body, time.Now()))
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("电脑伴侣不在线：%w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("电脑伴侣：%s", bytes.TrimSpace(raw))
	}
	return open(key, dirResponse, raw, out)
}

// Ping asks the desktop what it offers.
func (c *Client) Ping(ctx context.Context) (PingInfo, error) {
	var out PingInfo
	err := c.call(ctx, http.MethodGet, "/companion/v1/ping", nil, &out)
	return out, err
}

// Export fetches the parts of the desktop's config and sessions.
func (c *Client) Export(ctx context.Context, parts ...string) (Export, error) {
	var out Export
	q := url.Values{}
	for _, p := range parts {
		if q.Get("parts") != "" {
			q.Set("parts", q.Get("parts")+","+p)
		} else {
			q.Set("parts", p)
		}
	}
	err := c.call(ctx, http.MethodGet, "/companion/v1/export?"+q.Encode(), nil, &out)
	return out, err
}

// SyncHistory sends the TV's timeline and returns the desktop's merged one.
func (c *Client) SyncHistory(ctx context.Context, items []hub.Item) ([]hub.Item, error) {
	var out HistorySync
	err := c.call(ctx, http.MethodPost, "/companion/v1/history/sync", HistorySync{Items: items}, &out)
	return out.Items, err
}

// YTPrepare has the desktop sign a YouTube stream.
func (c *Client) YTPrepare(ctx context.Context, req YTPrepareRequest) (YTPrepareResult, error) {
	var out YTPrepareResult
	err := c.call(ctx, http.MethodPost, "/companion/v1/offload/yt/prepare-sabr", req, &out)
	return out, err
}

// WebEval runs on the desktop's Douyin or TikTok page.
func (c *Client) WebEval(ctx context.Context, req WebEvalRequest) (WebEvalResult, error) {
	var out WebEvalResult
	err := c.call(ctx, http.MethodPost, "/companion/v1/offload/web/eval", req, &out)
	return out, err
}

// EngineURL is the base URL of the desktop's TVBox engine for this TV, ""
// when not paired.
func (c *Client) EngineURL() string {
	p, key, err := c.current()
	if err != nil {
		return ""
	}
	return "http://" + net.JoinHostPort(p.Peer.Host, strconv.Itoa(p.Peer.Port)) + "/companion/v1/tvbox/engine/" + engineKey(key)
}

// Run holds the desktop's event stream open while paired, reconnecting
// with backoff, and hands each event to onEvent and each change of being
// online to onStatus. It returns when ctx ends.
func (c *Client) Run(ctx context.Context, onEvent func(Event), onStatus func(online bool)) {
	backoff := time.Second
	for ctx.Err() == nil {
		announced, err := c.stream(ctx, onEvent, onStatus)
		c.setOnline(false)
		if announced && onStatus != nil {
			onStatus(false)
		}
		if errors.Is(err, ErrNotPaired) {
			backoff = 5 * time.Second
		} else if err == nil {
			backoff = time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-c.wake:
			backoff = time.Second
			continue
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

// stream reports whether it announced being online, so Run announces the
// end even when Unpair has already cleared the online flag.
func (c *Client) stream(ctx context.Context, onEvent func(Event), onStatus func(bool)) (bool, error) {
	c.mu.Lock()
	p, key, err := c.currentLocked()
	if err != nil {
		c.mu.Unlock()
		return false, err
	}
	ctx, cancelStream := context.WithCancel(ctx)
	c.streams[ctx] = cancelStream
	c.mu.Unlock()
	defer func() {
		cancelStream()
		c.mu.Lock()
		delete(c.streams, ctx)
		c.mu.Unlock()
	}()
	const path = "/companion/v1/events"
	u := "ws://" + net.JoinHostPort(p.Peer.Host, strconv.Itoa(p.Peer.Port)) + path
	dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	conn, _, err := websocket.Dial(dctx, u, &websocket.DialOptions{
		HTTPClient: c.http,
		HTTPHeader: http.Header{"Authorization": {authHeader(key, p.DeviceID, http.MethodGet, path, nil, time.Now())}},
	})
	cancel()
	if err != nil {
		return false, err
	}
	defer conn.CloseNow()
	// Cancellation must also close the socket while a callback is running.
	stopClose := context.AfterFunc(ctx, func() { conn.CloseNow() })
	defer stopClose()
	conn.SetReadLimit(4 << 20)
	c.mu.Lock()
	wentOnline := ctx.Err() == nil && c.setOnline(true)
	if wentOnline {
		if idx := c.activeIndexLocked(); idx >= 0 && c.saved[idx].Peer.ID == p.Peer.ID {
			c.saved[idx].LastSeenAt = time.Now().UTC()
		}
	}
	c.mu.Unlock()
	if wentOnline && onStatus != nil {
		onStatus(true)
	}
	go func() {
		t := time.NewTicker(clientPingEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			pctx, cancel := context.WithTimeout(ctx, clientPingWait)
			err := conn.Ping(pctx)
			cancel()
			if err != nil {
				conn.CloseNow()
				return
			}
		}
	}()
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return wentOnline, nil
		}
		var ev Event
		if onEvent != nil && open(key, dirResponse, data, &ev) == nil && ctx.Err() == nil {
			onEvent(ev)
		}
	}
}
