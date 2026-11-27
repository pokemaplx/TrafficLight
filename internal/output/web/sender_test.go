package web

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/coder/websocket"
	"google.golang.org/protobuf/encoding/protowire"
)

func TestSenderMethodsAndTemplate(t *testing.T) {
	srv := New(Options{Host: "127.0.0.1", MaxRecords: 100})

	// 1. List methods
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/sender/methods", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/sender/methods status = %d, want 200", rec.Code)
	}
	var methodsResp struct {
		Methods []struct {
			ID   int32  `json:"id"`
			Name string `json:"name"`
		} `json:"methods"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &methodsResp); err != nil {
		t.Fatalf("decode methods response: %v", err)
	}
	if len(methodsResp.Methods) < 10 {
		t.Fatalf("expected many methods, got %d", len(methodsResp.Methods))
	}

	// 2. Template for GET_PLAYER (2)
	req2 := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/sender/template/2", nil)
	rec2 := httptest.NewRecorder()
	srv.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("GET /api/sender/template/2 status = %d, want 200", rec2.Code)
	}
	var tplResp map[string]any
	if err := json.Unmarshal(rec2.Body.Bytes(), &tplResp); err != nil {
		t.Fatalf("decode template response: %v", err)
	}
	if tplResp["has_descriptor"] != true {
		t.Fatalf("expected has_descriptor=true for method 2, got %#v", tplResp)
	}
}

func TestSenderSendMockRotom(t *testing.T) {
	var gotSecret, gotWorker string

	mockRotom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotSecret = r.Header.Get("X-Rotom-Secret")
		gotWorker = r.Header.Get("X-Rotom-Worker-Id")

		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()

		// Read LOGIN (id=1)
		_, loginFrame, err := conn.Read(r.Context())
		if err != nil {
			return
		}
		if len(loginFrame) == 0 {
			return
		}
		// Reply LOGIN OK (id=1, status=200)
		var loginResp []byte
		loginResp = protowire.AppendTag(loginResp, 1, protowire.VarintType)
		loginResp = protowire.AppendVarint(loginResp, 1)
		loginResp = protowire.AppendTag(loginResp, 2, protowire.VarintType)
		loginResp = protowire.AppendVarint(loginResp, 200)
		_ = conn.Write(r.Context(), websocket.MessageBinary, loginResp)

		// Read RPC_REQUEST (id=2)
		_, rpcFrame, err := conn.Read(r.Context())
		if err != nil || len(rpcFrame) == 0 {
			return
		}

		// Build a gzipped response payload
		var gzBuf bytes.Buffer
		zw := gzip.NewWriter(&gzBuf)
		_, _ = zw.Write([]byte{0x08, 0x01}) // field 1 = varint 1
		_ = zw.Close()

		var single []byte
		single = protowire.AppendTag(single, 1, protowire.VarintType)
		single = protowire.AppendVarint(single, 2)
		single = protowire.AppendTag(single, 2, protowire.BytesType)
		single = protowire.AppendBytes(single, gzBuf.Bytes())
		single = protowire.AppendTag(single, 3, protowire.VarintType)
		single = protowire.AppendVarint(single, 1) // is_compressed = true

		var rpcBody []byte
		rpcBody = protowire.AppendTag(rpcBody, 1, protowire.VarintType)
		rpcBody = protowire.AppendVarint(rpcBody, 1) // RPC_STATUS_SUCCESS
		rpcBody = protowire.AppendTag(rpcBody, 2, protowire.BytesType)
		rpcBody = protowire.AppendBytes(rpcBody, single)

		var mitmResp []byte
		mitmResp = protowire.AppendTag(mitmResp, 1, protowire.VarintType)
		mitmResp = protowire.AppendVarint(mitmResp, 2)
		mitmResp = protowire.AppendTag(mitmResp, 2, protowire.VarintType)
		mitmResp = protowire.AppendVarint(mitmResp, 200)
		mitmResp = protowire.AppendTag(mitmResp, 4, protowire.BytesType)
		mitmResp = protowire.AppendBytes(mitmResp, rpcBody)
		_ = conn.Write(r.Context(), websocket.MessageBinary, mitmResp)
	}))
	defer mockRotom.Close()

	wsURL := "ws" + strings.TrimPrefix(mockRotom.URL, "http")
	srv := New(Options{Host: "127.0.0.1", MaxRecords: 100})

	body := `{
		"endpoint": "` + wsURL + `",
		"secret": "topsecret",
		"worker_id": "worker-test",
		"lat": 41.651905,
		"lng": -0.862491,
		"method": 2,
		"payload_format": "json",
		"payload": "{}",
		"timeout_sec": 5,
		"inject_into_log": true
	}`
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/sender/send", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/sender/send status = %d, body=%s", rec.Code, rec.Body.String())
	}

	var resp senderResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if !resp.OK {
		t.Fatalf("expected OK=true, got error=%q mitm_error=%q", resp.Error, resp.MitmError)
	}
	if resp.ResponseHex != "0801" {
		t.Fatalf("expected gunzipped hex 0801, got %q", resp.ResponseHex)
	}
	if gotSecret != "topsecret" || gotWorker != "worker-test" {
		t.Fatalf("headers mismatch: secret=%q worker=%q", gotSecret, gotWorker)
	}
	srv.mu.Lock()
	count := len(srv.store.snapshot())
	srv.mu.Unlock()
	if count != 1 {
		t.Fatalf("expected 1 injected record in TrafficLight store, got %d", count)
	}
}

func TestSenderMITMAgentWS(t *testing.T) {
	srv := New(Options{Host: "127.0.0.1", MaxRecords: 100})

	// Expose HandleAgentWS on a test HTTP server (simulating receiver /agent/ws)
	agentSrv := httptest.NewServer(http.HandlerFunc(srv.HandleAgentWS))
	defer agentSrv.Close()

	wsURL := "ws" + strings.TrimPrefix(agentSrv.URL, "http") + "?device=pixel-test"
	conn, _, err := websocket.Dial(t.Context(), wsURL, nil)
	if err != nil {
		t.Fatalf("dial agent ws: %v", err)
	}
	defer conn.CloseNow()

	// Wait briefly for registration
	var agentsResp struct {
		Agents []AgentInfo `json:"agents"`
	}
	for i := 0; i < 20; i++ {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/sender/agents", nil)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		_ = json.Unmarshal(rec.Body.Bytes(), &agentsResp)
		if len(agentsResp.Agents) == 1 {
			break
		}
	}
	if len(agentsResp.Agents) != 1 || agentsResp.Agents[0].ID != "pixel-test" {
		t.Fatalf("expected pixel-test agent registered, got %#v", agentsResp.Agents)
	}

	// Simulate compatible MITM handling one exec command
	go func() {
		_, data, err := conn.Read(t.Context())
		if err != nil {
			return
		}
		var cmd agentExecMsg
		if json.Unmarshal(data, &cmd) != nil {
			return
		}
		rep, _ := json.Marshal(agentExecResultMsg{
			Type:          "exec_result",
			ID:            cmd.ID,
			OK:            true,
			Status:        1,
			PayloadBase64: "CAEQAg==", // 08 01 10 02
		})
		_ = conn.Write(t.Context(), websocket.MessageText, rep)
	}()

	body := `{
		"target": "mitm",
		"agent_id": "pixel-test",
		"move": true,
		"lat": 41.651905,
		"lng": -0.862491,
		"method": 2,
		"payload_format": "json",
		"payload": "{}",
		"timeout_sec": 5,
		"inject_into_log": true
	}`
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/sender/send", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/sender/send status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var resp senderResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if !resp.OK || resp.ResponseHex != "08011002" {
		t.Fatalf("unexpected mitm sender response: %#v", resp)
	}
}

func TestSenderZygardeHTTP(t *testing.T) {
	var moved bool
	var gotMethod int
	var gotBodyHex string

	mockZygarde := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/map/move":
			moved = true
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"lat":41.651905,"lon":-0.862491,"spoofing":true}`))
		case "/api/rpc/send":
			var body struct {
				Method  int    `json:"method"`
				BodyHex string `json:"bodyHex"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			gotMethod = body.Method
			gotBodyHex = body.BodyHex
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"method":620500,"requestSize":2,"status":1,"statusName":"Success","responseHex":"08011005","responseSize":4}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockZygarde.Close()

	srv := New(Options{Host: "127.0.0.1", MaxRecords: 100})
	reqBody := `{
		"target": "zygarde",
		"endpoint": "` + mockZygarde.URL + `",
		"move": true,
		"lat": 41.651905,
		"lng": -0.862491,
		"method": 620500,
		"payload_format": "hex",
		"payload": "0a00",
		"timeout_sec": 5,
		"inject_into_log": true
	}`
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/sender/send", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var resp senderResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !resp.OK || !moved || gotMethod != 620500 || gotBodyHex != "0a00" || resp.ResponseHex != "08011005" {
		t.Fatalf("unexpected zygarde result: moved=%v method=%d hex=%q resp=%#v", moved, gotMethod, gotBodyHex, resp)
	}
}
