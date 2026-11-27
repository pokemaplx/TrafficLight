package web

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"

	"github.com/pokemaplx/TrafficLight/internal/decode"
	"github.com/pokemaplx/TrafficLight/internal/protos"
	"github.com/pokemaplx/TrafficLight/internal/traffic"
)

type senderRequest struct {
	Target        string  `json:"target"` // "mitm" | "rotom" (default "rotom" when endpoint set)
	AgentID       string  `json:"agent_id"`
	Move          bool    `json:"move"`
	Endpoint      string  `json:"endpoint"`
	Secret        string  `json:"secret"`
	WorkerID      string  `json:"worker_id"`
	DeviceID      string  `json:"device_id"`
	Lat           float64 `json:"lat"`
	Lng           float64 `json:"lng"`
	Method        int64   `json:"method"`
	PayloadFormat string  `json:"payload_format"`
	Payload       string  `json:"payload"`
	TimeoutSec    int     `json:"timeout_sec"`
	InjectIntoLog bool    `json:"inject_into_log"`
}

type senderResponse struct {
	OK             bool            `json:"ok"`
	Error          string          `json:"error,omitempty"`
	Method         int64           `json:"method"`
	MethodName     string          `json:"method_name"`
	MitmStatus     int32           `json:"mitm_status"`
	RpcStatus      int32           `json:"rpc_status"`
	RpcStatusName  string          `json:"rpc_status_name"`
	MitmError      string          `json:"mitm_error,omitempty"`
	ElapsedMs      int64           `json:"elapsed_ms"`
	RequestSize    int             `json:"request_size"`
	ResponseSize   int             `json:"response_size"`
	RequestBase64  string          `json:"request_base64"`
	ResponseBase64 string          `json:"response_base64"`
	ResponseHex    string          `json:"response_hex"`
	Decoded        json.RawMessage `json:"decoded,omitempty"`
}

type senderFieldInfo struct {
	Name       string   `json:"name"`
	JSONName   string   `json:"json_name"`
	Number     int32    `json:"number"`
	Type       string   `json:"type"`
	Repeated   bool     `json:"repeated,omitempty"`
	EnumValues []string `json:"enum_values,omitempty"`
}

func (s *Server) handleSenderMethods(w http.ResponseWriter, request *http.Request) {
	methods := protos.Default().ListMethods()
	out, done := compressed(w, request)
	defer done()
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(out).Encode(map[string]any{
		"methods": methods,
	})
}

