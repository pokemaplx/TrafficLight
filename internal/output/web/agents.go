package web

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// AgentInfo describes a connected MITM agent supporting the reverse sender channel.
type AgentInfo struct {
	ID          string `json:"id"`
	RemoteAddr  string `json:"remote_addr,omitempty"`
	ConnectedAt int64  `json:"connected_at"`
}

type agentExecMsg struct {
	Type          string  `json:"type"`
	ID            string  `json:"id"`
	Method        int32   `json:"method"`
	PayloadBase64 string  `json:"payload_base64,omitempty"`
	Move          bool    `json:"move,omitempty"`
	Lat           float64 `json:"lat,omitempty"`
	Lon           float64 `json:"lon,omitempty"`
	TimeoutMS     int32   `json:"timeout_ms,omitempty"`
}

type agentExecResultMsg struct {
	Type          string `json:"type"`
	ID            string `json:"id"`
	OK            bool   `json:"ok"`
	Status        int32  `json:"status"`
	PayloadBase64 string `json:"payload_base64,omitempty"`
	Error         string `json:"error,omitempty"`
}

type connectedAgent struct {
	info    AgentInfo
	conn    *websocket.Conn
	writeMu sync.Mutex

	pendingMu sync.Mutex
	pending   map[string]chan agentExecResultMsg
}

func (a *connectedAgent) sendJSON(ctx context.Context, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	return a.conn.Write(ctx, websocket.MessageText, data)
}

func (a *connectedAgent) failAll(errMsg string) {
	a.pendingMu.Lock()
	defer a.pendingMu.Unlock()
	for id, ch := range a.pending {
		ch <- agentExecResultMsg{ID: id, OK: false, Error: errMsg}
		close(ch)
		delete(a.pending, id)
	}
}

type agentHub struct {
	mu     sync.RWMutex
	agents map[string]*connectedAgent
	seq    atomic.Uint64
}

func newAgentHub() *agentHub {
	return &agentHub{
		agents: make(map[string]*connectedAgent),
	}
}

