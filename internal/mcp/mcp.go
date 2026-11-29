// Package mcp serves tools to AI agents, three ways: the Model Context
// Protocol's Streamable HTTP transport at Path (JSON only, no event
// stream and no sessions: initialize, ping, tools/list and tools/call),
// the same tools as a plain HTTP API under APIPath, and a skill telling
// an agent how to use that API at SkillPath. Every request needs the
// bearer token, and a Host that names a domain, or an Origin that is not
// this computer, is refused, against DNS rebinding.
package mcp

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Where each way in is served.
const (
	Path      = "/mcp"
	APIPath   = "/api/v1"
	SkillPath = "/skill"
)

// MaxBody is the largest request accepted.
const MaxBody = 1 << 20

// Versions are the protocol versions spoken, newest first. A client
// asking for another gets the newest.
var Versions = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

// Tool is one tool. Call's text is the result; an error is a failed
// result the agent reads, not a protocol error.
type Tool struct {
	Name        string
	Description string
	// Schema is the JSON Schema of the arguments.
	Schema json.RawMessage
	Call   func(ctx context.Context, args json.RawMessage) (string, error)
}

// Handler is the endpoint.
type Handler struct {
	Name, Version string
	// Instructions tell the agent how to use the tools.
	Instructions string
	// Token is the bearer token every request carries. Empty refuses all.
	Token string
	Tools []Tool
	// Skill is the skill's SKILL.md; nil serves none.
	Skill func() string
}

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type reply struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// JSON-RPC error codes.
const (
	codeParse    = -32700
	codeInvalid  = -32600
	codeNoMethod = -32601
	codeParams   = -32602
)

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !hostOK(r.Host) || !originOK(r.Header.Get("Origin")) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if !h.authorized(r.Header.Get("Authorization")) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="opswright"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	switch p := r.URL.Path; {
	case p == Path:
		h.serveMCP(w, r)
	case p == APIPath || p == APIPath+"/":
		if !allow(w, r, http.MethodGet) {
			return
		}
		tools := make([]map[string]any, 0, len(h.Tools))
		for _, t := range h.Tools {
			tools = append(tools, map[string]any{"name": t.Name, "description": t.Description, "input_schema": t.Schema})
		}
		writeJSON(w, http.StatusOK, map[string]any{"tools": tools})
	case strings.HasPrefix(p, APIPath+"/"):
		h.serveAPI(w, r, strings.TrimPrefix(p, APIPath+"/"))
	case p == SkillPath && h.Skill != nil:
		if !allow(w, r, http.MethodGet) {
			return
		}
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		io.WriteString(w, h.Skill())
	default:
		http.NotFound(w, r)
	}
}

// allow answers 405 unless r uses method.
func allow(w http.ResponseWriter, r *http.Request, method string) bool {
	if r.Method == method {
		return true
	}
	w.Header().Set("Allow", method)
	http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	return false
}

// readJSON is a POST's JSON body, or false with the error answered.
func readJSON(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	if !allow(w, r, http.MethodPost) {
		return nil, false
	}
	if ct, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";"); !strings.EqualFold(strings.TrimSpace(ct), "application/json") {
		http.Error(w, "content type must be application/json", http.StatusUnsupportedMediaType)
		return nil, false
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, MaxBody+1))
	if err != nil || len(body) > MaxBody {
		http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
		return nil, false
	}
	return body, true
}