func (s *Server) handleSenderTemplate(w http.ResponseWriter, request *http.Request) {
	method, err := strconv.ParseInt(request.PathValue("method"), 10, 64)
	if err != nil {
		http.Error(w, "invalid method id", http.StatusBadRequest)
		return
	}
	registry := protos.Default()
	name, resolved := registry.Resolve(method)
	reqDesc, respDesc := registry.Types(resolved)

	resp := map[string]any{
		"method":         method,
		"name":           name,
		"has_descriptor": reqDesc != nil,
		"template":       map[string]any{},
		"fields":         []senderFieldInfo{},
	}
	if reqDesc != nil {
		resp["request_message"] = string(reqDesc.Name())
		resp["template"] = buildMessageTemplate(reqDesc, 0, map[protoreflect.FullName]bool{})
		resp["fields"] = describeFields(reqDesc)
	}
	if respDesc != nil {
		resp["response_message"] = string(respDesc.Name())
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(resp)
}

func describeFields(desc protoreflect.MessageDescriptor) []senderFieldInfo {
	fields := desc.Fields()
	out := make([]senderFieldInfo, 0, fields.Len())
	for i := 0; i < fields.Len(); i++ {
		f := fields.Get(i)
		info := senderFieldInfo{
			Name:     string(f.Name()),
			JSONName: f.JSONName(),
			Number:   int32(f.Number()),
			Type:     fieldTypeName(f),
			Repeated: f.IsList(),
		}
		if f.Kind() == protoreflect.EnumKind && f.Enum() != nil {
			vals := f.Enum().Values()
			limit := vals.Len()
			if limit > 12 {
				limit = 12
			}
			for j := 0; j < limit; j++ {
				info.EnumValues = append(info.EnumValues, string(vals.Get(j).Name()))
			}
		}
		out = append(out, info)
	}
	return out
}

func fieldTypeName(f protoreflect.FieldDescriptor) string {
	switch f.Kind() {
	case protoreflect.MessageKind, protoreflect.GroupKind:
		if f.Message() != nil {
			return string(f.Message().Name())
		}
	case protoreflect.EnumKind:
		if f.Enum() != nil {
			return string(f.Enum().Name())
		}
	}
	return f.Kind().String()
}

func buildMessageTemplate(desc protoreflect.MessageDescriptor, depth int, seen map[protoreflect.FullName]bool) map[string]any {
	out := map[string]any{}
	if desc == nil || depth > 2 || seen[desc.FullName()] {
		return out
	}
	seen[desc.FullName()] = true
	defer delete(seen, desc.FullName())

	fields := desc.Fields()
	for i := 0; i < fields.Len(); i++ {
		f := fields.Get(i)
		key := f.JSONName()
		if f.IsMap() {
			out[key] = map[string]any{}
			continue
		}
		val := sampleFieldValue(f, depth, seen)
		if f.IsList() {
			out[key] = []any{val}
		} else {
			out[key] = val
		}
	}
	return out
}

func sampleFieldValue(f protoreflect.FieldDescriptor, depth int, seen map[protoreflect.FullName]bool) any {
	switch f.Kind() {
	case protoreflect.BoolKind:
		return false
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind,
		protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		return 0
	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind,
		protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		return "0"
	case protoreflect.FloatKind, protoreflect.DoubleKind:
		return 0.0
	case protoreflect.StringKind:
		return ""
	case protoreflect.BytesKind:
		return ""
	case protoreflect.EnumKind:
		if f.Enum() != nil && f.Enum().Values().Len() > 0 {
			return string(f.Enum().Values().Get(0).Name())
		}
		return 0
	case protoreflect.MessageKind, protoreflect.GroupKind:
		if depth >= 2 || f.Message() == nil || seen[f.Message().FullName()] {
			return map[string]any{}
		}
		return buildMessageTemplate(f.Message(), depth+1, seen)
	default:
		return nil
	}
}

func (s *Server) handleSenderSend(w http.ResponseWriter, request *http.Request) {
	var req senderRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, request.Body, 4<<20)).Decode(&req); err != nil {
		writeSenderJSON(w, http.StatusBadRequest, senderResponse{OK: false, Error: "Invalid request JSON: " + err.Error()})
		return
	}
	if req.Method <= 0 {
		writeSenderJSON(w, http.StatusBadRequest, senderResponse{OK: false, Error: "Method ID must be greater than 0"})
		return
	}

	target := strings.ToLower(strings.TrimSpace(req.Target))
	if target == "" {
		if strings.TrimSpace(req.AgentID) != "" && strings.TrimSpace(req.Endpoint) == "" {
			target = "mitm"
		} else {
			target = "rotom"
		}
	}

	var wsURL, zygardeBaseURL string
	switch target {
	case "rotom":
		var err error
		wsURL, err = normalizeRotomWSURL(req.Endpoint)
		if err != nil {
			writeSenderJSON(w, http.StatusBadRequest, senderResponse{OK: false, Error: err.Error()})
			return
		}
	case "zygarde":
		var err error
		zygardeBaseURL, err = normalizeHTTPBaseURL(req.Endpoint)
		if err != nil {
			writeSenderJSON(w, http.StatusBadRequest, senderResponse{OK: false, Error: err.Error()})
			return
		}
	case "mitm":
		// reverse WebSocket agent
	default:
		writeSenderJSON(w, http.StatusBadRequest, senderResponse{OK: false, Error: fmt.Sprintf("unsupported target %q (expected mitm, zygarde, or rotom)", target)})
		return
	}

	registry := protos.Default()
	methodName, resolved := registry.Resolve(req.Method)
	reqBytes, err := encodeSenderPayload(registry, resolved, req.PayloadFormat, req.Payload)
	if err != nil {
		writeSenderJSON(w, http.StatusBadRequest, senderResponse{
			OK:         false,
			Error:      err.Error(),
			Method:     req.Method,
			MethodName: methodName,
		})
		return
	}

	timeoutSec := req.TimeoutSec
	if timeoutSec <= 0 {
		timeoutSec = 20
	}
	if timeoutSec > 60 {
		timeoutSec = 60
	}
	timeout := time.Duration(timeoutSec) * time.Second
	workerID := strings.TrimSpace(req.WorkerID)
	if workerID == "" {
		workerID = "trafficlight-sender"
	}

	ctx, cancel := context.WithTimeout(request.Context(), timeout)
	defer cancel()

	start := time.Now()
	var (
		rpcResult *rotomCallResult
		rpcErr    error
	)
	switch target {
	case "mitm":
		rpcResult, rpcErr = s.agents.exec(ctx, strings.TrimSpace(req.AgentID), int32(req.Method), reqBytes, req.Move, req.Lat, req.Lng, timeout)
	case "zygarde":
		rpcResult, rpcErr = sendZygardeRPC(ctx, zygardeBaseURL, strings.TrimSpace(req.Secret), int32(req.Method), reqBytes, req.Move, req.Lat, req.Lng)
	default:
		rpcResult, rpcErr = sendRotomRPC(ctx, rotomCall{
			WSURL:    wsURL,
			Secret:   strings.TrimSpace(req.Secret),
			WorkerID: workerID,
			DeviceID: strings.TrimSpace(req.DeviceID),
			Lat:      req.Lat,
			Lng:      req.Lng,
			Method:   int32(req.Method),
			Payload:  reqBytes,
		})
	}
	elapsedMs := time.Since(start).Milliseconds()

	out := senderResponse{
		Method:        req.Method,
		MethodName:    methodName,
		ElapsedMs:     elapsedMs,
		RequestSize:   len(reqBytes),
		RequestBase64: base64.StdEncoding.EncodeToString(reqBytes),
	}

	if rpcErr != nil {
		out.OK = false
		out.Error = rpcErr.Error()
		writeSenderJSON(w, http.StatusOK, out)
		return
	}

	out.MitmStatus = rpcResult.MitmStatus
	out.RpcStatus = rpcResult.RpcStatus
	out.RpcStatusName = rotomRpcStatusName(rpcResult.RpcStatus)
	out.MitmError = rpcResult.MitmError
	out.ResponseSize = len(rpcResult.Payload)
	out.ResponseBase64 = base64.StdEncoding.EncodeToString(rpcResult.Payload)
	out.ResponseHex = hex.EncodeToString(rpcResult.Payload)
	out.OK = rpcResult.MitmError == "" && (rpcResult.RpcStatus == 0 || rpcResult.RpcStatus == 1)

	rawProto := traffic.RawProto{
		Method:   req.Method,
		Request:  reqBytes,
		Response: rpcResult.Payload,
	}
	decoded := decode.Decode(registry, rawProto)
	detailBytes := decode.AppendDetail(nil, decoded)
	out.Decoded = json.RawMessage(detailBytes)

	if req.InjectIntoLog {
		rpcStatus := int64(rpcResult.RpcStatus)
		if rpcStatus == 0 {
			rpcStatus = 1
		}
		s.Add(traffic.Request{
			RPCID:     time.Now().UnixMilli(),
			RPCStatus: rpcStatus,
			Protos:    []traffic.RawProto{rawProto},
		})
	}

	writeSenderJSON(w, http.StatusOK, out)
}

func writeSenderJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func normalizeHTTPBaseURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("Zygarde HTTP endpoint is required (e.g. http://192.168.1.50:8080)")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("invalid Zygarde endpoint %q", raw)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
	default:
		return "", fmt.Errorf("unsupported Zygarde scheme %q (use http:// or https://)", u.Scheme)
	}
	u.Path = strings.TrimSuffix(strings.TrimRight(u.Path, "/"), "/api/rpc/send")
	u.RawQuery = ""
	u.Fragment = ""
	return strings.TrimRight(u.String(), "/"), nil
}

func sendZygardeRPC(ctx context.Context, baseURL, secret string, method int32, reqBytes []byte, move bool, lat, lng float64) (*rotomCallResult, error) {
	client := &http.Client{}

	if move && (lat != 0 || lng != 0) {
		moveBody, _ := json.Marshal(map[string]any{"lat": lat, "lon": lng})
		moveReq, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/map/move", bytes.NewReader(moveBody))
		if err == nil {
			moveReq.Header.Set("Content-Type", "application/json")
			if secret != "" {
				moveReq.Header.Set("Authorization", "Bearer "+secret)
			}
			if resp, mErr := client.Do(moveReq); mErr == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
			}
		}
	}

	bodyJSON, _ := json.Marshal(map[string]any{
		"method":  method,
		"bodyHex": hex.EncodeToString(reqBytes),
	})
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/rpc/send", bytes.NewReader(bodyJSON))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if secret != "" {
		httpReq.Header.Set("Authorization", "Bearer "+secret)
	}

	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("connect to Zygarde %s: %w", baseURL, err)
	}
	defer resp.Body.Close()

	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, fmt.Errorf("read Zygarde response: %w", err)
	}

	var zResp struct {
		OK          bool   `json:"ok"`
		Status      int32  `json:"status"`
		StatusName  string `json:"statusName"`
		ResponseHex string `json:"responseHex"`
		Responses   []struct {
			Size int    `json:"size"`
			Hex  string `json:"hex"`
		} `json:"responses"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(rawBody, &zResp); err != nil {
		if resp.StatusCode >= 400 {
			return nil, fmt.Errorf("Zygarde HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(rawBody)))
		}
		return nil, fmt.Errorf("decode Zygarde JSON: %w", err)
	}
	if resp.StatusCode >= 400 {
		msg := zResp.Error
		if msg == "" {
			msg = strings.TrimSpace(string(rawBody))
		}
		return nil, fmt.Errorf("Zygarde HTTP %d: %s", resp.StatusCode, msg)
	}

	respHex := strings.TrimSpace(zResp.ResponseHex)
	if respHex == "" && len(zResp.Responses) > 0 {
		respHex = strings.TrimSpace(zResp.Responses[0].Hex)
	}
	var payload []byte
	if respHex != "" {
		decoded, decErr := hex.DecodeString(respHex)
		if decErr != nil {
			return nil, fmt.Errorf("decode Zygarde responseHex: %w", decErr)
		}
		payload = decoded
	}

	mitmErr := zResp.Error
	if !zResp.OK && mitmErr == "" && zResp.StatusName != "" {
		mitmErr = zResp.StatusName
	}
	return &rotomCallResult{
		MitmStatus: int32(resp.StatusCode),
		RpcStatus:  zResp.Status,
		MitmError:  mitmErr,
		Payload:    payload,
	}, nil
}

func normalizeRotomWSURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("Rotom WebSocket endpoint is required (e.g. ws://127.0.0.1:7071/control)")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("invalid Rotom endpoint %q", raw)
	}
	switch strings.ToLower(u.Scheme) {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	case "ws", "wss":
	default:
		return "", fmt.Errorf("unsupported endpoint scheme %q (use ws:// or wss://)", u.Scheme)
	}
	return u.String(), nil
}

func encodeSenderPayload(registry *protos.Registry, resolvedMethod int64, format, payload string) ([]byte, error) {
	trimmed := strings.TrimSpace(payload)
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "json":
		if trimmed == "" || trimmed == "{}" {
			return nil, nil
		}
		reqDesc, _ := registry.Types(resolvedMethod)
		if reqDesc == nil {
			return nil, fmt.Errorf("method %d has no request proto descriptor; switch payload format to Base64 or Hex", resolvedMethod)
		}
		msg := dynamicpb.NewMessage(reqDesc)
		if err := (protojson.UnmarshalOptions{}).Unmarshal([]byte(trimmed), msg); err != nil {
			return nil, fmt.Errorf("failed to encode JSON for %s: %w", reqDesc.Name(), err)
		}
		return proto.Marshal(msg)
	case "base64":
		if trimmed == "" {
			return nil, nil
		}
		compact := strings.Map(func(r rune) rune {
			if r == ' ' || r == '\n' || r == '\r' || r == '\t' {
				return -1
			}
			return r
		}, trimmed)
		if b, err := base64.StdEncoding.DecodeString(compact); err == nil {
			return b, nil
		}
		if b, err := base64.RawStdEncoding.DecodeString(compact); err == nil {
			return b, nil
		}
		b, err := base64.URLEncoding.DecodeString(compact)
		if err != nil {
			return nil, fmt.Errorf("invalid base64 payload: %w", err)
		}
		return b, nil
	case "hex":
		if trimmed == "" {
			return nil, nil
		}
		clean := strings.TrimPrefix(strings.TrimPrefix(trimmed, "0x"), "0X")
		clean = strings.Map(func(r rune) rune {
			if r == ' ' || r == '\n' || r == '\r' || r == '\t' || r == ':' || r == '-' {
				return -1
			}
			return r
		}, clean)
		b, err := hex.DecodeString(clean)
		if err != nil {
			return nil, fmt.Errorf("invalid hex payload: %w", err)
		}
		return b, nil
	default:
		return nil, fmt.Errorf("unsupported payload format %q (expected json, base64, or hex)", format)
	}
}

type rotomCall struct {
	WSURL    string
	Secret   string
	WorkerID string
	DeviceID string
	Lat      float64
	Lng      float64
	Method   int32
	Payload  []byte
}

type rotomCallResult struct {
	MitmStatus int32
	RpcStatus  int32
	MitmError  string
	Payload    []byte
}

func sendRotomRPC(ctx context.Context, call rotomCall) (*rotomCallResult, error) {
	headers := http.Header{}
	if call.WorkerID != "" {
		headers.Set("X-Rotom-Worker-Id", call.WorkerID)
	}
	if call.DeviceID != "" {
		headers.Set("X-Rotom-Device-Id", call.DeviceID)
	}
	if call.Secret != "" {
		headers.Set("X-Rotom-Secret", call.Secret)
		headers.Set("Authorization", "Bearer "+call.Secret)
	}

	conn, _, err := websocket.Dial(ctx, call.WSURL, &websocket.DialOptions{
		HTTPHeader: headers,
	})
	if err != nil {
		return nil, fmt.Errorf("connect to Rotom %s: %w", call.WSURL, err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "done")
	conn.SetReadLimit(16 << 20)

	// 1. Send LOGIN frame (id = 1)
	loginFrame := encodeMitmLoginRequest(1, call.WorkerID, true)
	if err := conn.Write(ctx, websocket.MessageBinary, loginFrame); err != nil {
		return nil, fmt.Errorf("write Rotom LOGIN: %w", err)
	}
	loginResp, err := readMitmResponseByID(ctx, conn, 1)
	if err != nil {
		return nil, fmt.Errorf("read Rotom LOGIN response: %w", err)
	}
	if loginResp.MitmError != "" {
		return nil, fmt.Errorf("Rotom LOGIN error: %s", loginResp.MitmError)
	}

	// 2. Send RPC_REQUEST frame (id = 2)
	rpcFrame := encodeMitmRPCRequest(2, call.Method, call.Payload, call.Lat, call.Lng)
	if err := conn.Write(ctx, websocket.MessageBinary, rpcFrame); err != nil {
		return nil, fmt.Errorf("write Rotom RPC_REQUEST: %w", err)
	}
	rpcResp, err := readMitmResponseByID(ctx, conn, 2)
	if err != nil {
		return nil, fmt.Errorf("read Rotom RPC response: %w", err)
	}
	return rpcResp, nil
}

// RotomProtos V2 wire encoding (matches rotom.proto):
// MitmRequest { uint32 id=1; Method method=2 (1=LOGIN, 2=RPC_REQUEST); LoginRequest login_request=3; RpcRequest rpc_request=4; }
func encodeMitmLoginRequest(id uint32, workerID string, enableCompression bool) []byte {
	var login []byte
	if workerID != "" {
		login = protowire.AppendTag(login, 4, protowire.BytesType)
		login = protowire.AppendString(login, workerID)
	}
	if enableCompression {
		login = protowire.AppendTag(login, 5, protowire.VarintType)
		login = protowire.AppendVarint(login, 1)
	}

	var req []byte
	req = protowire.AppendTag(req, 1, protowire.VarintType)
	req = protowire.AppendVarint(req, uint64(id))
	req = protowire.AppendTag(req, 2, protowire.VarintType)
	req = protowire.AppendVarint(req, 1) // LOGIN
	req = protowire.AppendTag(req, 3, protowire.BytesType)
	req = protowire.AppendBytes(req, login)
	return req
}

func encodeMitmRPCRequest(id uint32, method int32, payload []byte, lat, lng float64) []byte {
	var single []byte
	single = protowire.AppendTag(single, 1, protowire.VarintType)
	single = protowire.AppendVarint(single, uint64(method))
	if len(payload) > 0 {
		single = protowire.AppendTag(single, 2, protowire.BytesType)
		single = protowire.AppendBytes(single, payload)
	}

	var rpc []byte
	rpc = protowire.AppendTag(rpc, 1, protowire.BytesType)
	rpc = protowire.AppendBytes(rpc, single)
	if lat != 0 {
		rpc = protowire.AppendTag(rpc, 2, protowire.Fixed64Type)
		rpc = protowire.AppendFixed64(rpc, math.Float64bits(lat))
	}
	if lng != 0 {
		rpc = protowire.AppendTag(rpc, 3, protowire.Fixed64Type)
		rpc = protowire.AppendFixed64(rpc, math.Float64bits(lng))
	}

	var req []byte
	req = protowire.AppendTag(req, 1, protowire.VarintType)
	req = protowire.AppendVarint(req, uint64(id))
	req = protowire.AppendTag(req, 2, protowire.VarintType)
	req = protowire.AppendVarint(req, 2) // RPC_REQUEST
	req = protowire.AppendTag(req, 4, protowire.BytesType)
	req = protowire.AppendBytes(req, rpc)
	return req
}

func readMitmResponseByID(ctx context.Context, conn *websocket.Conn, wantID uint32) (*rotomCallResult, error) {
	for {
		_, frame, err := conn.Read(ctx)
		if err != nil {
			return nil, err
		}
		id, result, ok, parseErr := decodeMitmResponse(frame)
		if parseErr != nil {
			continue
		}
		if !ok {
			continue
		}
		if id == wantID || id == 0 {
			return result, nil
		}
	}
}

func decodeMitmResponse(frame []byte) (uint32, *rotomCallResult, bool, error) {
	trimmed := bytes.TrimSpace(frame)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		return decodeMitmResponseJSON(trimmed)
	}

	var (
		id      uint32
		hasID   bool
		res     = &rotomCallResult{}
		rpcRaw  []byte
		hasBody bool
	)
	b := frame
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return 0, nil, false, protowire.ParseError(n)
		}
		b = b[n:]
		switch {
		case num == 1 && typ == protowire.VarintType:
			v, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return 0, nil, false, protowire.ParseError(m)
			}
			id = uint32(v)
			hasID = true
			b = b[m:]
		case num == 2 && typ == protowire.VarintType:
			v, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return 0, nil, false, protowire.ParseError(m)
			}
			res.MitmStatus = int32(v)
			hasBody = true
			b = b[m:]
		case num == 3 && typ == protowire.BytesType:
			_, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return 0, nil, false, protowire.ParseError(m)
			}
			hasBody = true
			b = b[m:]
		case num == 4 && typ == protowire.BytesType:
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return 0, nil, false, protowire.ParseError(m)
			}
			rpcRaw = v
			hasBody = true
			b = b[m:]
		case num == 100 && typ == protowire.BytesType:
			v, m := protowire.ConsumeString(b)
			if m < 0 {
				return 0, nil, false, protowire.ParseError(m)
			}
			res.MitmError = v
			hasBody = true
			b = b[m:]
		default:
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return 0, nil, false, protowire.ParseError(m)
			}
			b = b[m:]
		}
	}

	if !hasID && !hasBody {
		return 0, nil, false, nil
	}

	if len(rpcRaw) > 0 {
		if err := parseMitmRpcResponse(rpcRaw, res); err != nil {
			return id, nil, false, err
		}
	}
	return id, res, true, nil
}

func parseMitmRpcResponse(b []byte, out *rotomCallResult) error {
	var firstSingle []byte
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
		switch {
		case num == 1 && typ == protowire.VarintType:
			v, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return protowire.ParseError(m)
			}
			out.RpcStatus = int32(v)
			b = b[m:]
		case num == 2 && typ == protowire.BytesType:
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return protowire.ParseError(m)
			}
			if firstSingle == nil {
				firstSingle = v
			}
			b = b[m:]
		default:
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return protowire.ParseError(m)
			}
			b = b[m:]
		}
	}
	if len(firstSingle) == 0 {
		return nil
	}

	var (
		payload    []byte
		compressed bool
	)
	s := firstSingle
	for len(s) > 0 {
		num, typ, n := protowire.ConsumeTag(s)
		if n < 0 {
			return protowire.ParseError(n)
		}
		s = s[n:]
		switch {
		case num == 2 && typ == protowire.BytesType:
			v, m := protowire.ConsumeBytes(s)
			if m < 0 {
				return protowire.ParseError(m)
			}
			payload = append([]byte(nil), v...)
			s = s[m:]
		case num == 3 && typ == protowire.VarintType:
			v, m := protowire.ConsumeVarint(s)
			if m < 0 {
				return protowire.ParseError(m)
			}
			compressed = v != 0
			s = s[m:]
		default:
			m := protowire.ConsumeFieldValue(num, typ, s)
			if m < 0 {
				return protowire.ParseError(m)
			}
			s = s[m:]
		}
	}
	if compressed && len(payload) > 0 {
		zr, err := gzip.NewReader(bytes.NewReader(payload))
		if err != nil {
			return fmt.Errorf("gunzip rpc response: %w", err)
		}
		defer zr.Close()
		unpacked, err := io.ReadAll(zr)
		if err != nil {
			return fmt.Errorf("read gunzipped rpc response: %w", err)
		}
		payload = unpacked
	}
	out.Payload = payload
	return nil
}

func decodeMitmResponseJSON(data []byte) (uint32, *rotomCallResult, bool, error) {
	var raw struct {
		ID          uint32 `json:"id"`
		Status      int32  `json:"status"`
		MitmError   string `json:"mitm_error"`
		RpcResponse *struct {
			RpcStatus int32 `json:"rpc_status"`
			Response  []struct {
				Payload      []byte `json:"payload"`
				IsCompressed bool   `json:"is_compressed"`
			} `json:"response"`
		} `json:"rpc_response"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return 0, nil, false, err
	}
	res := &rotomCallResult{
		MitmStatus: raw.Status,
		MitmError:  raw.MitmError,
	}
	if raw.RpcResponse != nil {
		res.RpcStatus = raw.RpcResponse.RpcStatus
		if len(raw.RpcResponse.Response) > 0 {
			item := raw.RpcResponse.Response[0]
			payload := item.Payload
			if item.IsCompressed && len(payload) > 0 {
				zr, err := gzip.NewReader(bytes.NewReader(payload))
				if err != nil {
					return raw.ID, nil, false, err
				}
				defer zr.Close()
				payload, err = io.ReadAll(zr)
				if err != nil {
					return raw.ID, nil, false, err
				}
			}
			res.Payload = payload
		}
	}
	return raw.ID, res, raw.ID != 0 || raw.MitmError != "" || raw.RpcResponse != nil, nil
}