func (h *agentHub) list() []AgentInfo {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]AgentInfo, 0, len(h.agents))
	for _, a := range h.agents {
		out = append(out, a.info)
	}
	slices.SortFunc(out, func(a, b AgentInfo) int {
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

func (h *agentHub) register(a *connectedAgent) {
	h.mu.Lock()
	old := h.agents[a.info.ID]
	h.agents[a.info.ID] = a
	h.mu.Unlock()
	if old != nil && old != a {
		old.failAll("agent reconnected")
		_ = old.conn.Close(websocket.StatusGoingAway, "replaced by new connection")
	}
}

func (h *agentHub) unregister(a *connectedAgent) {
	h.mu.Lock()
	if cur, ok := h.agents[a.info.ID]; ok && cur == a {
		delete(h.agents, a.info.ID)
	}
	h.mu.Unlock()
	a.failAll("agent disconnected")
}

func (h *agentHub) exec(ctx context.Context, deviceID string, method int32, payload []byte, move bool, lat, lon float64, timeout time.Duration) (*rotomCallResult, error) {
	h.mu.RLock()
	var ag *connectedAgent
	if deviceID != "" {
		ag = h.agents[deviceID]
	} else if len(h.agents) == 1 {
		for _, only := range h.agents {
			ag = only
		}
	}
	h.mu.RUnlock()

	if ag == nil {
		if deviceID == "" {
			return nil, errors.New("no compatible MITM device connected (connect a MITM agent to /agent/ws or switch target to Rotom WS)")
		}
		return nil, fmt.Errorf("MITM device %q is not connected", deviceID)
	}

	reqID := strconv.FormatUint(h.seq.Add(1), 10)
	ch := make(chan agentExecResultMsg, 1)
	ag.pendingMu.Lock()
	ag.pending[reqID] = ch
	ag.pendingMu.Unlock()

	cleanup := func() {
		ag.pendingMu.Lock()
		delete(ag.pending, reqID)
		ag.pendingMu.Unlock()
	}

	msg := agentExecMsg{
		Type:          "exec",
		ID:            reqID,
		Method:        method,
		PayloadBase64: base64.StdEncoding.EncodeToString(payload),
		Move:          move,
		Lat:           lat,
		Lon:           lon,
		TimeoutMS:     int32(timeout.Milliseconds()),
	}
	if err := ag.sendJSON(ctx, msg); err != nil {
		cleanup()
		return nil, fmt.Errorf("send exec to MITM device %q: %w", ag.info.ID, err)
	}

	select {
	case rep, ok := <-ch:
		if !ok {
			return nil, fmt.Errorf("MITM device %q disconnected while awaiting response", ag.info.ID)
		}
		if !rep.OK {
			errText := rep.Error
			if errText == "" {
				errText = "agent exec failed"
			}
			return &rotomCallResult{
				MitmStatus: 500,
				RpcStatus:  rep.Status,
				MitmError:  errText,
			}, nil
		}
		var respBytes []byte
		if rep.PayloadBase64 != "" {
			var err error
			respBytes, err = base64.StdEncoding.DecodeString(rep.PayloadBase64)
			if err != nil {
				return nil, fmt.Errorf("decode MITM response payload: %w", err)
			}
		}
		return &rotomCallResult{
			MitmStatus: 200,
			RpcStatus:  rep.Status,
			Payload:    respBytes,
		}, nil
	case <-ctx.Done():
		cleanup()
		return nil, fmt.Errorf("MITM device %q timed out awaiting RPC response: %w", ag.info.ID, ctx.Err())
	}
}

// HandleAgentWS accepts a reverse WebSocket connection from a compatible MITM agent,
// allowing the web UI's Sender tab to execute RPCs directly on the device.
func (s *Server) HandleAgentWS(w http.ResponseWriter, request *http.Request) {
	conn, err := websocket.Accept(w, request, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(32 << 20)

	deviceID := strings.TrimSpace(request.URL.Query().Get("device"))
	if deviceID == "" {
		deviceID = strings.TrimSpace(request.Header.Get("X-Device-ID"))
	}
	if deviceID == "" {
		deviceID = request.RemoteAddr
	}

	ag := &connectedAgent{
		info: AgentInfo{
			ID:          deviceID,
			RemoteAddr:  request.RemoteAddr,
			ConnectedAt: time.Now().UnixMilli(),
		},
		conn:    conn,
		pending: make(map[string]chan agentExecResultMsg),
	}

	s.agents.register(ag)
	s.broadcastAgents()
	defer func() {
		s.agents.unregister(ag)
		s.broadcastAgents()
	}()

	ctx, cancel := context.WithCancel(request.Context())
	defer cancel()

	// Keepalive ping every 25s
	go func() {
		ticker := time.NewTicker(25 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				pingCtx, pingCancel := context.WithTimeout(ctx, 10*time.Second)
				err := conn.Ping(pingCtx)
				pingCancel()
				if err != nil {
					conn.CloseNow()
					return
				}
			}
		}
	}()

	for {
		kind, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		if kind != websocket.MessageText {
			continue
		}
		var rep agentExecResultMsg
		if json.Unmarshal(data, &rep) != nil || rep.Type != "exec_result" || rep.ID == "" {
			continue
		}
		ag.pendingMu.Lock()
		ch, ok := ag.pending[rep.ID]
		if ok {
			delete(ag.pending, rep.ID)
		}
		ag.pendingMu.Unlock()
		if ok {
			ch <- rep
			close(ch)
		}
	}
}

func (s *Server) broadcastAgents() {
	msg, _ := json.Marshal(map[string]any{
		"type":   "agents",
		"agents": s.agents.list(),
	})
	s.mu.Lock()
	if len(s.clients) > 0 {
		s.broadcastMessage(msg)
	}
	s.mu.Unlock()
}

func (s *Server) handleSenderAgents(w http.ResponseWriter, _ *http.Request) {
	writeSenderJSON(w, http.StatusOK, map[string]any{
		"agents": s.agents.list(),
	})
}
