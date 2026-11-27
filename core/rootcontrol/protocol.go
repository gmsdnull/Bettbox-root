// Package rootcontrol implements Bettbox's authenticated, local-only management framing.
package rootcontrol

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strconv"
	"time"
)

const (
	Version          = 1
	Addr             = "127.0.0.1:17979"
	MaxFrame         = 12 << 20
	RequestTimeout   = 50 * time.Second
	handshakeTimeout = 3 * time.Second
)

var ErrVersion = errors.New("incompatible Bettbox control protocol")
var ErrAuth = errors.New("control authentication failed; pair again")
var ErrFrame = errors.New("invalid control frame size")

type Request struct {
	Method string          `json:"method"`
	Data   json.RawMessage `json:"data"`
}

type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

type Event struct {
	Type string `json:"type"`
	Data any    `json:"data"`
}

type Response struct {
	OK    bool   `json:"ok"`
	Data  any    `json:"data,omitempty"`
	Error *Error `json:"error,omitempty"`
	Event *Event `json:"event,omitempty"`
}

type greeting struct {
	Version int    `json:"protocolVersion"`
	Nonce   string `json:"nonce,omitempty"`
	Proof   string `json:"proof,omitempty"`
}

type envelope struct {
	Request  string `json:"request,omitempty"`
	Response string `json:"response,omitempty"`
	Proof    string `json:"proof"`
}

func Decode(data []byte, value any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(value); err != nil {
		return err
	}
	if dec.Decode(new(any)) != io.EOF {
		return errors.New("trailing JSON data")
	}
	return nil
}

func ReadFrame(r io.Reader, max uint32) ([]byte, error) {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return nil, err
	}
	n := binary.LittleEndian.Uint32(header[:])
	if n == 0 || n > max {
		return nil, ErrFrame
	}
	data := make([]byte, n)
	_, err := io.ReadFull(r, data)
	return data, err
}

func WriteFrame(w io.Writer, data []byte) error {
	if len(data) == 0 || len(data) > MaxFrame {
		return ErrFrame
	}
	var header [4]byte
	binary.LittleEndian.PutUint32(header[:], uint32(len(data)))
	for _, p := range [][]byte{header[:], data} {
		n, err := w.Write(p)
		if err != nil {
			return err
		}
		if n != len(p) {
			return io.ErrShortWrite
		}
	}
	return nil
}

func RandomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func IsHex(s string, n int) bool {
	if len(s) != n*2 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// A session is used by one goroutine. Each reply is MACed with its own ordinal.
type Session struct {
	Conn           net.Conn
	key            []byte
	client, server string
	seq            int
}

func (s *Session) mac(label, tail string) []byte {
	m := hmac.New(sha256.New, s.key)
	_, _ = io.WriteString(m, "bettboxd/1/"+label+"\n"+s.client+"\n"+s.server+tail)
	return m.Sum(nil)
}

func (s *Session) verify(proof, label, tail string) bool {
	if !IsHex(proof, sha256.Size) {
		return false
	}
	got, _ := hex.DecodeString(proof)
	return hmac.Equal(got, s.mac(label, tail))
}

func writeJSON(w io.Writer, value any) error {
	b, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return WriteFrame(w, b)
}

func Accept(c net.Conn, key []byte) (*Session, Request, error) {
	_ = c.SetDeadline(time.Now().Add(handshakeTimeout))
	var g greeting
	b, err := ReadFrame(c, 1024)
	if err != nil {
		return nil, Request{}, err
	}
	if Decode(b, &g) != nil {
		return nil, Request{}, ErrAuth
	}
	if g.Version != Version {
		_ = writeJSON(c, greeting{Version: Version})
		return nil, Request{}, ErrVersion
	}
	if !IsHex(g.Nonce, 32) || g.Proof != "" {
		return nil, Request{}, ErrAuth
	}
	nonce, err := RandomHex(32)
	if err != nil {
		return nil, Request{}, err
	}
	s := &Session{Conn: c, key: key, client: g.Nonce, server: nonce}
	err = writeJSON(c, greeting{Version: Version, Nonce: nonce, Proof: hex.EncodeToString(s.mac("server", ""))})
	if err != nil {
		return nil, Request{}, err
	}
	_ = c.SetDeadline(time.Now().Add(7 * time.Second))
	b, err = ReadFrame(c, MaxFrame)
	if err != nil {
		return nil, Request{}, err
	}
	var e envelope
	if Decode(b, &e) != nil || e.Response != "" || !s.verify(e.Proof, "request", "\n"+e.Request) {
		return nil, Request{}, ErrAuth
	}
	var req Request
	if err := Decode([]byte(e.Request), &req); err != nil || len(req.Method) > 64 || req.Method == "" {
		_ = s.Send(Response{Error: &Error{"bad_request", "invalid request object"}})
		return nil, Request{}, ErrAuth
	}
	_ = c.SetDeadline(time.Time{})
	return s, req, nil
}

func Dial(c net.Conn, key []byte, method string, data any) (*Session, error) {
	_ = c.SetDeadline(time.Now().Add(handshakeTimeout))
	nonce, err := RandomHex(32)
	if err != nil {
		return nil, err
	}
	if err := writeJSON(c, greeting{Version: Version, Nonce: nonce}); err != nil {
		return nil, err
	}
	var g greeting
	b, err := ReadFrame(c, 1024)
	if err != nil {
		return nil, err
	}
	if Decode(b, &g) != nil {
		return nil, ErrAuth
	}
	if g.Version != Version {
		return nil, ErrVersion
	}
	s := &Session{Conn: c, key: key, client: nonce, server: g.Nonce}
	if !IsHex(g.Nonce, 32) || !s.verify(g.Proof, "server", "") {
		return nil, ErrAuth
	}
	payload, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	request, err := json.Marshal(Request{Method: method, Data: payload})
	if err != nil {
		return nil, err
	}
	_ = c.SetDeadline(time.Now().Add(RequestTimeout))
	e := envelope{Request: string(request), Proof: hex.EncodeToString(s.mac("request", "\n"+string(request)))}
	return s, writeJSON(c, e)
}

func (s *Session) Send(response Response) error {
	b, err := json.Marshal(response)
	if err != nil {
		return err
	}
	next := s.seq + 1
	f := func(b []byte) error {
		e := envelope{Response: string(b), Proof: hex.EncodeToString(s.mac("response", "\n"+strconv.Itoa(next)+"\n"+string(b)))}
		return writeJSON(s.Conn, e)
	}
	_ = s.Conn.SetWriteDeadline(time.Now().Add(4 * time.Second))
	if err = f(b); errors.Is(err, ErrFrame) {
		small, _ := json.Marshal(Response{Error: &Error{"response_too_large", "response exceeds control frame limit"}})
		err = f(small)
	}
	if err == nil {
		s.seq = next
	}
	return err
}

func (s *Session) Receive() (res Response, err error) {
	b, err := ReadFrame(s.Conn, MaxFrame)
	if err != nil {
		return res, err
	}
	var e envelope
	if Decode(b, &e) != nil || e.Request != "" || !s.verify(e.Proof, "response", "\n"+strconv.Itoa(s.seq+1)+"\n"+e.Response) {
		return res, ErrAuth
	}
	s.seq++
	err = Decode([]byte(e.Response), &res)
	return
}