func (h *Handler) serveMCP(w http.ResponseWriter, r *http.Request) {
	body, ok := readJSON(w, r)
	if !ok {
		return
	}
	var msg message
	if err := json.Unmarshal(body, &msg); err != nil {
		writeJSON(w, http.StatusBadRequest, reply{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcError{codeParse, "parse error"}})
		return
	}
	// A notification or a response to the server: nothing to answer.
	if len(msg.ID) == 0 || msg.Method == "" {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	res, rerr := h.handle(r.Context(), msg)
	out := reply{JSONRPC: "2.0", ID: msg.ID, Result: res, Error: rerr}
	if rerr == nil && res == nil {
		out.Result = struct{}{}
	}
	writeJSON(w, http.StatusOK, out)
}

// serveAPI calls a tool by name with the JSON body as its arguments. The
// result is {"result": …}, the tool's JSON as is (or its text as a
// string); a failure is {"error": "…"} with status 400.
func (h *Handler) serveAPI(w http.ResponseWriter, r *http.Request, name string) {
	i := slices.IndexFunc(h.Tools, func(t Tool) bool { return t.Name == name })
	if i < 0 {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "unknown tool: " + name})
		return
	}
	body, ok := readJSON(w, r)
	if !ok {
		return
	}
	if len(strings.TrimSpace(string(body))) == 0 {
		body = []byte("{}")
	}
	if !json.Valid(body) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "the body is not JSON"})
		return
	}
	text, err := h.Tools[i].Call(r.Context(), body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	var res any = text
	if json.Valid([]byte(text)) {
		res = json.RawMessage(text)
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": res})
}

func (h *Handler) authorized(header string) bool {
	scheme, tok, ok := strings.Cut(header, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || h.Token == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(strings.TrimSpace(tok)), []byte(h.Token)) == 1
}

func (h *Handler) handle(ctx context.Context, msg message) (any, *rpcError) {
	switch msg.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(msg.Params, &p)
		v := Versions[0]
		if slices.Contains(Versions, p.ProtocolVersion) {
			v = p.ProtocolVersion
		}
		return map[string]any{
			"protocolVersion": v,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": h.Name, "version": h.Version},
			"instructions":    h.Instructions,
		}, nil
	case "ping":
		return nil, nil
	case "tools/list":
		tools := make([]map[string]any, 0, len(h.Tools))
		for _, t := range h.Tools {
			tools = append(tools, map[string]any{"name": t.Name, "description": t.Description, "inputSchema": t.Schema})
		}
		return map[string]any{"tools": tools}, nil
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(msg.Params, &p); err != nil {
			return nil, &rpcError{codeParams, "invalid params"}
		}
		i := slices.IndexFunc(h.Tools, func(t Tool) bool { return t.Name == p.Name })
		if i < 0 {
			return nil, &rpcError{codeParams, "unknown tool: " + p.Name}
		}
		args := p.Arguments
		if len(args) == 0 || string(args) == "null" {
			args = json.RawMessage("{}")
		}
		text, err := h.Tools[i].Call(ctx, args)
		if err != nil {
			text = err.Error()
		}
		return map[string]any{
			"content": []map[string]any{{"type": "text", "text": text}},
			"isError": err != nil,
		}, nil
	case "":
		return nil, &rpcError{codeInvalid, "invalid request"}
	}
	return nil, &rpcError{codeNoMethod, "method not found: " + msg.Method}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// hostOK says the Host header names an address, not a domain a DNS
// rebinding attack points here. A literal IP or localhost is accepted
// wherever the server listens, since whether it is reachable is settled
// by what it binds, not by this header.
func hostOK(host string) bool {
	host = hostOnly(host)
	return strings.EqualFold(host, "localhost") || net.ParseIP(host) != nil
}

// loopbackHost says the Host header names this computer only.
func loopbackHost(host string) bool {
	host = hostOnly(host)
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// hostOnly is a Host header without its port and IPv6 brackets.
func hostOnly(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return strings.Trim(host, "[]")
}

// originOK lets a request without an Origin (an agent, not a browser)
// through, and a browser's only from a page on this computer.
func originOK(origin string) bool {
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && loopbackHost(u.Host)
}

// Server is the endpoint.
type Server struct {
	ln net.Listener
	hs *http.Server
	// host is the address agents use: the bound address, with a wildcard
	// resolved to a reachable address of this computer.
	host string
}

// ErrBadPort reports a port outside 1–65535.
var ErrBadPort = errors.New("mcp: port must be 1 to 65535")

// Listen serves h on host:port (0 picks one). An empty host binds this
// computer only; 0.0.0.0 binds every interface.
func Listen(host string, port int, h http.Handler) (*Server, error) {
	if port < 0 || port > 65535 {
		return nil, ErrBadPort
	}
	if host = strings.TrimSpace(host); host == "" {
		host = "127.0.0.1"
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return nil, err
	}
	s := &Server{ln: ln, host: advertised(host), hs: &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second, MaxHeaderBytes: 64 << 10}}
	go s.hs.Serve(ln)
	return s, nil
}

// Port is the port it listens on.
func (s *Server) Port() int { return s.ln.Addr().(*net.TCPAddr).Port }

// Base is the address host:port is served on, without a path.
func Base(host string, port int) string {
	return "http://" + net.JoinHostPort(advertised(host), strconv.Itoa(port))
}

// Base is the server's address, without a path.
func (s *Server) Base() string { return "http://" + net.JoinHostPort(s.host, strconv.Itoa(s.Port())) }

// advertised is host as an agent should reach it: a wildcard bind is
// reported as a reachable address of this computer, since 0.0.0.0 itself
// is not one another device can use.
func advertised(host string) string {
	if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
		return lanHost()
	}
	return host
}

// lanHost is an address of this computer another device can reach: the
// one its default route leaves by, else loopback.
func lanHost() string {
	// A UDP dial sends nothing, it only asks the routing table.
	if c, err := net.Dial("udp4", "192.0.2.1:9"); err == nil {
		defer c.Close()
		if a, ok := c.LocalAddr().(*net.UDPAddr); ok && a.IP != nil && !a.IP.IsUnspecified() {
			return a.IP.String()
		}
	}
	return "127.0.0.1"
}

// URL is the MCP endpoint's address.
func (s *Server) URL() string { return s.Base() + Path }

// Close stops listening and drops every connection, which cancels the
// tools running for them.
func (s *Server) Close() error { return s.hs.Close() }
