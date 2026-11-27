# RPC Sender

Traffic Light includes a built-in **Sender** tab in the web UI that lets you construct and send
individual PoGO RPC requests, inspect their decoded protobuf responses, and optionally record them
into the live Traffic log.

## Transport Modes

The Sender tab supports two ways to execute requests:

1. **Direct MITM (`MITM`)** — Sends the RPC directly to any compatible MITM connected to Traffic
   Light over a reverse WebSocket channel (`/agent/ws` on the receiver port). Because the MITM
   initiates the outbound connection to the same host and port it already POSTs traffic to, this
   works behind NAT, Docker, Tailscale, or reverse proxies without opening ports on the phone or
   setting up `adb forward`.
2. **Rotom WebSocket (`Rotom WS`)** — Connects directly to a RotomProtos V2 WebSocket endpoint
   (for example `ws://127.0.0.1:7071/control`), sends `LOGIN` followed by `RPC_REQUEST`, and
   decodes the response. Supports `X-Rotom-Secret` / `Authorization: Bearer`, `X-Rotom-Worker-Id`,
   `X-Rotom-Device-Id`, and gzip-compressed responses.

## Using the Sender Tab

1. Switch from **Traffic** to **Sender** in the top toolbar (traffic capture continues in the
   background).
2. Choose your target:
   - **MITM**: pick a connected device from the **Connected Device** dropdown (a green dot
     indicates at least one device is online). Optionally enable **Move GPS** to update the
     device's in-game location to `Latitude` / `Longitude` before executing the call.
   - **Rotom WS**: enter your Rotom WebSocket URL, optional secret, worker ID, and coordinates.
3. Select a **Preset** or search any PoGO RPC method by name or numeric ID, then click
   **Template** to generate a JSON skeleton from the active proto descriptors.
4. Edit the payload in **JSON**, **Base64**, or **Hex** format and click **Send Request**
   (or press `Ctrl+Enter`).
5. Inspect the decoded **JSON**, **Text**, **Base64**, or **Hex** response. Leave **Record in
   Traffic log** checked if you want the request and response to appear in the main Traffic tab
   and inspector as well.

---

## Implementing Support in a MITM

Any MITM that already POSTs traffic to Traffic Light can support the **Direct MITM** mode by
opening a single outbound WebSocket connection to Traffic Light's receiver server.

### 1. Endpoint

Derive the WebSocket URL from the receiver URL you already POST traffic to:

- Replace `http://` with `ws://` (or `https://` with `wss://`)
- Append `/agent/ws`
- Pass a unique device identifier in the `device` query parameter (or the `X-Device-ID` HTTP header)

Example:

| Receiver POST URL | Sender Agent WebSocket URL |
| --- | --- |
| `http://192.168.1.10:3335/` | `ws://192.168.1.10:3335/agent/ws?device=pixel-1` |
| `https://tl.example.com/` | `wss://tl.example.com/agent/ws?device=pixel-1` |

Traffic Light sends WebSocket ping frames every 25 seconds to keep the connection alive. Your
MITM should automatically reconnect with exponential backoff (e.g. `2s` → `15s`) if the socket
closes or returns `404` on older Traffic Light instances.

### 2. Command Protocol

All frames are UTF-8 JSON text messages.

#### Traffic Light → MITM (`exec`)

When a user clicks **Send Request**, Traffic Light sends:

```json
{
  "type": "exec",
  "id": "1",
  "method": 620601,
  "payload_base64": "Cg0IvK/7AxC1/9z6/v8B",
  "move": false,
  "lat": 41.651905,
  "lon": -0.862491,
  "timeout_ms": 20000
}
```

| Field | Type | Description |
| --- | --- | --- |
| `type` | `string` | Always `"exec"`. |
| `id` | `string` | Unique request identifier that must be echoed back in `exec_result`. |
| `method` | `int32` | PoGO RPC method number (e.g. `2`, `4`, `106`, `620601`). |
| `payload_base64` | `string` | Standard Base64-encoded serialized protobuf request bytes (may be empty for empty messages). |
| `move` | `bool` | If `true`, move the in-game GPS to `lat`/`lon` before dispatching the RPC. |
| `lat`, `lon` | `float64` | Target latitude and longitude. |
| `timeout_ms` | `int32` | Suggested execution timeout in milliseconds. |

#### MITM → Traffic Light (`exec_result`)

After executing the RPC inside the active game session, reply with:

```json
{
  "type": "exec_result",
  "id": "1",
  "ok": true,
  "status": 1,
  "payload_base64": "CAEQAQ==",
  "error": ""
}
```

| Field | Type | Description |
| --- | --- | --- |
| `type` | `string` | Always `"exec_result"`. |
| `id` | `string` | Exact `id` from the corresponding `exec` message. |
| `ok` | `bool` | `true` if the RPC executed, `false` on transport/agent failure. |
| `status` | `int32` | RPC status code (`1` = `RPC_STATUS_SUCCESS`). |
| `payload_base64` | `string` | Standard Base64-encoded raw protobuf response bytes (uncompressed). |
| `error` | `string` | Optional error message when `ok` is `false`. |

### 3. Connection Behavior

- **Reconnection replaces stale sockets:** If a device reconnects with the same `device` ID,
  Traffic Light replaces the previous connection cleanly.
- **No extra auth cookie required:** `/agent/ws` is served on the receiver listener alongside
  `POST /`, so it follows the same network boundary as your MITM traffic ingestion.
- **Live UI updates:** As soon as the WebSocket handshake succeeds (or disconnects), Traffic Light
  broadcasts the updated device list to all open web UI tabs so the device appears immediately in
  the **Connected Device** dropdown.