func rotomRpcStatusName(status int32) string {
	switch status {
	case 0:
		return "RPC_STATUS_UNDEFINED"
	case 1:
		return "RPC_STATUS_SUCCESS"
	case 3:
		return "RPC_STATUS_BAD_RESPONSE"
	case 4:
		return "RPC_STATUS_ACTION_ERROR"
	case 5:
		return "RPC_STATUS_DISPATCH_ERROR"
	case 6:
		return "RPC_STATUS_SERVER_ERROR"
	case 7:
		return "RPC_STATUS_ASSIGNMENT_ERROR"
	case 8:
		return "RPC_STATUS_PROTOCOL_ERROR"
	case 9:
		return "RPC_STATUS_AUTHENTICATION_ERROR"
	case 10:
		return "RPC_STATUS_CANCELLED_REQUEST"
	case 11:
		return "RPC_STATUS_UNKNOWN_ERROR"
	case 12:
		return "RPC_STATUS_NO_RETRIES_ERROR"
	case 13:
		return "RPC_STATUS_UNAUTHORIZED_ERROR"
	case 14:
		return "RPC_STATUS_PARSING_ERROR"
	case 15:
		return "RPC_STATUS_ACCESS_DENIED"
	case 16:
		return "RPC_STATUS_ACCESS_SUSPENDED"
	case 17:
		return "RPC_STATUS_DEVICE_INCOMPATIBLE"
	case 18:
		return "RPC_STATUS_ACCESS_RATE_LIMITED"
	case 99:
		return "RPC_STATUS_MITM_DISALLOWED_REQUEST"
	default:
		return fmt.Sprintf("RPC_STATUS_%d", status)
	}
}
